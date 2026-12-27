package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	meta "go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	app "go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type config struct {
	Cookies map[cookies.MetaCookieName]string `json:"cookies"`
	Members map[string]string                 `json:"members"`
}

func validID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func readConfig(r io.Reader) (config, error) {
	var cfg config
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF {
		return config{}, errors.New("invalid Messenger configuration")
	}
	self := cfg.Cookies[cookies.FBCookieCUser]
	if cfg.Cookies != nil && !cfg.validSession() {
		return config{}, errors.New("missing Facebook session or invalid c_user")
	}
	if len(cfg.Members) == 0 {
		return config{}, errors.New("no allowed senders")
	}
	seen := make(map[string]bool)
	for id, token := range cfg.Members {
		if token != "" && (seen[token] || strings.TrimSpace(token) != token) {
			return config{}, errors.New("each shopping sender needs a distinct token without surrounding whitespace")
		}
		seen[token] = true
		if !validID(id) || id == self {
			return config{}, errors.New("expected a numeric sender ID distinct from c_user")
		}
	}
	return cfg, nil
}

func connect(ctx context.Context, cfg config, db *sqlstore.Container) (*whatsmeow.Client, error) {
	device, err := db.GetFirstDevice(ctx)
	if err != nil {
		return nil, errors.New("cannot load encrypted chat device")
	}
	self := cfg.Cookies[cookies.FBCookieCUser]
	if device.ID != nil && (device.ID.User != self || device.ID.Server != types.MessengerServer) {
		return nil, errors.New("device belongs to another account")
	}
	jar := &cookies.Cookies{Platform: meta.Facebook}
	jar.UpdateValues(cfg.Cookies)
	client := messagix.NewClient(jar, zerolog.Nop(), &messagix.Config{})
	user, _, err := client.LoadMessagesPage(ctx)
	if err != nil || user == nil || strconv.FormatInt(user.GetFBID(), 10) != self {
		return nil, errors.New("Facebook login failed or account mismatch, check session locally")
	}
	client.SetDevice(device)
	if device.ID == nil {
		if client.RegisterE2EE(ctx, user.GetFBID()) != nil {
			return nil, errors.New("Messenger device registration failed")
		}
		if device.Save(ctx) != nil {
			return nil, errors.New("cannot persist registered device")
		}
	}
	prepared, err := client.PrepareE2EEClient()
	if err != nil {
		return nil, errors.New("cannot prepare Messenger device")
	}
	return prepared, nil
}

func message(text string) *app.ConsumerApplication {
	return &app.ConsumerApplication{Payload: &app.ConsumerApplication_Payload{
		Payload: &app.ConsumerApplication_Payload_Content{Content: &app.ConsumerApplication_Content{
			Content: &app.ConsumerApplication_Content_MessageText{MessageText: &waCommon.MessageText{Text: &text}},
		}},
	}}
}

type request struct {
	to              types.JID
	token, text, id string
	received        time.Time
}

func (cfg config) incoming(evt *events.FBMessage, since time.Time) (request, bool) {
	i := evt.Info
	if i.IsFromMe || i.IsGroup || i.Chat.Server != types.MessengerServer || i.Chat != i.Sender.ToNonAD() || i.Timestamp.Before(since) || i.ID == "" {
		return request{}, false
	}
	token, ok := cfg.Members[i.Sender.User]
	if !ok {
		return request{}, false
	}
	text := messageText(evt)
	if text == "" || len(text) > 4096 {
		return request{}, false
	}
	return request{i.Chat, token, text, i.ID, time.Now()}, true
}

