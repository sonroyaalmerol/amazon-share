package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type line struct {
	item
	Quantity int `json:"quantity"`
}

type selection struct {
	Items   []line `json:"items"`
	Address string `json:"address"`
}
type option struct {
	Label string `json:"label"`
	Price int    `json:"price_cents"`
}
type choice struct {
	ASINs []string `json:"asins"`
	option
}
type shipment struct {
	ASINs    []string
	Options  []option
	Selected option
}
type shipmentStatus struct{ Status, Timing string }
type quote struct {
	ID        string
	Expires   time.Time `json:"expires_at"`
	Total     int       `json:"total_cents"`
	Shipping  int       `json:"shipping_cents"`
	Breakdown []struct {
		Label  string
		Amount *int `json:"amount_cents"`
	}
	Items []struct {
		ASIN, Title, Seller string
		Price               *int `json:"price_cents"`
	}
	Shipments []shipment
}
type order struct {
	ID, Status string
	selection
	Quote    *quote
	Tracking []shipmentStatus
}
type capabilities struct {
	Live     bool
	Card     string `json:"card_last_four"`
	Currency string
}
type conversation struct {
	lang          language
	fixed         bool
	agent         *shoppingAgent
	chatUntil     time.Time
	chatSession   string
	client        *http.Client
	db            *sql.DB
	sender, token string
	product       productSelection
	draft         selection
	titles        map[string]string
	addresses     []string
	active        string
	last          string
	editing       string
	key           string
	reviewed      *quote
	live          bool
}

const help = `Send an Amazon.ca, a.co or amzn.to link or asin B012345678. Use variants or product to see options.
add 2 · add two units
buy · start a single-item cart
cart · review items
qty 1 3 · set line 1 to three units
remove 1 · remove line 1
addresses · choose a previous address
address FULL LABEL · use a saved address
checkout · quote against the real cart
status · review the latest quote
delivery 1 2 · shipment 1, option 2
edit · revise a pending quote
cancel · discard an unconfirmed cart or quote
orders · see history
status ID · check an order`

var orderID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (c *conversation) handle(ctx context.Context, text, messageID string) string {
	text = strings.TrimSpace(text)
	if text == unreadableCard {
		if c.token == "" {
			return ""
		}
		return c.lang.text(noCardLink)
	}
	if c.token != "" {
		if reply := c.chooseLanguage(ctx, text); reply != "" {
			return reply
		}
		if greeting(text) {
			return c.lang.intro() + "\n" + c.guide()
		}
		if reply, ok := c.sharedProduct(ctx, text); ok {
			return reply
		}
		if time.Now().Before(c.chatUntil) && conversational(text) {
			return c.chat(ctx, text)
		}
	}
	reply := c.direct(ctx, text, messageID)
	if reply != "" || c.token == "" {
		return reply
	}
	return c.chat(ctx, text)
}

func conversational(text string) bool {
	cmd, arg, _ := strings.Cut(strings.ToLower(text), " ")
	if arg == "" || cmd == "delivery" && arg == "default" {
		return false
	}
	switch cmd {
	case "add", "remove", "buy", "variant", "variants", "options", "qty", "orders", "addresses", "delivery", "cart", "product":
		return strings.ContainsAny(arg, "abcdefghijklmnopqrstuvwxyz")
	case "status", "track":
		return !orderID.MatchString(strings.TrimSpace(arg))
	}
	return false
}

func (c *conversation) direct(ctx context.Context, text, messageID string) string {
	cmd, arg, _ := strings.Cut(text, " ")
	cmd = strings.ToLower(cmd)
	arg = strings.TrimSpace(arg)
	if cmd == "ping" && arg == "" {
		return "pong"
	}
	if c.token == "" {
		if cmd == "help" {
			return c.lang.text("Send ping to test the connection. Shopping is disabled.")
		}
		return ""
	}
	if cmd == "help" {
		msg := c.lang.intro() + "\n\n" + c.lang.text(help) + "\n" + languageHelp
		if c.agent != nil {
			msg += c.lang.text("\nOptional shopping chat · ask QUESTION or chat on for 15 minutes. Ollama Cloud or OpenCode Go receives free-form questions and cart counts. Keep personal details out of questions.")
		}
		return msg
	}
	if reply, ok := c.product.handle(ctx, c.client, c.token, text); ok {
		return reply
	}
	switch cmd {
	case "orders", "addresses":
		return c.history(ctx, cmd, arg)
	case "status", "track":
		return c.status(ctx, arg)
	case "confirm", "delivery", "cancel", "edit":
		return c.action(ctx, cmd, arg)
	case "cart":
		return c.cart()
	case "checkout":
		if arg != "" {
			return c.lang.text("Send checkout by itself to request a quote.")
		}
		return c.checkout(ctx, messageID)
	case "add", "buy", "remove", "qty", "address":
		if c.active != "" && c.editing == "" {
			return c.lang.text("Send status to check your order. Use edit to change a pending quote.")
		}
		return c.change(cmd, arg)
	}
	return ""
}

