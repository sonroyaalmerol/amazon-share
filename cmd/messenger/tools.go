package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

type property struct {
	name     string
	schema   map[string]any
	required bool
}

func param(name, kind, description string) property {
	return property{name, map[string]any{"type": kind, "description": description}, true}
}

func listParam(name, kind, description string) property {
	return property{name, map[string]any{"type": "array", "items": map[string]string{"type": kind}, "description": description}, true}
}

func (p property) optional() property {
	p.required = false
	return p
}

func tool(name, description string, properties ...property) any {
	fields, required := map[string]any{}, []string{}
	for _, p := range properties {
		fields[p.name] = p.schema
		if p.required {
			required = append(required, p.name)
		}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": description,
		"parameters": map[string]any{"type": "object", "properties": fields, "required": required},
	}}
}

var shoppingTools = []any{
	tool("look_up_products", "Open one or more Amazon products from links or 10 character ASINs found in the conversation, orders or notes. The app sends photos.",
		listParam("products", "string", "Links or ASINs, copied exactly.")),
	tool("product_details", "Everything known about the product being discussed or a listed one: price, rating, description, features, specifications, availability, delivery estimate, returns and all colors, sizes and styles.",
		param("listed", "integer", "Number of a listed product. Leave out for the product being discussed.").optional()),
	tool("show_choices", "Numbered colors, sizes or styles of the product being discussed. The app sends numbered photos, so keep these numbers when you list them.",
		param("page", "integer", "Page, 8 per page.").optional()),
	tool("choose_option", "Select a color, size or style and, if the member said how many, put it in the cart. Values left out stay as selected.",
		listParam("choices", "string", "The closest available values, copied exactly, such as [\"Black\", \"Large\"]. May be empty to only set a quantity."),
		param("number", "integer", "Number from show_choices, instead of choices.").optional(),
		param("quantity", "integer", "1 to 10. Leave out if the member has not said how many.").optional(),
		param("listed", "integer", "Number of the listed product this is about, when several are listed.").optional()),
	tool("add_listed", "Put the listed products waiting for quantities in the cart.",
		listParam("quantities", "integer", "One number per listed product in the listed order. 0 skips one.")),
	tool("view_cart", "Show the cart that is not bought yet."),
	tool("change_quantity", "Set the quantity of an item in the cart or in the order under review.",
		param("line", "integer", "Position in the cart or order."), param("quantity", "integer", "1 to 10, or 0 to take it out.")),
	tool("set_address", "Set where the cart goes and request the total. Also changes the address of the order under review.",
		param("address", "string", "A placeholder such as [address 2], or the name, street or postal code the member gave.")),
	tool("list_addresses", "Saved addresses used before with this service, as placeholders."),
	tool("get_total", "Ask Amazon for the full total with tax and delivery for the cart. Buys nothing."),
	tool("review_order", "Show the current order again with its total, address and delivery choices, or say where it is."),
	tool("change_delivery", "Pick another delivery choice for the order under review and request a new total.",
		param("option", "integer", "Number of the delivery choice in the review.")),
	tool("buy_order", "Buy the order under review with real money. Only when the member's latest message clearly says to buy it."),
	tool("cancel_order", "Drop the order under review, or empty the cart. Cannot undo a purchase."),
	tool("get_orders", "All orders of this member, newest first, with items, prices, totals, dates, delivery status and packages.",
		param("page", "integer", "Page, 20 per page.").optional(),
		param("show", "boolean", "True when the member asked to see the list of orders. The app then shows five per page itself.").optional()),
	tool("open_order", "Latest details of one order from get_orders. An order still waiting for a yes is shown for review.",
		param("number", "integer", "The order's number in get_orders.")),
	tool("add_amounts", "Add up dollar amounts exactly. Repeat an amount for several of it and use negative numbers to subtract.",
		listParam("amounts", "number", "Amounts in dollars.")),
	tool("accept_personalization_terms", "Accept Amazon's terms for a personalized item. Only after the member got the link to the terms and agreed."),
	tool("personalize", "Fill in one field of a personalized item, in order from the first field.",
		param("field", "integer", "Field number."), param("value", "string", "The text or the exact choice.")),
	tool("personalization_choices", "Allowed choices for a field of a personalized item.",
		param("field", "integer", "Field number."), param("page", "integer", "Page.").optional()),
	tool("search_notes", "Search notes from earlier chats that are no longer in the conversation, such as products looked at last week.",
		param("search", "string", "A few words, or empty for the latest notes.")),
	tool("set_language", "Keep replying in one language, when the member asks for it.",
		property{"language", map[string]any{"type": "string", "enum": []string{"english", "tagalog", "cebuano", "auto"}}, true}),
	tool("turn_ai_off", "Stop AI from reading this member's messages and delete its notes. Only when the member asks for that."),
}

