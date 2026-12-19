package commands

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/admin"
	"EverythingSuckz/fsb/internal/app"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/utils"

	"github.com/celestix/gotgproto/dispatcher"
	"github.com/celestix/gotgproto/dispatcher/handlers"
	"github.com/celestix/gotgproto/ext"
	"github.com/celestix/gotgproto/storage"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
)

func (m *command) LoadLinkCommands(dispatcher dispatcher.Dispatcher) {
	log := m.log.Named("link-commands")
	defer log.Sugar().Info("Loaded")
	dispatcher.AddHandler(handlers.NewCommand("links", cmdLinks))
	dispatcher.AddHandler(handlers.NewCommand("revoke", cmdRevoke))
	dispatcher.AddHandler(handlers.NewCommand("expire", cmdExpire))
}

func (m *command) LoadAdminCommands(dispatcher dispatcher.Dispatcher) {
	log := m.log.Named("admin-commands")
	defer log.Sugar().Info("Loaded")
	dispatcher.AddHandler(handlers.NewCommand("stats", cmdStats))
	dispatcher.AddHandler(handlers.NewCommand("users", cmdUsers))
	dispatcher.AddHandler(handlers.NewCommand("quota", cmdQuota))
	dispatcher.AddHandler(handlers.NewCommand("block", cmdBlock))
	dispatcher.AddHandler(handlers.NewCommand("unblock", cmdUnblock))
	dispatcher.AddHandler(handlers.NewCommand("broadcast", cmdBroadcast))
	dispatcher.AddHandler(handlers.NewCommand("login", cmdLogin))
}

func userChatID(u *ext.Update) int64 {
	return u.EffectiveChat().GetID()
}

func isPrivateUserChat(ctx *ext.Context, chatID int64) bool {
	peer := ctx.PeerStorage.GetPeerById(chatID)
	return peer.Type == int(storage.TypeUser)
}

func commandArgs(u *ext.Update) []string {
	text := ""
	if u != nil && u.EffectiveMessage != nil {
		text = u.EffectiveMessage.Text
	}
	fields := strings.Fields(text)
	if len(fields) <= 1 {
		return nil
	}
	return fields[1:]
}

func activeApp(ctx *ext.Context, u *ext.Update) (*app.App, bool) {
	application := app.Default
	if application == nil || application.Links == nil || application.Access == nil {
		safeReply(ctx, u, "Service is not ready. Try again later.", errors.New("app services are not initialized"))
		return nil, false
	}
	return application, true
}

func authorizeChat(ctx *ext.Context, u *ext.Update, chatID int64) (*access.User, bool) {
	application := app.Default
	if application == nil || application.Access == nil {
		safeReply(ctx, u, "Service is not ready. Try again later.", errors.New("access service is not initialized"))
		return nil, false
	}
	user, err := application.Access.Authorize(ctx, chatID)
	if err != nil {
		if errors.Is(err, access.ErrUserBlocked) {
			safeReply(ctx, u, "Your account is blocked.", nil)
		} else {
			safeReply(ctx, u, "Could not check your account. Try again later.", err)
		}
		return nil, false
	}
	return user, true
}

func cmdLinks(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	application, ok := activeApp(ctx, u)
	if !ok {
		return dispatcher.EndGroups
	}
	if _, ok := authorizeChat(ctx, u, chatID); !ok {
		return dispatcher.EndGroups
	}
	items, err := application.Links.List(ctx, links.ListFilter{OwnerID: chatID, Limit: 20})
	if err != nil {
		safeReply(ctx, u, "Could not load your links. Try again later.", err)
		return dispatcher.EndGroups
	}
	if len(items) == 0 {
		safeReply(ctx, u, "You have no links yet.", nil)
		return dispatcher.EndGroups
	}
	now := time.Now().UTC()
	var b strings.Builder
	b.WriteString("Your latest links:\n")
	for _, l := range items {
		expires := "never"
		if l.ExpiresAt != nil {
			expires = l.ExpiresAt.UTC().Format(time.RFC3339)
		}
		limit := "unlimited"
		if l.MaxDownloads > 0 {
			limit = fmt.Sprintf("%d/%d", l.DownloadCount, l.MaxDownloads)
		}
		fmt.Fprintf(&b, "#%d msg %d [%s] downloads %s expires %s %s\n",
			l.ID, l.MessageID, l.Status(now), limit, expires, l.FileName)
	}
	safeReply(ctx, u, b.String(), nil)
	return dispatcher.EndGroups
}