func (c *conversation) change(cmd, arg string) string {
	items := c.draft.Items
	n, _ := strconv.Atoi(arg)
	switch cmd {
	case "address":
		if n > 0 && n <= len(c.addresses) {
			arg = c.addresses[n-1]
		} else if _, err := strconv.Atoi(arg); err == nil {
			return c.lang.text("Send addresses first and choose a listed number.")
		}
		label := strings.Join(strings.Fields(arg), " ")
		if label == "" || len(label) > 512 {
			return c.lang.text("Send address followed by the complete saved label including recipient and unit (up to 512 bytes).")
		}
		c.draft.Address = label
	case "add", "buy":
		if cmd == "buy" && len(items) > 0 {
			return c.lang.text("Your cart already has items. Send add to include this product or cart to review.")
		}
		if arg == "" {
			n = 1
		}
		if msg := c.product.check(n); msg != "" {
			return msg
		}
		for i, l := range items {
			if l.ASIN == c.product.Item.ASIN {
				return fmt.Sprintf(c.lang.text("Already in cart. Send qty %d N to change quantity or remove %d to replace it."), i+1, i+1)
			}
		}
		if len(items) >= 10 {
			return c.lang.text("Your cart already has 10 products.")
		}
		if c.titles == nil {
			c.titles = map[string]string{}
		}
		c.titles[c.product.Item.ASIN] = c.product.Product.Title
		c.draft.Items = append(items, line{c.product.Item, n})
	case "qty", "remove":
		index, count, _ := strings.Cut(arg, " ")
		i, _ := strconv.Atoi(index)
		if i < 1 || i > len(items) {
			return c.lang.text("Send cart to see line numbers.")
		}
		if cmd == "remove" {
			if count != "" {
				return c.lang.text("Send remove followed by one line number.")
			}
			delete(c.titles, items[i-1].ASIN)
			c.draft.Items = slices.Delete(items, i-1, i)
		} else {
			q, _ := strconv.Atoi(count)
			if q < 1 || q > 10 {
				return c.lang.text("Send qty LINE QUANTITY with a quantity from 1 to 10.")
			}
			items[i-1].Quantity = q
		}
	}
	c.key = ""
	return c.cart()
}

func (c *conversation) cart() string {
	if c.active != "" && c.editing == "" {
		return c.lang.text("Send status to review order ") + c.active + "."
	}
	var b strings.Builder
	for i, l := range c.draft.Items {
		fmt.Fprintf(&b, "%d. %s\n", i+1, l.describe(c.titles[l.ASIN]))
	}
	if c.draft.Address != "" {
		fmt.Fprintln(&b, c.lang.text("Ship to"), c.draft.Address)
	}
	switch {
	case len(c.draft.Items) == 0:
		b.WriteString(c.lang.text("Your cart is empty. Choose a product and send add."))
	case c.draft.Address == "":
		b.WriteString(c.lang.text("Send addresses or address followed by the complete saved Amazon address, including recipient and unit."))
	default:
		b.WriteString(c.lang.text("Send checkout for a quote. This changes the shared Amazon cart. No purchase until you confirm."))
	}
	return b.String()
}

func (l line) describe(title string) string {
	parts := []string{fmt.Sprintf("%d × %s", l.Quantity, l.ASIN)}
	for _, v := range []string{title, variantLabel(l.Variant), variantLabel(l.Customization)} {
		if v != "" {
			parts = append(parts, strings.Join(strings.Fields(v), " "))
		}
	}
	return strings.Join(parts, " · ")
}

