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
	Problem    string
	Matches    []string  `json:"address_matches"`
	Created    time.Time `json:"created_at"`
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
	chatOff       bool
	noticed       bool
	met           bool
	chatSession   string
	history       history
	client        *http.Client
	db            *sql.DB
	sender, token string
	product       productSelection
	draft         selection
	titles        map[string]string
	images        map[string]string
	photos        []photo
	addresses     []string
	matches       []string
	lastAddress   string
	assumed       bool
	active        string
	last          string
	editing       string
	key           string
	reviewed      *quote
	live          bool
	step          step
	nudged        step
	queue         []productSelection
	wanted        int
	more          string
	orders        []string
	deliveries    []string
}

const help = `Here's how it works:
1. Send me your Amazon links, one or several at once.
2. I'll ask how many you want and where to send it.
3. I'll show you the full price.
Nothing is bought until you say so.

You can also reply:
CART to see your cart
ORDERS to see your orders
CANCEL to stop`

var orderID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (c *conversation) handle(ctx context.Context, text, messageID string) string {
	text = strings.TrimSpace(text)
	c.photos = nil
	if text == unreadableCard {
		if c.token == "" {
			return ""
		}
		return c.lang.text(noCardLink)
	}
	if c.token != "" {
		if c.step != c.nudged {
			c.nudged = ""
		}
		if c.step == askAddress && typedAddress(text) {
			text = "address " + text
		}
		if reply := c.chooseLanguage(ctx, text); reply != "" {
			return reply
		}
		if reply, ok := c.answerEach(ctx, text, messageID); ok {
			return reply
		}
		command, reply := c.answer(ctx, text)
		if reply != "" {
			return reply
		}
		if command != "" {
			return c.direct(ctx, command, messageID)
		}
		if reply, ok := c.pickPlain(ctx, text); ok {
			return reply
		}
		if greeting(text) {
			return c.greet(ctx, text)
		}
		if reply, ok := c.sharedProduct(ctx, text); ok {
			return reply
		}
		if c.agent != nil && !c.chatOff && conversational(text) {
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
			return c.lang.text("I'm connected, but shopping isn't set up for you yet.")
		}
		return ""
	}
	if cmd == "help" {
		msg := c.lang.text(introduction) + "\n\n" + c.lang.text(help)
		if c.agent != nil {
			if c.chatOff {
				msg += c.lang.text(chatHint)
			} else {
				msg += "\n\n" + c.lang.text("You can also just talk to me in your own words. AI reads those messages, so please leave out private details. To turn that off, reply CHAT OFF.")
			}
		}
		return msg + "\n\n" + languageHelp
	}
	if shoppingCommands[cmd] {
		c.step = ""
		defer func() {
			if c.step == "" && c.reviewed != nil {
				c.step = askReview
			}
		}()
	}
	if reply, ok := c.lookup(ctx, text); ok {
		if n := c.wanted; cmd == "variant" && n > 0 && c.product.unavailable() == "" {
			return c.change(ctx, "add", strconv.Itoa(n), messageID)
		}
		return reply
	}
	switch cmd {
	case "orders":
		return c.listOrders(ctx, arg)
	case "addresses":
		return c.listAddresses(ctx, arg)
	case "status", "track":
		return c.status(ctx, arg)
	case "confirm", "delivery", "cancel", "edit":
		return c.action(ctx, cmd, arg)
	case "cart":
		return c.cart(ctx, true)
	case "checkout":
		return c.checkout(ctx, messageID)
	case "add", "buy", "remove", "qty", "address":
		return c.change(ctx, cmd, arg, messageID)
	}
	return ""
}

func (c *conversation) waiting() string {
	c.step = askResume
	return c.lang.text("You already have an order waiting on you. Want to see it? Reply YES.")
}