func canControlLink(ctx *ext.Context, user *access.User, link *links.Link) bool {
	if link.OwnerID == user.TelegramID {
		return true
	}
	return user.Role.CanManageLinks()
}

func lookupLinkForControl(ctx *ext.Context, u *ext.Update, application *app.App, chatID int64, rawID string) (*links.Link, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id <= 0 {
		safeReply(ctx, u, "Usage: /revoke <link_id>", nil)
		return nil, false
	}
	user, ok := authorizeChat(ctx, u, chatID)
	if !ok {
		return nil, false
	}
	link, err := application.Links.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, links.ErrNotFound) {
			safeReply(ctx, u, "Link not found.", nil)
		} else {
			safeReply(ctx, u, "Could not load the link. Try again later.", err)
		}
		return nil, false
	}
	if !canControlLink(ctx, user, link) {
		safeReply(ctx, u, "You cannot manage this link.", nil)
		return nil, false
	}
	return link, true
}

func cmdRevoke(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	application, ok := activeApp(ctx, u)
	if !ok {
		return dispatcher.EndGroups
	}
	args := commandArgs(u)
	if len(args) < 1 {
		safeReply(ctx, u, "Usage: /revoke <link_id>", nil)
		return dispatcher.EndGroups
	}
	link, ok := lookupLinkForControl(ctx, u, application, chatID, args[0])
	if !ok {
		return dispatcher.EndGroups
	}
	if err := application.Links.Revoke(ctx, link.ID); err != nil {
		safeReply(ctx, u, "Could not revoke the link. Try again later.", err)
		return dispatcher.EndGroups
	}
	safeReply(ctx, u, fmt.Sprintf("Link #%d revoked.", link.ID), nil)
	return dispatcher.EndGroups
}

func parseExpiry(args []string) (*time.Time, bool, error) {
	if len(args) < 2 {
		return nil, false, errors.New("missing expiry")
	}
	raw := strings.TrimSpace(args[1])
	if raw == "never" || raw == "0" || raw == "clear" {
		return nil, true, nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d <= 0 {
			return nil, false, errors.New("expiry must be positive")
		}
		t := time.Now().UTC().Add(d)
		return &t, false, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, false, err
	}
	t = t.UTC()
	return &t, false, nil
}

func cmdExpire(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	application, ok := activeApp(ctx, u)
	if !ok {
		return dispatcher.EndGroups
	}
	args := commandArgs(u)
	if len(args) < 2 {
		safeReply(ctx, u, "Usage: /expire <link_id> <duration|RFC3339|never>", nil)
		return dispatcher.EndGroups
	}
	link, ok := lookupLinkForControl(ctx, u, application, chatID, args[0])
	if !ok {
		return dispatcher.EndGroups
	}
	expires, clear, err := parseExpiry(args)
	if err != nil {
		safeReply(ctx, u, "Invalid expiry. Use a duration like 24h, an RFC3339 time, or never.", err)
		return dispatcher.EndGroups
	}
	update := links.PolicyUpdate{ExpiresAt: expires, ClearExpiresAt: clear}
	if err := application.Links.UpdatePolicy(ctx, link.ID, update); err != nil {
		safeReply(ctx, u, "Could not update the link. Try again later.", err)
		return dispatcher.EndGroups
	}
	if clear {
		safeReply(ctx, u, fmt.Sprintf("Link #%d has no expiry now.", link.ID), nil)
	} else {
		safeReply(ctx, u, fmt.Sprintf("Link #%d expires at %s.", link.ID, expires.UTC().Format(time.RFC3339)), nil)
	}
	return dispatcher.EndGroups
}

func requireAdmin(ctx *ext.Context, u *ext.Update, chatID int64, permission func(access.Role) bool) (*access.User, *app.App, bool) {
	application, ok := activeApp(ctx, u)
	if !ok {
		return nil, nil, false
	}
	if !application.Access.AdminAvailable() {
		safeReply(ctx, u, "Admin features are disabled.", nil)
		return nil, nil, false
	}
	user, ok := authorizeChat(ctx, u, chatID)
	if !ok {
		return nil, nil, false
	}
	if permission != nil && !permission(user.Role) {
		safeReply(ctx, u, "You do not have permission for this command.", nil)
		return nil, nil, false
	}
	return user, application, true
}

func cmdStats(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	if _, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.CanViewAdmin() }); !ok {
		return dispatcher.EndGroups
	} else {
		overview, err := application.Admin.Overview(ctx)
		if err != nil {
			safeReply(ctx, u, "Could not load stats. Try again later.", err)
			return dispatcher.EndGroups
		}
		safeReply(ctx, u, fmt.Sprintf("Links: %d (active %d)\nUsers: %d\nActive streams: %d\nBytes today: %d\nBytes served: %d",
			overview.Links, overview.ActiveLinks, overview.Users, overview.ActiveStream, overview.BytesToday, overview.BytesServed), nil)
	}
	return dispatcher.EndGroups
}

