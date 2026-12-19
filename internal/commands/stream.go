package commands

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/app"
	"EverythingSuckz/fsb/internal/auth"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/utils"

	"github.com/celestix/gotgproto/dispatcher"
	"github.com/celestix/gotgproto/dispatcher/handlers"
	"github.com/celestix/gotgproto/ext"
	"github.com/celestix/gotgproto/storage"
	"github.com/celestix/gotgproto/types"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
)

func (m *command) LoadStream(dispatcher dispatcher.Dispatcher) {
	log := m.log.Named("stream")
	defer log.Sugar().Info("Loaded")
	dispatcher.AddHandler(
		handlers.NewMessage(nil, sendLink),
	)
}

func supportedMediaFilter(m *types.Message) (bool, error) {
	if m == nil || m.Media == nil {
		return false, dispatcher.EndGroups
	}
	switch m.Media.(type) {
	case *tg.MessageMediaDocument, *tg.MessageMediaPhoto:
		return true, nil
	default:
		return false, nil
	}
}

func isLocalHost(link string) bool {
	parsed, err := url.Parse(link)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func safeReply(ctx *ext.Context, u *ext.Update, message string, err error) {
	if err != nil && utils.Logger != nil {
		requestID := httpx.RequestIDFromContext(ctx)
		if requestID == "" {
			requestID, _ = auth.RandomHex(8)
		}
		utils.Logger.Error("Bot request failed",
			zap.String("request_id", requestID),
			zap.String("message", message),
			zap.Error(err),
		)
	}
	ctx.Reply(u, ext.ReplyTextString(message), nil)
}

func sendLink(ctx *ext.Context, u *ext.Update) error {
	chatId := u.EffectiveChat().GetID()
	peerChatId := ctx.PeerStorage.GetPeerById(chatId)
	if peerChatId.Type != int(storage.TypeUser) {
		return dispatcher.EndGroups
	}
	if len(config.ValueOf.AllowedUsers) != 0 && !utils.Contains(config.ValueOf.AllowedUsers, chatId) {
		ctx.Reply(u, ext.ReplyTextString("You are not allowed to use this bot."), nil)
		return dispatcher.EndGroups
	}
	if app.Default != nil && app.Default.Access != nil {
		if _, err := app.Default.Access.Authorize(ctx, chatId); err != nil {
			if errors.Is(err, access.ErrUserBlocked) {
				safeReply(ctx, u, "Your account is blocked.", nil)
			} else {
				safeReply(ctx, u, "Could not check your account. Try again later.", err)
			}
			return dispatcher.EndGroups
		}
	}
	supported, err := supportedMediaFilter(u.EffectiveMessage)
	if err != nil {
		return err
	}
	if !supported {
		ctx.Reply(u, ext.ReplyTextString("Sorry, this message type is unsupported."), nil)
		return dispatcher.EndGroups
	}
	updates, err := utils.ForwardMessages(ctx, chatId, config.ValueOf.LogChannelID, u.EffectiveMessage.ID)
	if err != nil {
		safeReply(ctx, u, "Could not forward this file. Try again later.", err)
		return dispatcher.EndGroups
	}
	var messageID int
	var forwardedMsg *tg.Message
	for _, update := range updates {
		if newMsg, ok := update.(*tg.UpdateNewChannelMessage); ok {
			if msg, ok := newMsg.Message.(*tg.Message); ok {
				forwardedMsg = msg
				messageID = msg.ID
				break
			}
		}
	}
	if forwardedMsg == nil || messageID == 0 {
		safeReply(ctx, u, "Could not confirm the forwarded file. Try again later.", errors.New("unexpected update structure"))
		return dispatcher.EndGroups
	}
	doc := forwardedMsg.Media
	file, err := utils.FileFromMedia(doc)
	if err != nil {
		safeReply(ctx, u, "This file type is not supported.", err)
		return dispatcher.EndGroups
	}
	var linkToken string
	if app.Default != nil && app.Default.Links != nil {
		_, token, err := app.Default.Links.Create(ctx, links.CreateRequest{
			MessageID: messageID,
			OwnerID:   chatId,
			FileID:    file.ID,
			FileName:  file.FileName,
			MimeType:  file.MimeType,
			FileSize:  file.FileSize,
		})
		if err != nil {
			switch {
			case errors.Is(err, links.ErrQuotaExceeded), errors.Is(err, access.ErrQuotaExceeded):
				safeReply(ctx, u, "Daily link limit reached.", nil)
			case errors.Is(err, access.ErrUserBlocked):
				safeReply(ctx, u, "Your account is blocked.", nil)
			default:
				safeReply(ctx, u, "Could not create a link. Try again later.", err)
			}
			return dispatcher.EndGroups
		}
		linkToken = token
	} else {
		fullHash := utils.PackFile(messageID, file.FileName, file.FileSize, file.MimeType, file.ID)
		linkToken = utils.GetShortHash(fullHash)
	}
	link := fmt.Sprintf("%s/stream/%d?hash=%s", config.ValueOf.Host, messageID, linkToken)
	text := styling.Code(link)
	row := tg.KeyboardButtonRow{
		Buttons: []tg.KeyboardButtonClass{
			&tg.KeyboardButtonURL{
				Text: "Download",
				URL:  link + "&d=true",
			},
		},
	}
	if strings.Contains(file.MimeType, "video") || strings.Contains(file.MimeType, "audio") || strings.Contains(file.MimeType, "pdf") {
		row.Buttons = append(row.Buttons, &tg.KeyboardButtonURL{
			Text: "Stream",
			URL:  link,
		})
	}
	markup := &tg.ReplyInlineMarkup{
		Rows: []tg.KeyboardButtonRow{row},
	}
	if isLocalHost(link) {
		_, err = ctx.Reply(u, ext.ReplyTextStyledText(text), &ext.ReplyOpts{
			NoWebpage:        false,
			ReplyToMessageId: u.EffectiveMessage.ID,
		})
	} else {
		_, err = ctx.Reply(u, ext.ReplyTextStyledText(text), &ext.ReplyOpts{
			Markup:           markup,
			NoWebpage:        false,
			ReplyToMessageId: u.EffectiveMessage.ID,
		})
	}
	if err != nil {
		safeReply(ctx, u, "Could not send the link message.", err)
	}
	return dispatcher.EndGroups
}