func (c *conversation) lookup(ctx context.Context, text string) (string, bool) {
	c.product.more = ""
	c.product.photos = nil
	reply, ok := c.product.handle(ctx, c.client, c.token, text)
	if !ok {
		return "", false
	}
	c.step = ""
	c.more = c.product.more
	c.photos = c.product.photos
	cmd, _, _ := strings.Cut(strings.ToLower(text), " ")
	if productASIN(text) != "" {
		c.wanted = 0
	}
	if cmd == "variant" && c.product.unavailable() == "" && len(c.product.Product.Fields) == 0 {
		if n, _ := strconv.Atoi(strings.TrimSpace(text[len(cmd):])); n > 0 && n <= len(c.product.Product.Variants) {
			reply = c.product.picked()
		}
	}
	if p := c.product.Product; cmd == "asin" && p.ASIN != "" {
		c.remember(ctx, "Looked at %s, ASIN %s", shortTitle(p.Title, 90), p.ASIN)
	}
	switch {
	case cmd == "variants" && len(c.product.Product.Variants) > 0:
		c.step = askChoice
	case cmd != "options" && c.product.unavailable() == "":
		c.step = askQuantity
	}
	return reply, true
}

func (c *conversation) showProduct() string {
	if c.product.unavailable() == "" {
		c.step = askQuantity
	}
	return c.product.summary()
}

// reopen lets a member change an order that already has a total. It returns a
// reply when that is not possible.
func (c *conversation) reopen(ctx context.Context) string {
	if c.active == "" || c.editing != "" {
		return ""
	}
	o, err := c.load(ctx, c.active)
	switch {
	case err != nil:
		c.step = askResume
		return c.lang.text(unavailable)
	case o.Status == "quoting":
		c.step = waitPrice
		return c.lang.text("I'm still getting the total for your other items. Send me that again once it's here.")
	case o.Status == "pending" && o.Quote != nil && time.Now().Before(o.Quote.Expires):
		c.edit(o)
	default:
		c.active = ""
		c.clearDraft()
		if o.Status == "pending" || o.Status == "expired" {
			c.draft = o.selection
		}
	}
	return ""
}

func (c *conversation) edit(o order) {
	c.draft = o.selection
	c.titles = map[string]string{}
	for _, i := range o.Quote.Items {
		c.titles[i.ASIN] = i.Title
	}
	c.editing = o.Quote.ID
	c.reviewed = nil
}

func (c *conversation) change(ctx context.Context, cmd, arg, messageID string) string {
	if cmd == "add" || cmd == "buy" {
		n, _ := strconv.Atoi(arg)
		if arg == "" {
			n = 1
		}
		if msg := c.product.check(n); msg != "" {
			if c.product.unavailable() == "" {
				c.step = askQuantity
			}
			return msg
		}
	}
	if cmd != "address" || arg != "" {
		if reply := c.reopen(ctx); reply != "" {
			return reply
		}
	}
	items := c.draft.Items
	n, _ := strconv.Atoi(arg)
	switch cmd {
	case "address":
		if n > 0 && n <= len(c.addresses) {
			arg = c.addresses[n-1]
		} else if _, err := strconv.Atoi(arg); err == nil && len(arg) < 3 || arg == "" {
			return c.listAddresses(ctx, "")
		}
		label := strings.Join(strings.Fields(arg), " ")
		if len(label) > 512 {
			c.step = askAddress
			return c.lang.text("That's too long. Just the name or street is fine.")
		}
		var fits []string
		for _, address := range c.matches {
			if containsWords(address, label) {
				fits = append(fits, address)
			}
		}
		if len(fits) == 1 {
			label = fits[0]
		}
		c.matches = nil
		c.assumed = false
		c.draft.Address = label
	case "add", "buy":
		if arg == "" {
			n = 1
		}
		if !c.put(c.product, n) {
			return c.lang.text(cartFull)
		}
		return c.added(ctx, n, messageID)
	case "qty", "remove":
		index, count, _ := strings.Cut(arg, " ")
		i, _ := strconv.Atoi(index)
		if i < 1 || i > len(items) {
			return c.lang.text("I don't see that number in your cart. Reply CART to check.")
		}
		if cmd == "remove" {
			if count != "" {
				return c.lang.text("One at a time please, like REMOVE 1.")
			}
			delete(c.titles, items[i-1].ASIN)
			c.draft.Items = slices.Delete(items, i-1, i)
		} else {
			q, _ := strconv.Atoi(count)
			if q < 1 || q > 10 {
				return c.lang.text("I can only get 1 to 10 of these. Pick a number in there.")
			}
			items[i-1].Quantity = q
		}
	}
	c.key = ""
	if len(c.draft.Items) == 0 {
		if cmd == "address" && len(c.queue) == 0 {
			return c.lang.text("Got it. Now send me an Amazon link for what you want.")
		}
		return c.cart(ctx, false)
	}
	if cmd == "address" {
		return c.checkout(ctx, messageID)
	}
	return c.lines() + "\n\n" + c.question(ctx)
}