func cmdUsers(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	if _, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.CanViewAdmin() }); !ok {
		return dispatcher.EndGroups
	} else {
		users, total, err := application.Access.ListUsers(ctx, 30, 0)
		if err != nil {
			safeReply(ctx, u, "Could not load users. Try again later.", err)
			return dispatcher.EndGroups
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Users (%d shown of %d):\n", len(users), total)
		for _, user := range users {
			blocked := ""
			if user.Blocked {
				blocked = " blocked"
			}
			fmt.Fprintf(&b, "%d @%s %s%s limits=%d/%d\n",
				user.TelegramID, user.Username, user.Role, blocked, user.DailyLinkLimit, user.DailyByteLimit)
		}
		safeReply(ctx, u, b.String(), nil)
	}
	return dispatcher.EndGroups
}

func cmdQuota(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	if _, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.CanManageUsers() }); !ok {
		return dispatcher.EndGroups
	} else {
		args := commandArgs(u)
		if len(args) < 3 {
			safeReply(ctx, u, "Usage: /quota <user_id> <daily_links> <daily_bytes>", nil)
			return dispatcher.EndGroups
		}
		userID, err1 := strconv.ParseInt(args[0], 10, 64)
		linkLimit, err2 := strconv.ParseInt(args[1], 10, 64)
		byteLimit, err3 := strconv.ParseInt(args[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || userID <= 0 || linkLimit < 0 || byteLimit < 0 {
			safeReply(ctx, u, "Usage: /quota <user_id> <daily_links> <daily_bytes> (limits cannot be negative)", nil)
			return dispatcher.EndGroups
		}
		updated, err := application.Access.UpdateUser(ctx, userID, access.UserUpdate{
			DailyLinkLimit: &linkLimit,
			DailyByteLimit: &byteLimit,
		})
		if err != nil {
			if errors.Is(err, access.ErrUserNotFound) {
				safeReply(ctx, u, "User not found.", nil)
			} else {
				safeReply(ctx, u, "Could not update the quota. Try again later.", err)
			}
			return dispatcher.EndGroups
		}
		safeReply(ctx, u, fmt.Sprintf("Quota for %d set to %d links and %d bytes per UTC day.", updated.TelegramID, linkLimit, byteLimit), nil)
	}
	return dispatcher.EndGroups
}

func setBlocked(ctx *ext.Context, u *ext.Update, block bool) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	if _, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.CanManageUsers() }); !ok {
		return dispatcher.EndGroups
	} else {
		args := commandArgs(u)
		if len(args) < 1 {
			command := "/block"
			if !block {
				command = "/unblock"
			}
			safeReply(ctx, u, "Usage: "+command+" <user_id>", nil)
			return dispatcher.EndGroups
		}
		userID, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || userID <= 0 {
			safeReply(ctx, u, "Invalid user ID.", nil)
			return dispatcher.EndGroups
		}
		updated, err := application.Access.UpdateUser(ctx, userID, access.UserUpdate{Blocked: &block})
		if err != nil {
			if errors.Is(err, access.ErrUserNotFound) {
				safeReply(ctx, u, "User not found.", nil)
			} else {
				safeReply(ctx, u, "Could not update the user. Try again later.", err)
			}
			return dispatcher.EndGroups
		}
		if block {
			safeReply(ctx, u, fmt.Sprintf("User %d blocked.", updated.TelegramID), nil)
		} else {
			safeReply(ctx, u, fmt.Sprintf("User %d unblocked.", updated.TelegramID), nil)
		}
	}
	return dispatcher.EndGroups
}

func cmdBlock(ctx *ext.Context, u *ext.Update) error   { return setBlocked(ctx, u, true) }
func cmdUnblock(ctx *ext.Context, u *ext.Update) error { return setBlocked(ctx, u, false) }

type pendingBroadcast struct {
	text      string
	expiresAt time.Time
}

var (
	broadcastMu       sync.Mutex
	pendingBroadcasts = make(map[int64]pendingBroadcast)
)