type toolArguments struct {
	Products   []string
	Choices    []string
	Quantities []int
	Amounts    []float64
	Listed     int
	Number     int
	Quantity   *int
	Line       int
	Option     int
	Page       int
	Field      int
	Show       bool
	Address    string
	Value      string
	Search     string
	Language   string
}

// unmask puts the real values back into what the model asked for.
func (c *conversation) unmask(args *toolArguments) {
	args.Products = slices.Clone(args.Products)
	for _, list := range [][]string{args.Products, args.Choices} {
		for i := range list {
			list[i] = c.vault.reveal(list[i])
		}
	}
	for _, value := range []*string{&args.Address, &args.Value, &args.Search} {
		*value = c.vault.reveal(*value)
	}
}

// use runs one tool and returns what the model gets to read.
func (c *conversation) use(ctx context.Context, t *turn, call toolCall) string {
	if t.final != "" {
		return "Skipped."
	}
	var args toolArguments
	if s := strings.TrimSpace(call.Function.Arguments); s != "" && json.Unmarshal([]byte(s), &args) != nil {
		return "Those arguments don't fit this tool. Nothing was done."
	}
	sent := args.Products
	c.unmask(&args)
	for i, product := range sent {
		if args.Products[i] != product && shortURL(args.Products[i]) == "" && productASIN(args.Products[i]) == "" {
			return "That is not an Amazon product link. Nothing was opened."
		}
	}
	before := c.reviewed
	result := c.run(ctx, t, call.Function.Name, args)
	if c.reviewed != nil && c.reviewed != before && t.final == "" {
		t.review = result
		return "Shown to the member below your message:\n" + result
	}
	return result
}

func (c *conversation) run(ctx context.Context, t *turn, name string, args toolArguments) string {
	page := ""
	if args.Page > 1 {
		page = " " + strconv.Itoa(args.Page)
	}
	switch name {
	case "look_up_products":
		return c.lookUp(ctx, args.Products)
	case "product_details":
		if args.Listed > 0 {
			if args.Listed > c.ready() {
				return "There is no listed product with that number."
			}
			return c.queue[args.Listed-1].details()
		}
		return c.product.details()
	case "show_choices":
		return c.direct(ctx, "variants"+page, "")
	case "choose_option":
		return c.chooseOption(ctx, args)
	case "add_listed":
		if c.ready() == 0 {
			return "No listed products are waiting."
		}
		if len(args.Quantities) != c.ready() || slices.ContainsFunc(args.Quantities, func(n int) bool { return n < 0 }) {
			return fmt.Sprintf("Nothing added. Give one quantity for each of the %d listed products, 0 or more.", c.ready())
		}
		return c.addEach(ctx, args.Quantities, "")
	case "view_cart":
		return c.cart(ctx, false)
	case "change_quantity":
		if args.Quantity == nil {
			return "Give a quantity. Nothing was changed."
		}
		if *args.Quantity == 0 {
			return c.direct(ctx, fmt.Sprintf("remove %d", args.Line), "")
		}
		return c.direct(ctx, fmt.Sprintf("qty %d %d", args.Line, *args.Quantity), "")
	case "set_address":
		t.private = true
		c.named = ""
		return c.setAddress(ctx, args.Address, t.messageID)
	case "list_addresses":
		if _, err := c.loadOrders(ctx); err != nil {
			return c.lang.text(unavailable)
		}
		if len(c.vault.places) == 0 {
			return "None used yet. The member can give a name or street and Amazon's saved addresses are searched for it."
		}
		return strings.Join(c.vault.places, "\n")
	case "get_total":
		if named := c.named; c.assumed && named != "" && named != c.draft.Address {
			c.named = "" // Once is enough, the name may have been about something else.
			return "No total requested yet. The suggested address is " + c.draft.Address + ", but the member named someone or somewhere that fits " + named + ". Call set_address with the right one, or ask which."
		}
		return c.direct(ctx, "checkout", t.messageID)
	case "review_order":
		return c.direct(ctx, "status", "")
	case "change_delivery":
		if c.reviewed == nil || args.Option < 1 || args.Option > len(c.deliveries) {
			return "That choice is not in the current review. Use review_order first."
		}
		return c.direct(ctx, c.deliveries[args.Option-1], "")
	case "buy_order":
		return c.buy(ctx, t)
	case "cancel_order":
		return c.direct(ctx, "cancel", "")
	case "get_orders":
		return c.orderData(ctx, t, max(args.Page, 1), args.Show)
	case "open_order":
		if args.Number < 1 || args.Number > len(c.orders) {
			return "There is no order with that number. Use get_orders first."
		}
		return c.direct(ctx, "status "+c.orders[args.Number-1], "")
	case "add_amounts":
		cents := 0
		for _, amount := range args.Amounts {
			if math.Abs(amount) > 1e7 {
				return "That amount is too large."
			}
			cents += int(math.Round(amount * 100))
		}
		return fmt.Sprintf("%d amounts add up to %s", len(args.Amounts), money(cents))
	case "accept_personalization_terms":
		return c.direct(ctx, "accept terms", "")
	case "personalize":
		t.private = true
		c.vault.learnItem(item{Customization: map[string]string{"": args.Value}})
		return c.direct(ctx, fmt.Sprintf("set %d %s", args.Field, args.Value), "")
	case "personalization_choices":
		return c.direct(ctx, fmt.Sprintf("options %d%s", args.Field, page), "")
	case "search_notes":
		return c.vault.mask(c.recall(ctx, args.Search))
	case "set_language":
		c.lang = c.lang.base()
		reply := c.chooseLanguage(ctx, "language "+args.Language)
		c.lang = c.lang.plain()
		c.product.lang = c.lang
		return reply
	case "turn_ai_off":
		if !c.setChat(ctx, true) {
			return c.lang.text(unavailable)
		}
		t.forgotten = true
		t.final = c.lang.base().text(chatIsOff)
		return t.final
	}
	return "There is no such tool."
}