func listen(ctx context.Context, client *whatsmeow.Client, cfg config, report func(string), tracking *sql.DB) error {
	queue := make(chan request, 16)
	failed := make(chan struct{}, 1)
	since := time.Now()
	client.AddEventHandler(func(event any) {
		switch e := event.(type) {
		case *events.Connected:
			report("connected")
		case *events.Disconnected:
			report("disconnected")
		case events.PermanentDisconnect:
			select {
			case failed <- struct{}{}:
			default:
			}
		case *events.FBMessage:
			if req, ok := cfg.incoming(e, since); ok {
				select {
				case queue <- req:
					fmt.Fprintln(os.Stderr, "Message received.")
				default:
					fmt.Fprintln(os.Stderr, "Inbox busy, skipped request.")
				}
			} else if _, member := cfg.Members[e.Info.Sender.User]; member && !e.Info.IsFromMe && !e.Info.IsGroup {
				fmt.Fprintf(os.Stderr, "Skipped a member message. Type %T, sent before connecting %t.\n", e.Message, e.Info.Timestamp.Before(since))
			}
		case *events.UndecryptableMessage:
			fmt.Fprintln(os.Stderr, "Could not decrypt a message.")
		}
	})
	if client.ConnectContext(ctx) != nil {
		return errors.New("Messenger connection failed")
	}
	defer client.Disconnect()
	send := func(ctx context.Context, sender, text string) error {
		to := types.NewJID(sender, types.MessengerServer)
		for text != "" {
			part := text
			if len(text) > 1800 {
				n := strings.LastIndexByte(text[:1800], '\n')
				if n <= 0 {
					n = 1800
					for text[n]&0xc0 == 0x80 {
						n--
					}
				}
				part = text[:n]
			}
			sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			_, err := client.SendFBMessage(sendCtx, to, message(part), nil)
			cancel()
			if err != nil {
				return err
			}
			text = strings.TrimPrefix(text[len(part):], "\n")
		}
		return nil
	}
	chats := map[string]*conversation{}
	reply := func(ctx context.Context, sender, text string) error {
		if chat := chats[sender]; chat != nil && len(chat.photos) > 0 {
			if err := sendPhotos(ctx, client, sender, chat.photos); err != nil {
				fmt.Fprintln(os.Stderr, "Product photo skipped:", err)
			}
			chat.photos = nil
		}
		err := send(ctx, sender, text)
		if chat := chats[sender]; chat != nil && err == nil {
			chat.delivered()
		}
		return err
	}
	agent := newShoppingAgent(os.Getenv("OLLAMA_API_KEY"), os.Getenv("OPENCODE_GO_API_KEY"))
	// Every member's chat exists from the start, so updates follow its settings.
	for sender, token := range cfg.Members {
		chat := &conversation{agent: agent, client: catalogClient, db: tracking, sender: sender, token: token}
		if err := chat.loadLanguage(ctx); err != nil {
			return errors.New("cannot load Messenger language")
		}
		if err := chat.loadChat(ctx); err != nil {
			return errors.New("cannot load Messenger chat setting")
		}
		chats[sender] = chat
	}
	notify := orderNotifications(chats, reply)
	updates := time.NewTicker(10 * time.Second)
	defer updates.Stop()
	var inbox inbox
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-failed:
			return errors.New("Messenger session ended, check login")
		case <-updates.C:
			if client.IsConnected() && pollTracking(ctx, tracking, catalogClient, cfg.Members, notify) != nil {
				fmt.Fprintln(os.Stderr, "Messenger update failed. Will retry.")
			}
		case req := <-queue:
			inbox.add(req)
			for ctx.Err() == nil {
				inbox.drain(queue)
				req, ok := inbox.next()
				if !ok {
					break
				}
				chat := chats[req.to.User]
				chat.received = req.received
				withTyping(ctx, client, req.to, func() {
					answer := chat.handle(ctx, req.text, req.id)
					if answer == "" {
						return
					}
					if reply(ctx, req.to.User, answer) != nil {
						chat.reviewed = nil
						fmt.Fprintln(os.Stderr, "Messenger reply failed.")
					}
				})
			}
		}
	}
}

func run(ctx context.Context) error {
	if len(os.Args) != 2 {
		return errors.New("usage: messenger PRIVATE_DIRECTORY")
	}
	if os.Chdir(os.Args[1]) != nil {
		return errors.New("cannot open private directory")
	}
	lock, err := os.Open(".")
	if err != nil {
		return errors.New("cannot open private directory")
	}
	defer lock.Close()
	dir, err := lock.Stat()
	if err != nil || dir.Mode().Perm()&0077 != 0 {
		return errors.New("private directory requires mode 0700")
	}
	f, err := os.Open("messenger.json")
	if err != nil {
		return errors.New("cannot open messenger.json")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("messenger.json requires mode 0600")
	}
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("cannot lock device directory")
	}
	cfg, err := readConfig(f)
	if err != nil {
		return err
	}
	db, err := sqlstore.New(ctx, "sqlite3", "file:device.db?_foreign_keys=on", nil)
	if err != nil {
		return errors.New("cannot open Messenger device database")
	}
	defer db.Close()
	tracking, err := sql.Open("sqlite3", "file:tracking.db")
	if err != nil {
		return errors.New("cannot open tracking database")
	}
	defer tracking.Close()
	if initTracking(tracking) != nil {
		return errors.New("cannot initialize tracking database")
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	return supervise(ctx, cfg, tick.C, func(ctx context.Context, cfg config, report func(string)) error {
		startup, cancel := context.WithTimeout(ctx, 90*time.Second)
		client, err := connect(startup, cfg, db)
		cancel()
		if err != nil {
			return err
		}
		return listen(ctx, client, cfg, report, tracking)
	})
}

func main() {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
