package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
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

func (q *quote) code() string {
	sum := sha256.Sum256([]byte(q.ID))
	return fmt.Sprintf("%04d", binary.BigEndian.Uint32(sum[:])%10000)
}

func (c *conversation) price(cents int) string {
	if cents == 0 {
		return c.lang.text("free")
	}
	return money(cents)
}

const askToBuy = "Should I buy it? Just tell me, or let me know what to change."

func (c *conversation) howToBuy() string {
	if !c.live {
		return c.lang.text("This is only a practice run. Buying is turned off, so nothing will be charged.")
	}
	if c.lang != c.lang.base() {
		return c.lang.text(askToBuy)
	}
	return c.lang.format("To buy it, reply BUY %s", c.reviewed.code())
}

func (c *conversation) status(ctx context.Context, id string) string {
	if id == "" {
		id = c.active
		if id == "" {
			id = c.last
		}
	}
	if id == "" {
		return c.listOrders(ctx, "")
	}
	c.reviewed = nil
	if c.editing != "" && id != c.active {
		return c.lang.text("Please finish the order you're changing first. Reply CART to see it, or CANCEL to stop.")
	}
	o, err := c.load(ctx, id)
	if err == httpError(404) {
		return c.lang.text("I couldn't find that order. Reply ORDERS to see your list.")
	}
	if err != nil {
		c.step = askResume
		return c.lang.text(unavailable)
	}
	c.last = id
	if c.retry(o) {
		if o.Problem == "address" {
			return o.addressProblem(c.lang)
		}
		return c.lang.text(tryAgain)
	}
	if o.Status != "pending" && o.Status != "quoting" {
		if c.active == id {
			c.active = ""
			c.clearDraft()
		}
		text := o.progress(c.lang)
		switch o.Status {
		case "review":
			text += "\n\n" + c.lang.text("Please ask the person who runs this Amazon account to check it. Don't order it again yet.")
		case "failed":
			text += "\n\n" + c.lang.text("Nothing was bought. Send me the link again if you still want it.")
		}
		if c.active != "" {
			text += "\n\n" + c.waiting()
		}
		return text
	}
	if c.active != "" && c.active != id || c.active == "" && len(c.draft.Items) > 0 {
		return o.progress(c.lang) + "\n\n" + c.lang.text("You have another cart open. Finish it first, or reply CANCEL to empty it.")
	}
	c.active = id
	if o.Status == "quoting" {
		c.clearDraft()
		c.step = waitPrice
		return c.lang.text("I'm still waiting for Amazon's price.") + " " + c.follow(ctx, id)
	}
	q := o.Quote
	if q == nil || !orderID.MatchString(q.ID) || len(q.ID) < 8 || q.Total <= 0 || len(o.Items) == 0 || o.Address == "" {
		return c.lang.text("The price isn't complete yet. Reply STATUS in a few minutes.")
	}
	if !time.Now().Before(q.Expires) {
		return c.lang.text("That price has run out. Nothing was bought. Reply STATUS in a minute to check.")
	}
	if c.editing != "" && c.editing == q.ID {
		return c.cart(ctx, true)
	}
	caps, ok := c.capabilities(ctx)
	if !ok {
		c.step = askResume
		return c.lang.text(unavailable)
	}
	c.clearDraft()
	c.reviewed = q
	c.live = caps.Live
	c.step = askReview
	return c.review(o, caps)
}