func (c *conversation) lookUp(ctx context.Context, products []string) string {
	var links []string
	for _, product := range products {
		product = strings.TrimSpace(product)
		link := shortURL(product)
		source := strings.TrimPrefix(link, "https://")
		if link == "" {
			asin := productASIN(product)
			if asin == "" {
				asin = productASIN("asin " + product)
			}
			link, source = "asin "+asin, asin
		}
		if source == "" || !c.history.mentions(source) && !slices.Contains(c.vault.links, link) && !slices.Contains(c.vault.links, product) {
			return "That is not a product link or ASIN from the conversation. Nothing was opened. Ask for the Amazon link."
		}
		if !slices.Contains(links, link) {
			links = append(links, link)
		}
	}
	if len(links) == 0 {
		return "Give at least one link."
	}
	reply := c.open(ctx, links)
	if c.product.Item.ASIN != "" {
		reply += "\n" + c.product.details()
	}
	return reply
}

func (c *conversation) chooseOption(ctx context.Context, args toolArguments) string {
	quantity := 0
	if args.Quantity != nil {
		quantity = *args.Quantity
	}
	if quantity < 0 || quantity > 10 {
		return c.lang.text("I can only get 1 to 10 of these. Pick a number in there.")
	}
	if n := c.ready(); c.step == askEach && n > 0 {
		if args.Listed < 1 || args.Listed > n {
			return "Several products are listed. Say which one with listed, or use add_listed. Nothing was changed."
		}
		c.focus(args.Listed - 1)
	}
	if args.Number > 0 {
		c.wanted = quantity
		return c.direct(ctx, fmt.Sprintf("variant %d", args.Number), "")
	}
	return c.pick(ctx, quantity, args.Choices)
}

func (c *conversation) setAddress(ctx context.Context, address, messageID string) string {
	if len(c.vault.places) == 0 {
		if _, err := c.loadOrders(ctx); err != nil {
			return c.lang.text(unavailable)
		}
	}
	label := address
	if !slices.Contains(c.vault.places, address) {
		if strings.TrimSpace(address) == "" || placeholder.MatchString(address) {
			return "There is no such saved address. Nothing was changed."
		}
		var fits []string
		for _, place := range c.vault.places {
			if containsWords(place, address) {
				fits = append(fits, place)
			}
		}
		switch {
		case len(fits) == 1:
			label = fits[0]
		case len(fits) > 1:
			return "Several saved addresses fit. Nothing was changed yet. Ask which one:\n" + strings.Join(fits, "\n")
		}
	}
	if !slices.Contains(c.vault.places, label) {
		c.vault.hide(label)
	}
	return c.direct(ctx, "address "+label, messageID)
}