// put adds a product to the cart or changes its quantity there. It reports
// false when the cart is full.
func (c *conversation) put(p productSelection, n int) bool {
	c.key = ""
	for i, l := range c.draft.Items {
		if l.ASIN == p.Item.ASIN {
			c.draft.Items[i].Quantity = n
			return true
		}
	}
	if len(c.draft.Items) >= maxItems {
		return false
	}
	if c.titles == nil {
		c.titles = map[string]string{}
	}
	c.titles[p.Item.ASIN] = p.Product.Title
	if c.images == nil {
		c.images = map[string]string{}
	}
	c.images[p.Item.ASIN] = p.Product.photo()
	c.draft.Items = append(c.draft.Items, line{p.Item, n})
	return true
}

// added confirms only the new item and moves on to what is still unknown.
func (c *conversation) added(ctx context.Context, n int, messageID string) string {
	c.wanted = 0
	c.rememberItem(ctx, c.product, n)
	return c.proceed(ctx, c.lang.format("Got it, %s.", line{c.product.Item, n}.describe(c.product.Product.Title)), " ", messageID)
}

func (c *conversation) proceed(ctx context.Context, ack, gap, messageID string) string {
	// Without a message ID the model chose this, so a new total still needs a yes.
	if c.editing != "" && messageID != "" && len(c.queue) == 0 {
		return ack + gap + c.checkout(ctx, messageID)
	}
	return ack + "\n\n" + c.question(ctx)
}

func (c *conversation) rememberItem(ctx context.Context, p productSelection, quantity int) {
	c.remember(ctx, "Put %d in the cart: %s (%s), ASIN %s", quantity, shortTitle(p.Product.Title, 90), choiceLabel(p.Item.Variant), p.Item.ASIN)
}

// cart is the full recap. Show it only when asked for or after a break.
func (c *conversation) cart(ctx context.Context, manage bool) string {
	if c.active != "" && c.editing == "" {
		return c.status(ctx, "")
	}
	if len(c.draft.Items) == 0 && len(c.queue) > 0 {
		return c.next()
	}
	if len(c.draft.Items) == 0 {
		return c.lang.text("Your cart is empty. Send me an Amazon link to add something.")
	}
	text := c.lines()
	if manage {
		text += "\n\n" + c.lang.text("To take out item 1, reply REMOVE 1.\nTo get 3 of item 1, reply QTY 1 3.")
	}
	if c.draft.Address != "" && !c.assumed {
		text += "\n\n" + c.lang.format("Send to: %s", c.draft.Address) + "\n" + c.lang.text("Wrong address? Reply ADDRESS.")
	}
	return text + "\n\n" + c.question(ctx)
}

func (c *conversation) lines() string {
	var b strings.Builder
	b.WriteString(c.lang.text("Your cart:"))
	for i, l := range c.draft.Items {
		fmt.Fprintf(&b, "\n%d. %s", i+1, l.describe(c.titles[l.ASIN]))
	}
	return b.String()
}

// question asks for the one thing still missing before the total.
func (c *conversation) question(ctx context.Context) string {
	if len(c.queue) > 0 {
		return c.next()
	}
	if c.draft.Address == "" {
		if err := c.loadAddresses(ctx); err != nil {
			c.step = askAddress
			return c.lang.text(unavailable)
		}
		if c.lastAddress == "" {
			return c.askAddress("")
		}
		c.draft.Address = c.lastAddress
		c.assumed = true
	}
	if c.assumed {
		c.step = askSame
		return c.lang.format("Same address as last time?\n%s", c.draft.Address) + "\n\n" +
			c.lang.text("If so, reply YES and I'll check the total with tax and delivery. Nothing gets bought yet. If not, reply NO.")
	}
	c.step = askPrice
	return c.lang.text("Want me to check the total with tax and delivery? Nothing gets bought yet.\nOr send another link if there's more to add.")
}

