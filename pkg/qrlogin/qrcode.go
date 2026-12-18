// This file is a part of EverythingSuckz/TG-FileStreamBot
// And is licenced under the Affero General Public License.
// Any distributions of this code MUST be accompanied by a copy of the AGPL
// with proper attribution to the original author(s).

package qrlogin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/mdp/qrterminal"
)

type CustomWriter struct {
	LineLength int
}

func (w *CustomWriter) Write(p []byte) (n int, err error) {
	for _, c := range p {
		if c == '\n' {
			w.LineLength++
		}
	}
	return os.Stdout.Write(p)
}

func printQrCode(data string, writer *CustomWriter) {
	qrterminal.GenerateHalfBlock(data, qrterminal.L, writer)
}

func clearQrCode(writer *CustomWriter) {
	for i := 0; i < writer.LineLength; i++ {
		fmt.Printf("\033[F\033[K")
	}
	writer.LineLength = 0
}

func GenerateQRSession(apiId int, apiHash string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fmt.Println("Generating QR session...")
	reader := bufio.NewReader(os.Stdin)
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	sessionStorage := &session.StorageMemory{}
	client := telegram.NewClient(apiId, apiHash, telegram.Options{
		UpdateHandler:  dispatcher,
		SessionStorage: sessionStorage,
		Device: telegram.DeviceConfig{
			DeviceModel:   "Pyrogram",
			SystemVersion: runtime.GOOS,
			AppVersion:    "2.0",
		},
	})
	var stringSession string
	qrWriter := &CustomWriter{}
	var tickerMu sync.Mutex
	var cancelTicker context.CancelFunc
	defer func() {
		tickerMu.Lock()
		if cancelTicker != nil {
			cancelTicker()
		}
		tickerMu.Unlock()
	}()

	err := client.Run(ctx, func(ctx context.Context) error {
		authorization, err := client.QR().Auth(ctx, loggedIn, func(ctx context.Context, token qrlogin.Token) error {
			if qrWriter.LineLength == 0 {
				fmt.Printf("\033[F\033[K")
			}
			clearQrCode(qrWriter)
			printQrCode(token.URL(), qrWriter)
			qrWriter.Write([]byte("\nTo log in, Open your Telegram app and go to Settings > Devices > Scan QR and scan the QR code.\n"))

			tickerMu.Lock()
			if cancelTicker != nil {
				cancelTicker()
			}
			tickerCtx, stopTicker := context.WithCancel(context.Background())
			cancelTicker = stopTicker
			tickerMu.Unlock()

			go func(ctx context.Context, token qrlogin.Token) {
				ticker := time.NewTicker(1 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						expiresIn := time.Until(token.Expires())
						if expiresIn <= 0 {
							return
						}
						fmt.Printf("\rThis code expires in %s", expiresIn.Truncate(time.Second))
					}
				}
			}(tickerCtx, token)
			return nil
		})
		if err != nil {
			if !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
				return err
			}
			tickerMu.Lock()
			if cancelTicker != nil {
				cancelTicker()
				cancelTicker = nil
			}
			tickerMu.Unlock()
			fmt.Println("\n2FA password is required, enter it below: ")
			passkey, readErr := reader.ReadString('\n')
			if readErr != nil {
				return readErr
			}
			strippedPasskey := strings.TrimSpace(passkey)
			authorization, err = client.Auth().Password(ctx, strippedPasskey)
			if err != nil {
				return fmt.Errorf("password login failed: %w", err)
			}
		}
		if authorization == nil {
			return errors.New("authorization is nil")
		}
		user, err := client.Self(ctx)
		if err != nil {
			return err
		}
		if user.Username == "" {
			fmt.Println("Logged in as ", user.FirstName, user.LastName)
		} else {
			fmt.Println("Logged in as @", user.Username)
		}
		res, err := sessionStorage.LoadSession(ctx)
		if err != nil {
			return err
		}
		type jsonDataStruct struct {
			Version int
			Data    session.Data
		}
		var jsonData jsonDataStruct
		if err := json.Unmarshal(res, &jsonData); err != nil {
			return err
		}
		stringSession, err = EncodeToPyrogramSession(&jsonData.Data, int32(apiId))
		if err != nil {
			return err
		}
		fmt.Println("Your pyrogram session string:", stringSession)
		if _, err := client.API().MessagesSendMessage(
			ctx,
			&tg.MessagesSendMessageRequest{
				NoWebpage: true,
				Peer:      &tg.InputPeerSelf{},
				Message:   "Your pyrogram session string: " + stringSession,
			},
		); err != nil {
			fmt.Fprintln(os.Stderr, "warning: failed to send session to Saved Messages:", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}