func (c *conversation) review(o order, caps capabilities) string {
	q := o.Quote
	var b strings.Builder
	b.WriteString(bold(c.lang.text("Here's your order:")))
	c.photos = nil
	for _, l := range o.Items {
		c.photos = append(c.photos, photo{url: c.images[l.ASIN]})
		title, extra := "", ""
		for _, i := range q.Items {
			if i.ASIN == l.ASIN {
				title = i.Title
				if i.Price != nil {
					extra = " · " + money(*i.Price)
				}
				if i.Seller != "" {
					extra += " · " + c.lang.format("sold by %s", i.Seller)
				}
				break
			}
		}
		fmt.Fprintf(&b, "\n• %s%s", l.describe(title), extra)
	}
	b.WriteString("\n\n" + c.lang.format("Send to: %s", o.Address))
	if len(caps.Card) == 4 {
		b.WriteString("\n" + c.lang.format("Card ending in %s", caps.Card))
	}
	var others []string
	for i, s := range q.Shipments {
		if s.Selected.Label != "" {
			text := fmt.Sprintf("%s (%s)", s.Selected.Label, c.price(s.Selected.Price))
			if len(q.Shipments) > 1 {
				b.WriteString("\n" + c.lang.format("Package %d: %s", i+1, text))
			} else {
				b.WriteString("\n" + c.lang.format("Delivery: %s", text))
			}
		}
		for j, opt := range s.Options {
			if opt == s.Selected {
				continue
			}
			c.deliveries = append(c.deliveries, fmt.Sprintf("delivery %d %d", i+1, j+1))
			text := fmt.Sprintf("%s (%s)", opt.Label, c.price(opt.Price))
			if len(q.Shipments) > 1 {
				text = c.lang.format("Package %d: %s", i+1, text)
			}
			others = append(others, fmt.Sprintf("%d. %s", len(c.deliveries), text))
		}
	}
	b.WriteString("\n")
	for _, row := range q.Breakdown {
		label := strings.TrimRight(row.Label, ": ")
		switch label {
		case "Order Total", "Shipping & Handling", "Free Shipping":
			continue // Shown below as the delivery cost and the total.
		}
		if row.Amount != nil && *row.Amount != 0 {
			fmt.Fprintf(&b, "\n%s: %s", label, money(*row.Amount))
		}
	}
	b.WriteString("\n" + c.lang.format("Delivery cost: %s", c.price(q.Shipping)))
	b.WriteString("\n" + bold(c.lang.format("TOTAL: %s Canadian", money(q.Total))))
	b.WriteString("\n\n" + c.howToBuy())
	if change := c.lang.text("To change the items, reply EDIT. To stop, reply CANCEL."); c.lang == c.lang.base() {
		b.WriteString("\n" + change)
	}
	if len(others) > 0 {
		heading := c.lang.text("For a different delivery, reply with its number:")
		if c.lang != c.lang.base() {
			heading = c.lang.text("Other delivery choices:")
		}
		b.WriteString("\n\n" + heading + "\n" + strings.Join(others, "\n"))
	}
	minutes := int((time.Until(q.Expires) + time.Minute - 1) / time.Minute)
	b.WriteString("\n\n" + c.lang.format("This price is good for the next %d min.", minutes))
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
	if cmd == "cancel" {
		c.queue = nil
	}
	if cmd == "cancel" && c.active == "" {
		c.clearDraft()
		return c.lang.text("Okay, your cart is empty now. Nothing was bought.")
	}
	q := c.reviewed
	if cmd == "cancel" && c.editing != "" {
		q = &quote{ID: c.editing}
	}
	if q == nil || c.active == "" {
		if c.active == "" {
			return c.lang.text("There's no order ready for that. Reply ORDERS to see your orders.")
		}
		return c.lang.text("Let me show you the order first.") + "\n\n" + c.status(ctx, "")
	}
	body := map[string]any{"quote": q.ID}
	switch cmd {
	case "confirm":
		if !c.live {
			return c.howToBuy()
		}
		if arg != q.code() && arg != q.ID[:8] {
			return c.lang.text("That number doesn't match, so nothing was bought.") + " " + c.howToBuy()
		}
		if !time.Now().Before(q.Expires) {
			c.reviewed = nil
			c.step = askResume
			return c.lang.text("That price has run out, so nothing was bought. Reply YES to check again.")
		}
		caps, ok := c.capabilities(ctx)
		if !ok || !caps.Live {
			c.reviewed = nil
			c.step = askResume
			return c.lang.text("I can't buy right now, so nothing was bought. Reply YES to check again.")
		}
	case "delivery":
		choices, ok := q.delivery(arg)
		if !ok {
			return c.lang.text("That delivery isn't on the list. Reply STATUS to see it again.")
		}
		body["delivery"] = choices
	case "edit":
		o, err := c.load(ctx, c.active)
		if err != nil || o.Status != "pending" || o.Quote == nil || o.Quote.ID != q.ID {
			return c.changed(ctx)
		}
		c.edit(o)
		return c.cart(ctx, true)
	}
	c.reviewed = nil
	var result order
	id := c.active
	err := api(ctx, c.client, c.token, "/orders/"+id+"/"+cmd, "", body, &result)
	c.step = askResume
	if err == httpError(403) {
		return c.lang.text("Buying is turned off right now, so nothing was bought.")
	}
	if err == httpError(409) {
		return c.changed(ctx)
	}
	if err != nil || result.ID != id || result.Status == "" {
		return c.lang.text("I'm not sure that went through. Reply YES to check. Please don't order it again yet.")
	}
	if cmd == "cancel" && result.Status == "cancelled" {
		c.clearDraft()
		c.active, c.step = "", ""
		unwatchOrder(ctx, c.db, c.sender, c.token, id)
		return c.lang.text("Okay, it's cancelled. Nothing was bought.")
	}
	if cmd == "confirm" {
		c.queue = nil
		c.remember(ctx, "Confirmed the purchase of the order under review")
		if result.Status != "pending" && result.Status != "quoting" {
			c.active, c.step = "", ""
		}
		return c.lang.text("Thank you! I'm placing your order now.") + " " + c.follow(ctx, id)
	}
	c.step = waitPrice
	return c.lang.text("Okay, I'll check the new total with Amazon.") + " " + c.follow(ctx, id)
}

func (c *conversation) changed(ctx context.Context) string {
	c.editing, c.step = "", ""
	return c.lang.text("Your order has changed. Here's where it is now.") + "\n\n" + c.status(ctx, "")
}