func (l line) describe(title string) string {
	if title == "" {
		title = l.ASIN
	}
	text := fmt.Sprintf("%d × %s", l.Quantity, shortTitle(title, 60))
	for _, v := range []string{choiceLabel(l.Variant), variantLabel(l.Customization)} {
		if v != "" {
			text += " (" + strings.Join(strings.Fields(v), " ") + ")"
		}
	}
	return text
}

func (o order) name(lang language) string {
	if o.Quote == nil {
		return lang.text("Your order")
	}
	for i, item := range o.Quote.Items {
		if item.Title == "" {
			continue
		}
		name := shortTitle(item.Title, 45)
		if rest := len(o.Quote.Items) - 1; i == 0 && rest > 0 {
			return lang.format("%s and %d more", name, rest)
		}
		return name
	}
	return lang.text("Your order")
}

func (c *conversation) loadOrders(ctx context.Context) ([]order, error) {
	var list struct{ Orders []order }
	err := api(ctx, c.client, c.token, "/orders", "", nil, &list)
	return list.Orders, err
}

func (o order) bought() bool {
	switch o.Status {
	case "ordered", "arriving", "shipped", "out_for_delivery", "delayed", "delivered", "partially_delivered":
		return true
	}
	return false
}

func (c *conversation) loadAddresses(ctx context.Context) error {
	orders, err := c.loadOrders(ctx)
	if err != nil {
		return err
	}
	c.addresses = nil
	c.lastAddress = ""
	bought := false
	for _, o := range orders {
		if o.Address != "" && o.Quote != nil && !slices.Contains(c.addresses, o.Address) {
			c.addresses = append(c.addresses, o.Address)
		}
		// Orders come newest first. An address that was bought to beats one only quoted.
		if o.Address != "" && o.Quote != nil && (c.lastAddress == "" || !bought && o.bought()) {
			c.lastAddress, bought = o.Address, o.bought()
		}
	}
	return nil
}

func (c *conversation) page(lines []string, arg, command string) string {
	const size = 8
	page := 1
	if arg != "" {
		page, _ = strconv.Atoi(arg)
	}
	c.more = ""
	if page < 1 || page > (len(lines)+size-1)/size {
		return c.lang.text("There's nothing more to show.")
	}
	var b strings.Builder
	for i := (page - 1) * size; i < min(page*size, len(lines)); i++ {
		fmt.Fprintf(&b, "%d. %s\n", i+1, lines[i])
	}
	if page*size < len(lines) {
		c.more = fmt.Sprintf("%s %d", command, page+1)
		b.WriteString(c.lang.text("To see more, reply MORE.") + "\n")
	}
	return b.String()
}

func (c *conversation) listAddresses(ctx context.Context, arg string) string {
	if err := c.loadAddresses(ctx); err != nil {
		return c.lang.text(unavailable)
	}
	return c.askAddress(arg)
}

func (c *conversation) askAddress(arg string) string {
	c.step = askAddress
	c.more = ""
	if len(c.addresses) == 0 {
		return c.lang.text("Where should I send it? Just the name or street is fine, I'll find the saved address on Amazon.")
	}
	return c.lang.text("Where should I send it?") + "\n" + c.page(c.addresses, arg, "addresses") + "\n" +
		c.lang.text("Send me the number. If it's not there, just the name or street is fine.")
}

func (c *conversation) listOrders(ctx context.Context, arg string) string {
	orders, err := c.loadOrders(ctx)
	if err != nil {
		return c.lang.text(unavailable)
	}
	c.orders = nil
	var lines []string
	for _, o := range orders {
		c.orders = append(c.orders, o.ID)
		name := o.name(c.lang)
		if !o.Created.IsZero() {
			name += " (" + o.Created.Format("Jan 2") + ")"
		}
		lines = append(lines, name+": "+c.lang.status(o.Status))
	}
	if len(lines) == 0 {
		return c.lang.text("You don't have any orders yet. Send me an Amazon link to start one.")
	}
	c.step = askOrder
	return c.lang.text("Your orders:") + "\n" + c.page(lines, arg, "orders") + "\n" + c.lang.text("Reply with a number to see that order.")
}