func cmdBroadcast(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	user, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.CanBroadcast() })
	if !ok {
		return dispatcher.EndGroups
	}
	args := commandArgs(u)
	if len(args) == 0 {
		safeReply(ctx, u, "Usage: /broadcast <message>. Send /broadcast confirm to send.", nil)
		return dispatcher.EndGroups
	}
	if strings.EqualFold(args[0], "confirm") {
		broadcastMu.Lock()
		pending, exists := pendingBroadcasts[user.TelegramID]
		if exists && time.Now().After(pending.expiresAt) {
			delete(pendingBroadcasts, user.TelegramID)
			exists = false
		}
		if exists {
			delete(pendingBroadcasts, user.TelegramID)
		}
		broadcastMu.Unlock()
		if !exists {
			safeReply(ctx, u, "No pending broadcast. Send /broadcast <message> first.", nil)
			return dispatcher.EndGroups
		}
		ids, err := application.Access.AllUserIDs(ctx)
		if err != nil {
			safeReply(ctx, u, "Could not load users for broadcast.", err)
			return dispatcher.EndGroups
		}
		sent, failed := sendBroadcast(ctx, u, ids, pending.text)
		safeReply(ctx, u, fmt.Sprintf("Broadcast finished. Sent: %d, failed: %d.", sent, failed), nil)
		return dispatcher.EndGroups
	}
	text := strings.TrimSpace(u.EffectiveMessage.Text)
	if idx := strings.Index(text, " "); idx >= 0 {
		text = strings.TrimSpace(text[idx+1:])
	}
	if len(text) > 3500 {
		safeReply(ctx, u, "Broadcast message is too long (max 3500 characters).", nil)
		return dispatcher.EndGroups
	}
	ids, err := application.Access.AllUserIDs(ctx)
	if err != nil {
		safeReply(ctx, u, "Could not load users for broadcast.", err)
		return dispatcher.EndGroups
	}
	broadcastMu.Lock()
	pendingBroadcasts[user.TelegramID] = pendingBroadcast{text: text, expiresAt: time.Now().Add(time.Minute)}
	broadcastMu.Unlock()
	safeReply(ctx, u, fmt.Sprintf("Broadcast pending for %d users. Send /broadcast confirm within 1 minute to send it.", len(ids)), nil)
	return dispatcher.EndGroups
}

func sendBroadcast(ctx *ext.Context, u *ext.Update, ids []int64, text string) (int, int) {
	sent := 0
	failed := 0
	for i, id := range ids {
		if i > 0 {
			select {
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				return sent, failed + len(ids) - i
			}
		}
		peer := ctx.PeerStorage.GetInputPeerById(id)
		if peer.Zero() {
			peer = &tg.InputPeerUser{UserID: id}
		}
		_, err := ctx.Raw.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
			Peer:     peer,
			Message:  text,
			RandomID: time.Now().UnixNano(),
		})
		if err != nil {
			failed++
			if utils.Logger != nil {
				utils.Logger.Debug("Broadcast message failed", zap.Int64("user_id", id), zap.Error(err))
			}
		} else {
			sent++
		}
	}
	_ = u
	return sent, failed
}

func cmdLogin(ctx *ext.Context, u *ext.Update) error {
	chatID := userChatID(u)
	if !isPrivateUserChat(ctx, chatID) {
		return dispatcher.EndGroups
	}
	actor, application, ok := requireAdmin(ctx, u, chatID, func(role access.Role) bool { return role.IsAdmin() })
	if !ok {
		return dispatcher.EndGroups
	}
	if application.Admin == nil || !application.Admin.Available() {
		safeReply(ctx, u, "Admin features are disabled.", nil)
		return dispatcher.EndGroups
	}
	args := commandArgs(u)
	var targetID int64
	if len(args) > 0 {
		target, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || target <= 0 {
			safeReply(ctx, u, "Usage: /login [user_id]", nil)
			return dispatcher.EndGroups
		}
		targetID = target
	} else {
		targetID = actor.TelegramID
	}
	code, expires, err := application.Admin.CreateLoginCode(ctx, actor.TelegramID, targetID)
	if err != nil {
		switch {
		case errors.Is(err, admin.ErrForbidden):
			safeReply(ctx, u, "You cannot create a login code for this user.", nil)
		case errors.Is(err, admin.ErrAdminDisabled):
			safeReply(ctx, u, "Admin features are disabled.", nil)
		default:
			safeReply(ctx, u, "Could not create a login code. Try again later.", err)
		}
		return dispatcher.EndGroups
	}
	host := strings.TrimRight(config.ValueOf.Host, "/")
	safeReply(ctx, u, fmt.Sprintf("Admin login code: %s\nOpen %s/admin and enter it.\nThe code expires at %s and can be used once.", code, host, expires.UTC().Format(time.RFC3339)), nil)
	return dispatcher.EndGroups
}