func (c *conversation) history(ctx context.Context, cmd, arg string) string {
	var list struct{ Orders []order }
	if api(ctx, c.client, c.token, "/orders", "", nil, &list) != nil {
		return c.lang.text(unavailable)
	}
	var lines []string
	if cmd == "addresses" {
		c.addresses = nil
	}
	for _, o := range list.Orders {
		if cmd == "addresses" {
			if o.Address != "" && !slices.Contains(c.addresses, o.Address) {
				c.addresses = append(c.addresses, o.Address)
				lines = append(lines, fmt.Sprintf("%d. %s", len(c.addresses), o.Address))
			}
		} else {
			lines = append(lines, o.ID+" · "+c.lang.status(o.Status))
		}
	}
	if len(lines) == 0 {
		if cmd == "addresses" {
			return c.lang.text("No previous labels. Send address followed by the full saved Amazon address, including recipient and unit.")
		}
		return c.lang.text("No orders yet.")
	}
	page := 1
	if arg != "" {
		page, _ = strconv.Atoi(arg)
	}
	if page < 1 || page > (len(lines)+9)/10 {
		return c.lang.text("That page isn't available.")
	}
	out := strings.Join(lines[(page-1)*10:min(page*10, len(lines))], "\n")
	if page*10 < len(lines) {
		out += fmt.Sprintf(c.lang.text("\nFor more send %s %d."), cmd, page+1)
	}
	if cmd == "addresses" {
		return out + c.lang.text("\nSend address N to reuse a previous label. Check it is still saved on Amazon.")
	}
	return out + c.lang.text("\nSend status ID to check an order.")
}

const unavailable = "I couldn't reach Amazon Share. Try again later."

func (c *conversation) capabilities(ctx context.Context) (capabilities, bool) {
	var caps capabilities
	err := api(ctx, c.client, c.token, "/capabilities", "", nil, &caps)
	return caps, err == nil && caps.Currency == "CAD"
}

func (c *conversation) checkout(ctx context.Context, messageID string) string {
	if c.active != "" && c.editing == "" {
		return c.status(ctx, "")
	}
	if len(c.draft.Items) == 0 || c.draft.Address == "" {
		return c.cart()
	}
	if _, ok := c.capabilities(ctx); !ok {
		return c.lang.text(unavailable)
	}
	path := "/orders"
	var body any = c.draft
	if c.editing != "" {
		path += "/" + c.active + "/selection"
		body = struct {
			selection
			Quote string `json:"quote"`
		}{c.draft, c.editing}
	} else if c.key == "" {
		c.key = fmt.Sprintf("messenger-%x", sha256.Sum256([]byte(c.sender+"\x00"+messageID)))
	}
	var o order
	err := api(ctx, c.client, c.token, path, c.key, body, &o)
	switch err {
	case httpError(400), httpError(413):
		return c.lang.text("Check your cart, address and customization length. The order was rejected.")
	case httpError(409):
		return c.lang.text("The order changed. Send orders and check its status before trying again.")
	}
	if err != nil || o.Status == "" || !orderID.MatchString(o.ID) || c.editing != "" && o.ID != c.active {
		if c.editing != "" {
			return c.lang.text("Update uncertain. Send status to reload your order.")
		}
		return c.lang.text("Quote request uncertain. Send checkout again to retry this cart safely.")
	}
	c.active = o.ID
	c.last = o.ID
	c.clearDraft()
	msg := c.lang.text("Order ") + o.ID + " · " + c.lang.status(o.Status) + c.lang.text(". Send status to check it.")
	if err := watchOrder(ctx, c.db, c.sender, c.token, o.ID); err != nil {
		msg += c.lang.text(" Automatic updates unavailable.")
	}
	return msg
}

func (c *conversation) clearDraft() {
	c.draft = selection{}
	c.titles = nil
	c.key = ""
	c.editing = ""
	c.reviewed = nil
	c.live = false
}

func (c *conversation) load(ctx context.Context, id string) (order, error) {
	var o order
	if !orderID.MatchString(id) {
		return o, httpError(404)
	}
	err := api(ctx, c.client, c.token, "/orders/"+id, "", nil, &o)
	if err == nil && (o.ID != id || o.Status == "") {
		err = httpError(502)
	}
	return o, err
}