const unavailable = "Sorry, I'm having trouble right now. Please try again in a few minutes."

func (c *conversation) capabilities(ctx context.Context) (capabilities, bool) {
	var caps capabilities
	err := api(ctx, c.client, c.token, "/capabilities", "", nil, &caps)
	return caps, err == nil && caps.Currency == "CAD"
}

func (c *conversation) checkout(ctx context.Context, messageID string) string {
	if c.active != "" && c.editing == "" {
		return c.status(ctx, "")
	}
	if len(c.queue) > 0 {
		return c.next() // Nothing the member sent may be left out silently.
	}
	if len(c.draft.Items) == 0 || c.draft.Address == "" {
		return c.cart(ctx, false)
	}
	if _, ok := c.capabilities(ctx); !ok {
		c.step = askPrice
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
		c.step = askAddress
		return c.lang.text("Something's off with the cart or the address. Where should it go again?")
	case httpError(409):
		return c.lang.text("Your order has changed. Reply ORDERS to check it first.")
	}
	if err != nil || o.Status == "" || !orderID.MatchString(o.ID) || c.editing != "" && o.ID != c.active {
		if c.editing != "" {
			c.step = askResume
			return c.lang.text("I'm not sure that change went through. Reply YES to check.")
		}
		c.step = askPrice
		return c.lang.text("I didn't get an answer. Reply YES and I'll ask again. You won't be charged.")
	}
	c.active = o.ID
	c.last = o.ID
	c.remember(ctx, "Asked for the total of %d cart items", len(c.draft.Items))
	c.clearDraft()
	c.step = waitPrice
	return c.lang.text("Okay, I'll check the total with Amazon.") + " " + c.follow(ctx, o.ID)
}

func (c *conversation) follow(ctx context.Context, id string) string {
	if err := watchOrder(ctx, c.db, c.sender, c.token, id); err != nil {
		return c.lang.text("Reply STATUS in a few minutes to check.")
	}
	return c.lang.text("I'll message you here when there's news.")
}

// addressProblem asks for the address again and lists the saved ones that fit.
func (o order) addressProblem(lang language) string {
	if len(o.Matches) == 0 {
		return lang.format("I couldn't find \"%s\" in the saved addresses. Try just the name, the street or the postal code. If it's a new address, the person who runs this Amazon account needs to add it first.", o.Address)
	}
	lines := []string{lang.format("More than one saved address fits \"%s\". Which one?", o.Address)}
	for i, address := range o.Matches {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, address))
	}
	return strings.Join(append(lines, "", lang.text("Just send me the number.")), "\n")
}

// retry puts an order whose total failed back in the cart. Only the address is
// asked again when that was the problem. Nothing was bought at this stage.
func (c *conversation) retry(o order) bool {
	if o.Status != "failed" || len(o.Items) == 0 ||
		c.active != o.ID && (c.active != "" || len(c.draft.Items) > 0) {
		return false
	}
	c.active = ""
	c.clearDraft()
	c.draft.Items = o.Items
	if o.Problem != "address" {
		c.draft.Address = o.Address
		c.step = askPrice
		if o.Address == "" {
			c.step = askAddress
		}
		return true
	}
	if len(o.Matches) > 0 {
		c.addresses = o.Matches
		c.matches = o.Matches
	}
	c.step = askAddress
	return true
}

const tryAgain = "Amazon wouldn't give me a total just now, sorry. Nothing was bought and your cart is still here. Want me to try again? If it keeps happening, the person who runs this Amazon account may need to check it."

func (c *conversation) clearDraft() {
	c.assumed = false
	c.draft = selection{}
	c.key = ""
	c.editing = ""
	c.reviewed = nil
	c.live = false
	c.deliveries = nil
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
