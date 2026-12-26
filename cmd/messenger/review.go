package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

func money(cents int) string {
	if cents < 0 {
		return fmt.Sprintf("-$%d.%02d", -(cents / 100), -(cents % 100))
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

func (c *conversation) status(ctx context.Context, id string) string {
	if id == "" {
		id = c.active
		if id == "" {
			id = c.last
		}
	}
	if id == "" {
		return c.lang.text("Send orders to find an order, then status ID.")
	}
	c.reviewed = nil
	if c.editing != "" && id != c.active {
		return c.lang.text("You are editing order ") + c.active + c.lang.text(". Finish checkout or cancel that quote before switching orders.")
	}
	o, err := c.load(ctx, id)
	if err == httpError(404) {
		return c.lang.text("Order not found. Send orders to see your IDs.")
	}
	if err != nil {
		return c.lang.text(unavailable)
	}
	c.last = id
	var b strings.Builder
	fmt.Fprintf(&b, c.lang.text("Order %s · %s"), o.ID, c.lang.status(o.Status))
	for i, t := range o.Tracking {
		fmt.Fprintf(&b, c.lang.text("\nShipment %d · %s %s"), i+1, c.lang.status(t.Status), t.Timing)
	}
	if o.Status != "pending" && o.Status != "quoting" {
		if c.active == id {
			c.active = ""
			c.clearDraft()
		}
		if c.active != "" && c.active != id {
			fmt.Fprintf(&b, c.lang.text("\nSend status to resume your current quote for %s."), c.active)
		}
		switch o.Status {
		case "review":
			b.WriteString(c.lang.text("\nAsk the owner to check Amazon. Do not order again until resolved."))
		case "failed":
			b.WriteString(c.lang.text("\nCheck the shared cart before retrying."))
		}
		return b.String()
	}
	if c.active != "" && c.active != id || c.active == "" && (len(c.draft.Items) > 0 || c.draft.Address != "") {
		return b.String() + c.lang.text("\nFinish or cancel your current cart before resuming this order.")
	}
	c.active = id
	if o.Status == "quoting" {
		c.clearDraft()
		return b.String() + c.lang.text("\nWaiting for Amazon. Send status again later.")
	}
	q := o.Quote
	if q == nil || !orderID.MatchString(q.ID) || len(q.ID) < 8 || q.Total <= 0 || len(o.Items) == 0 || o.Address == "" {
		return c.lang.text("Incomplete quote. Check status later.")
	}
	if !time.Now().Before(q.Expires) {
		return c.lang.text("This quote has expired. Send status again for the final order state.")
	}
	if c.editing != "" && c.editing == q.ID {
		return b.String() + c.lang.text("\nEditing your cart. Send checkout to update the quote or cancel to discard it.")
	}
	caps, ok := c.capabilities(ctx)
	if !ok {
		return c.lang.text(unavailable)
	}
	c.clearDraft()
	c.reviewed = q
	c.live = caps.Live
	for _, l := range o.Items {
		title := ""
		for _, i := range q.Items {
			if i.ASIN == l.ASIN {
				title = i.Title
				if i.Seller != "" {
					title += " · " + i.Seller
				}
				if i.Price != nil {
					title += " · " + money(*i.Price)
				}
				break
			}
		}
		fmt.Fprint(&b, "\n", l.describe(title))
	}
	fmt.Fprint(&b, c.lang.text("\nShip to "), o.Address)
	if len(caps.Card) == 4 {
		fmt.Fprint(&b, c.lang.text("\nAssigned card ending in "), caps.Card)
	}
	for i, s := range q.Shipments {
		fmt.Fprintf(&b, c.lang.text("\nShipment %d · %s"), i+1, strings.Join(s.ASINs, ", "))
		if s.Selected.Label != "" {
			fmt.Fprintf(&b, c.lang.text("\nSelected %s %s"), s.Selected.Label, money(s.Selected.Price))
		}
		for j, opt := range s.Options {
			fmt.Fprintf(&b, "\n%d. %s %s", j+1, opt.Label, money(opt.Price))
		}
	}
	for _, row := range q.Breakdown {
		if row.Amount != nil {
			fmt.Fprintf(&b, "\n%s %s", row.Label, money(*row.Amount))
		}
	}
	fmt.Fprintf(&b, c.lang.text("\nShipping %s · Total CAD %s\nExpires %s\nSend delivery SHIPMENT OPTION, edit or cancel."), money(q.Shipping), money(q.Total), q.Expires.UTC().Format("15:04 UTC"))
	if caps.Live {
		fmt.Fprintf(&b, c.lang.text("\nTo purchase, send confirm %s"), q.ID[:8])
	} else {
		b.WriteString(c.lang.text("\nPreview only. Purchasing is disabled."))
	}
	return b.String()
}

func (q *quote) delivery(arg string) ([]choice, bool) {
	if arg == "default" {
		return []choice{}, true
	}
	a, b, _ := strings.Cut(arg, " ")
	i, _ := strconv.Atoi(a)
	j, _ := strconv.Atoi(b)
	if i < 1 || i > len(q.Shipments) || j < 1 || j > len(q.Shipments[i-1].Options) {
		return nil, false
	}
	var choices []choice
	for k, s := range q.Shipments {
		opt := s.Selected
		if k == i-1 {
			opt = s.Options[j-1]
		} else if !slices.Contains(s.Options, opt) {
			continue
		}
		choices = append(choices, choice{s.ASINs, opt})
	}
	return choices, true
}

func (c *conversation) action(ctx context.Context, cmd, arg string) string {
	if (cmd == "cancel" || cmd == "edit") && arg != "" {
		return c.lang.text("Send ") + cmd + c.lang.text(" by itself.")
	}
	if cmd == "cancel" && c.active == "" {
		c.clearDraft()
		return c.lang.text("Local cart cleared. Existing orders are unchanged.")
	}
	q := c.reviewed
	if cmd == "cancel" && c.editing != "" {
		q = &quote{ID: c.editing}
	}
	if q == nil || c.active == "" {
		return c.lang.text("Send status to review a current quote first.")
	}
	body := map[string]any{"quote": q.ID}
	switch cmd {
	case "confirm":
		if !c.live {
			return c.lang.text("Purchasing is disabled.")
		}
		if arg != q.ID[:8] || !time.Now().Before(q.Expires) {
			return c.lang.text("Incorrect or expired code. Send status to review.")
		}
		caps, ok := c.capabilities(ctx)
		if !ok || !caps.Live {
			c.reviewed = nil
			return c.lang.text("Live purchasing unavailable. Send status to review.")
		}
	case "delivery":
		choices, ok := q.delivery(arg)
		if !ok {
			return c.lang.text("Send delivery SHIPMENT OPTION using the numbers shown or delivery default.")
		}
		body["delivery"] = choices
	case "edit":
		o, err := c.load(ctx, c.active)
		if err != nil || o.Status != "pending" || o.Quote == nil || o.Quote.ID != q.ID {
			return c.lang.text("Order changed or unavailable. Send status.")
		}
		c.draft = o.selection
		c.editing = q.ID
		c.reviewed = nil
		return c.cart()
	}
	c.reviewed = nil
	var result order
	id := c.active
	err := api(ctx, c.client, c.token, "/orders/"+id+"/"+cmd, "", body, &result)
	if err == httpError(403) {
		return c.lang.text("Purchasing is disabled.")
	}
	if err == httpError(409) {
		return c.lang.text("Quote changed or expired. Send status.")
	}
	if err != nil || result.ID != id || result.Status == "" {
		return c.lang.text("Result uncertain. Send status before trying again. Do not place another order.")
	}
	if cmd == "cancel" && result.Status == "cancelled" {
		c.clearDraft()
		c.active = ""
		if unwatchOrder(ctx, c.db, c.sender, c.token, id) != nil {
			return c.lang.text("Quote cancelled. An update may still arrive.")
		}
		return c.lang.text("Quote cancelled. No purchase was made.")
	}
	if cmd == "confirm" {
		if result.Status != "pending" && result.Status != "quoting" {
			c.active = ""
		}
		if err := watchOrder(ctx, c.db, c.sender, c.token, id); err != nil {
			return c.lang.text("Automatic updates unavailable. Check status ") + id
		}
	}
	return c.lang.text("Order ") + id + " · " + c.lang.status(result.Status) + c.lang.text(". Send status ") + id + c.lang.text(" to check progress.")
}