// buy places the order under review. The member must have been sent that exact
// total before writing, and a separate check must read their words as a yes.
func (c *conversation) buy(ctx context.Context, t *turn) string {
	if c.reviewed == nil && len(c.draft.Items) > 0 {
		return "Nothing was bought. There is no total for this cart yet. If items and address are settled, call get_total now. The member can say yes once they have seen it."
	}
	if c.reviewed == nil {
		return "Nothing was bought. The order has to be shown first. " + c.direct(ctx, "status", "")
	}
	if c.seen != c.reviewed.ID || c.received.Before(c.seenAt) {
		return "Nothing was bought. The member wrote this before seeing this total. Ask whether to buy it now."
	}
	if c.live && !c.agent.agrees(ctx, c.history.said, t.masked, c.chatSession) {
		return "Nothing was bought. That message is not a clear yes. Ask plainly whether to buy it for " + money(c.reviewed.Total) + "."
	}
	t.final = c.direct(ctx, "confirm "+c.reviewed.code(), "")
	return t.final
}

// details describes a product for the model, without photos and links.
func (s productSelection) details() string {
	p := s.Product
	if p.ASIN == "" {
		return "No product is open."
	}
	if runes := []rune(p.Description); len(runes) > 2000 {
		p.Description = string(runes[:2000])
	}
	p.Images, p.VariantImages, p.Variants = nil, nil, nil
	data, err := json.Marshal(p)
	if err != nil {
		return "No details available."
	}
	return "Details: " + string(data) + "\nSelected: " + choiceLabel(s.Item.Variant) + "\nAvailable choices: " + s.options()
}

func (c *conversation) orderData(ctx context.Context, t *turn, page int, show bool) string {
	const size = 20
	orders, err := c.loadOrders(ctx)
	if err != nil {
		return c.lang.text(unavailable)
	}
	c.orders = nil
	listed := ""
	for _, o := range orders {
		c.orders = append(c.orders, o.ID)
	}
	if show {
		shown := ""
		if page > 1 {
			shown = strconv.Itoa(page)
		}
		t.list = c.listOrders(ctx, shown)
		if len(orders) == 0 {
			return t.list
		}
		// The list shows five at a time, so give the model the page around it.
		if from := (page - 1) * 5; from < len(orders) {
			listed = fmt.Sprintf("Orders %d to %d of %d are listed below your message.\n", from+1, min(from+5, len(orders)), len(orders))
		}
		page = (page-1)*5/size + 1
	}
	if len(orders) == 0 {
		return "No orders yet."
	}
	if (page-1)*size >= len(orders) {
		return "There are no orders on that page."
	}
	var b strings.Builder
	bought, total := 0, 0
	for _, o := range orders {
		if o.bought() && o.Quote != nil {
			bought++
			total += o.Quote.Total
		}
	}
	fmt.Fprintf(&b, "%d orders, newest first. %d were bought and have a known total, together %s with tax and delivery.\n", len(orders), bought, money(total))
	end := min(page*size, len(orders))
	for i, o := range orders[(page-1)*size : end] {
		fmt.Fprintf(&b, "\nOrder %d, %s, bought: %t, status: %s", (page-1)*size+i+1, o.Created.Local().Format("Mon Jan 2 2006"), o.bought(), o.state(c.lang))
		if o.Quote != nil {
			fmt.Fprintf(&b, ", total %s of which delivery %s, sent to %s", money(o.Quote.Total), money(o.Quote.Shipping), o.Address)
			for _, row := range o.Quote.Breakdown {
				if row.Amount != nil {
					fmt.Fprintf(&b, "; %s %s", strings.TrimRight(row.Label, ": "), money(*row.Amount))
				}
			}
		}
		for _, l := range o.Items {
			fmt.Fprintf(&b, "\n  %s, ASIN %s", o.describe(l, true), l.ASIN)
			if o.Quote == nil {
				continue
			}
			for _, item := range o.Quote.Items {
				if item.ASIN == l.ASIN && item.Price != nil {
					fmt.Fprintf(&b, ", listed price %s", money(*item.Price))
				}
			}
		}
		if len(o.Tracking) > 1 {
			b.WriteString("\n  " + strings.ReplaceAll(o.packages(c.lang, "\n"), "\n", "\n  "))
		}
	}
	if end < len(orders) {
		fmt.Fprintf(&b, "\n\nMore orders on page %d.", page+1)
	}
	if show {
		b.WriteString("\n\n" + listed + "Do not list them again.")
	}
	return b.String()
}
