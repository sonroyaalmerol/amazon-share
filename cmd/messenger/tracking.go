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
	Order  struct {
		ID       string
		Status   string
		Tracking []shipmentStatus
	}
}

func initTracking(db *sql.DB) error {
	_, err := db.Exec(`
        CREATE TABLE IF NOT EXISTS languages (member BLOB PRIMARY KEY, language TEXT NOT NULL, fixed INTEGER NOT NULL);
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
		if chat == nil || chat.active != event.Order.ID || event.Order.Status != "pending" {
			return send(ctx, sender, text)
		}
		if chat.editing != "" || chat.reviewed != nil {
			return nil
		}
		review := chat.status(ctx, event.Order.ID)
		if review == chat.lang.text(unavailable) {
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
	header := lang.text("Order ") + o.ID
	terminal := false
	switch o.Status {
	case "pending":
		return header + lang.text(" is ready. Send status ") + o.ID + lang.text(" to review your quote."), false
	case "review":
		return header + lang.text(" needs manual review. Ask the account owner to check Amazon before ordering again."), false
	case "failed":
		return header + lang.text(" failed. Check the shared cart before trying again."), true
	case "expired":
		return header + lang.text(" expired."), true
	case "delivered", "partially_delivered", "cancelled":
		terminal = true
	case "ordered", "arriving", "shipped", "out_for_delivery", "delayed":
	default:
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s • %s", header, lang.status(o.Status))
	for i, shipment := range o.Tracking {
		fmt.Fprintf(&b, lang.text("\nShipment %d • %s"), i+1, lang.status(shipment.Status))
		if shipment.Timing != "" {
			fmt.Fprintf(&b, " • %s", strings.Join(strings.Fields(shipment.Timing), " "))
		}
	}
	return b.String(), terminal
}
