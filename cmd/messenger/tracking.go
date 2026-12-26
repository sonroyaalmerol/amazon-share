package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type orderEvent struct {
	Cursor int64
	Order  order
}

func initTracking(db *sql.DB) error {
	_, err := db.Exec(`
        CREATE TABLE IF NOT EXISTS languages (member BLOB PRIMARY KEY, language TEXT NOT NULL, fixed INTEGER NOT NULL);
        CREATE TABLE IF NOT EXISTS chats (member BLOB PRIMARY KEY, off INTEGER NOT NULL);
        CREATE TABLE IF NOT EXISTS memories (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            member BLOB NOT NULL,
            created INTEGER NOT NULL,
            note TEXT NOT NULL
        );
        CREATE INDEX IF NOT EXISTS memories_member ON memories (member, id);
        CREATE TABLE IF NOT EXISTS watches (
            member BLOB NOT NULL,
            order_id TEXT NOT NULL,
            PRIMARY KEY (member, order_id)
        );
        CREATE TABLE IF NOT EXISTS cursors (
            member BLOB PRIMARY KEY,
            cursor INTEGER NOT NULL
        )`)
	return err
}

func trackingMember(sender, token string) []byte {
	key := sha256.Sum256([]byte(sender + "\x00" + token))
	return key[:]
}

func watchOrder(ctx context.Context, db *sql.DB, sender, token, orderID string) error {
	if !validID(sender) || token == "" || orderID == "" {
		return errors.New("missing member or order")
	}
	_, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO watches VALUES (?, ?)", trackingMember(sender, token), orderID)
	return err
}

func unwatchOrder(ctx context.Context, db *sql.DB, sender, token, orderID string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM watches WHERE member = ? AND order_id = ?", trackingMember(sender, token), orderID)
	return err
}

func orderNotifications(chats map[string]*conversation, send func(context.Context, string, string) error) notifyMember {
	return func(ctx context.Context, sender string, event orderEvent, text string) error {
		chat := chats[sender]
		if chat != nil {
			if chat.retry(event.Order) && event.Order.Problem != "address" {
				return send(ctx, sender, chat.lang.text(tryAgain))
			}
		}
		if chat == nil || chat.active != event.Order.ID || event.Order.Status != "pending" {
			return send(ctx, sender, text)
		}
		if chat.editing != "" || chat.reviewed != nil {
			return nil
		}
		review := chat.status(ctx, event.Order.ID)
		if chat.lang.says(review, unavailable) {
			return errors.New("quote unavailable")
		}
		if err := send(ctx, sender, review); err != nil {
			chat.reviewed = nil
			return err
		}
		return nil
	}
}

type notifyMember func(context.Context, string, orderEvent, string) error

func pollTracking(ctx context.Context, db *sql.DB, client *http.Client, members map[string]string, send notifyMember) error {
	var result error
	for sender, token := range members {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if token == "" || !validID(sender) {
			continue
		}
		if err := pollMember(ctx, db, client, sender, token, send); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func pollMember(ctx context.Context, db *sql.DB, client *http.Client, sender, token string, send notifyMember) error {
	member := trackingMember(sender, token)
	var cursor int64
	var lang language
	err := db.QueryRowContext(ctx, `
        SELECT COALESCE((SELECT cursor FROM cursors WHERE member = ?), 0), COALESCE((SELECT language FROM languages WHERE member = ?), '')
        WHERE EXISTS (SELECT 1 FROM watches WHERE member = ?)`, member, member, member).Scan(&cursor, &lang)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	var feed struct{ Events []orderEvent }
	if err := api(ctx, client, token, fmt.Sprintf("/events?after=%d", cursor), "", nil, &feed); err != nil {
		return err
	}
	if feed.Events == nil {
		return errors.New("missing order events")
	}
	for i, event := range feed.Events {
		if event.Cursor <= cursor || event.Order.ID == "" || event.Order.Status == "" {
			return errors.New("invalid order event")
		}
		cursor = event.Cursor
		var watched bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM watches WHERE member = ? AND order_id = ?)", member, event.Order.ID).Scan(&watched); err != nil {
			return err
		}
		text, terminal := event.notification(lang)
		if watched && text != "" {
			if err := send(ctx, sender, event, text); err != nil {
				return err
			}
			if terminal {
				if err := unwatchOrder(ctx, db, sender, token, event.Order.ID); err != nil {
					return err
				}
			}
		} else if i != len(feed.Events)-1 {
			continue
		}
		if _, err := db.ExecContext(ctx, "INSERT OR REPLACE INTO cursors VALUES (?, ?)", member, cursor); err != nil {
			return err
		}
	}
	return nil
}

func (e orderEvent) notification(lang language) (string, bool) {
	o := e.Order
	name := o.name(lang)
	terminal := false
	switch o.Status {
	case "pending":
		return lang.format("The full price is ready for: %s\nReply ORDERS to see it.", name), false
	case "review":
		return lang.format("%s: I'm not sure this order went through. Please ask the person who runs this Amazon account to check, and don't order it again yet.", name), false
	case "failed":
		if o.Problem == "address" {
			return o.addressProblem(lang), true
		}
		return lang.format("%s: Sorry, I couldn't get a total from Amazon. Nothing was bought. Send me the link again to retry.", name), true
	case "expired":
		return lang.format("%s: You didn't answer in time, so I let it go. Nothing was bought. Send me the link again if you still want it.", name), true
	case "delivered", "partially_delivered", "cancelled":
		terminal = true
	case "ordered", "arriving", "shipped", "out_for_delivery", "delayed":
	default:
		return "", false
	}
	return "📦 " + name + ": " + lang.status(o.Status) + shipmentLines(lang, o.Tracking), terminal
}

func shipmentLines(lang language, shipments []shipmentStatus) string {
	var b strings.Builder
	for i, shipment := range shipments {
		text := lang.status(shipment.Status)
		if timing := strings.Join(strings.Fields(shipment.Timing), " "); timing != "" {
			text += ", " + timing
		}
		if len(shipments) == 1 {
			b.WriteString("\n" + text)
		} else {
			b.WriteString("\n" + lang.format("Package %d: %s", i+1, text))
		}
	}
	return b.String()
}
