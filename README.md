# Amazon Share

A private Go 1.27 HTTP service for one household's Amazon.ca account. A future bot can create and confirm an order of up to ten lines, read its status and poll a durable feed of changes. A member can also choose a delivery option from the quote before confirming. The account owner signs in through Hexium. The bot never receives a browser session, saved payment credentials, a list of addresses or Amazon order numbers.

**Live purchasing is off by default.** The browser adapter uses the retail website. Its selectors are provisional and tested with local pages. Amazon may change checkout, require interaction or reject automation. Check the terms for your account before enabling it. Use a dedicated operating system account on a trusted host. Anyone able to control the browser profile can access the shared account directly.

## Start locally

From the project root on Linux with Go 1.27 installed, run

```sh
go build -o amazon-share ./cmd/amazon-share
install -m 600 config.example.json config.json
./amazon-share token
```

Copy the generated token into the private config in place of `CHANGE_ME`. Generate a fresh token for each additional entry in `members`. Treat each token as permission to spend. Never put tokens in chat messages. Each entry holds a token and the **masked** card label ending in four digits. Two entries cannot share a card label. Never enter a card number, CVV or Amazon password in the config. There is no limit per order or in total.

Run `./amazon-share serve`. The default listener is `127.0.0.1:8787`. Only numeric loopback addresses are accepted. Keep the bot on the same host or use an authenticated encrypted tunnel. Pass `-config /private/path/config.json` before the command to use another file. Relative profile paths and `state/orders.db` resolve beside the config. Protect the entire directory, including backups. The database holds purchase history in plaintext.

The masked card label alone identifies a member, with whitespace normalized. Copy the label from an existing order's details. The service keys history, events and idempotency by the card. A token rotation preserves history. A change to the card label creates a different history, and a database written by the earlier address and card model is not read. Do not reuse a card label between people or use indistinguishable saved cards. The site may show only a card brand and suffix. The server cannot tell two cards apart if Amazon displays them identically. Anyone holding a token can ship to any address saved on the Amazon account, charged to that member's card. The service never adds an address on Amazon.

## Bot contract

Map an authenticated chat identity to its token on the bot's backend. Choose the token from that mapping for every request. Do not let chat text choose the token or the card. The bot sends the address label chosen for each order. Send updates only to the corresponding private conversation. The API trusts whoever presents the token.

Set `TOKEN` privately in the client environment. This example creates a draft for one line.

```sh
base=http://127.0.0.1:8787/v1
curl -sS -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: message-517' \
  -d '{"items":[{"asin":"B012345678","quantity":1}],"address":"YOUR_SAVED_LABEL"}' "$base/orders"
curl -sS -H "Authorization: Bearer $TOKEN" "$base/events?after=0"
```

| Request | Result |
| --- | --- |
| `POST /v1/orders` | Creates a `quoting` order (201). Repeating the same key, lines and address returns the existing record (200) and ignores `delivery`. A different payload for that key, including a different address or reordered lines, conflicts (409). |
| `GET /v1/capabilities` | Returns the live setting, catalog configuration, currency and limits. |
| `POST /v1/orders/{id}/selection` | Replaces items and address on a pending order and requests a fresh quote (202). |
| `POST /v1/products/options` | Reads the product page and returns variants, customization fields and `ready` for an item, without touching the cart. |
| `POST /v1/orders/{id}/delivery` | Sets `delivery` on a pending order, clears its quote and returns the order at `quoting` (202). An empty list clears the stored choices. A non-pending order conflicts (409). Invalid choices return 400. An optional `quote` ID must match the current quote (409). Works while `live` is false. |
| `POST /v1/orders/{id}/confirm` | Sends `{"quote":"<id>"}` with the current quote ID. Moves a pending order to `queued` in live mode (202). A missing or different quote ID conflicts (409). An expired order conflicts (409). Other non-pending orders return the current record (200). Disabled mode returns 403. |
| `GET /v1/orders` | Returns `{"orders":[...]}` for this card, newest first. |
| `GET /v1/orders/{id}` | Returns one order. Unknown ID and other cards' orders both return 404. |
| `GET /v1/events?after=0` | Returns `{"events":[{"cursor":1,"order":{...}}]}` with up to 100 changes after the supplied cursor. |

### Discover and choose a product

Call `GET /v1/capabilities` with the member token before showing checkout controls. The response gives `live`, `product_options`, `currency`, `max_lines`, `max_quantity`, `max_address_bytes` and `quote_lifetime_seconds`. A configured catalog can still be busy (503). An unverifiable product or selection returns 422.

1. Send `{"asin":"B012345678"}` to `POST /v1/products/options`. Use the exact ten-character uppercase ASIN. Discovery uses a separate signed-out profile.
2. Choose an entry in `variants`, keyed by ASIN. Send that ASIN and its full map as `variant` to check the selected product, as in [shirts.json](examples/shirts.json). Recheck each variant for availability and price. When present, `quantities` lists enabled numeric choices within the service limit on the product page. Checkout verifies the requested quantity.
3. If `customizable` is true, get consent before sending `accept_customization_terms: true`. The response then includes `fields` with `label`, `type`, `required` and, where applicable, `values`, `selected` and `max_length`. Send a `customization` map from labels to text or enabled choices, including defaults you intend to keep. See [hat.json](examples/hat.json). Repeat discovery to check dependent fields and `ready`. Check `unsupported` for problems such as file uploads.

Along with `asin` and `title`, the response can include the following fields when the page supplies them.

| Data | Fields |
| --- | --- |
| Product | `byline`, `categories`, `images`, `description`, `features`, `specifications` |
| Reviews | `rating` out of five and `rating_count` |
| Current offer | `price`, `price_cents`, `list_price`, `availability`, `seller`, `ships_from`, `delivery`, `returns` |

Product prices precede customization. Price ranges retain their display text and omit `price_cents`. The signed-in checkout can show different prices and delivery. Seller information is descriptive. The API uses the standard offer and the member's assigned card.

### Create or revise an order

Send `items`, `address` and optionally `delivery` to `POST /v1/orders`. Use a stable `Idempotency-Key` of 1 to 128 ASCII letters, digits or `._:-` per intended purchase. Retry a lost response with the original key, items and address. After an edit, replaying the original request returns the current order.

An order takes 1 to 10 distinct ASINs. Each line combines the product request with `quantity` from 1 to 10. Supply the full saved address label including recipient and unit. The service collapses whitespace and never adds an address. Orders include `id`, `status`, `created_at`, `updated_at`, the current request and, when available, `quote` and `tracking`.

To replace the items or address while pending, send the entire selection to `POST /v1/orders/{id}/selection` with the current quote ID. For example,

```json
{
  "quote": "CURRENT_QUOTE_ID",
  "address": "FULL SAVED LABEL",
  "items": [{"asin": "B012345678", "quantity": 2}]
}
```

This clears prior delivery choices because shipment groups can change. Wait for a fresh pending quote before choosing delivery or confirming. A malformed selection returns 400. A stale quote or non-pending order returns 409.

### Review costs and select delivery

A quote includes `id`, `expires_at`, `total_cents`, `shipping_cents` and `shipments`. All amounts are in CAD cents. Shipping is net of shipping discounts. The optional `items` list identifies each reviewed ASIN and quantity with `title`, `seller` and displayed `price_cents` when identifiable. The optional `breakdown` preserves recognized checkout rows in page order, including taxes, fees, discounts and the total. Each row has a `label` and signed `amount_cents`, or null for an unparsed value. Use `total_cents` directly. Summing rows would double-count the total.

Each shipment lists `asins`, `options` and `selected`. Copy the entire shipment's ASIN set and the exact option label and price to `POST /v1/orders/{id}/delivery`. Include the quote ID to guard against stale edits. For example,

```json
{
  "quote": "CURRENT_QUOTE_ID",
  "delivery": [{"asins": ["B012345678"], "label": "Monday", "price_cents": 599}]
}
```

Omit shipments to use Amazon's defaults. Skip shipments with no options and an empty selected label. An empty array resets all choices. Invalid options leave a pending quote intact. If Amazon changes the choices during a requote, the order can still fail.

Show the fresh quote and get explicit confirmation before sending its ID to the confirm endpoint. The bot holds the authority to do both steps. Checkout requires a positive CAD total no higher than the confirmed total and verifies the quoted lines and delivery.

### Follow a purchase

After verification, `tracking` lists each shipment's `status` and any recognized `timing` text, such as `tomorrow`, as seen when the order was updated. The list follows the order details page. Its positions do not identify quote shipments. Changes to shipment details generate events even if the overall status stays the same. A mix of delivered and cancelled shipments ends tracking as `partially_delivered`.

Poll the event feed separately per card. Start at zero, deliver changes in order and persist the last processed cursor after delivery. Deduplicate by card and cursor across retries. The server does not contact messaging platforms. It tracks purchases it placed or reconciled, with no general access to the account's order history.

## Connect Amazon.ca

1. Install [Hexium](internal/amazon/README.md). Stop the server before using owner commands. Run `./amazon-share login` on a graphical desktop as the same OS user that runs the service. Sign in manually, including MFA. Press Enter in the terminal once signed in. Run `./amazon-share check` to verify the saved session and that the cart loads. It logs the number of active cart items. This reads Amazon.ca without submitting changes.
2. Run `./amazon-share cart` to review the shared cart in Hexium. Press Enter in the terminal to close Hexium. A profile lock in the browser profile lets only one `amazon-share` process use the profile at a time. Check saved labels and turn off backup payment methods and automatic application of credits. The browser can verify the displayed selection only. It cannot control later payment substitutions, redirects of shipments or manual edits on Amazon.
3. With `live` still false, run `./amazon-share preview 1 "YOUR_SAVED_LABEL" examples/order.json` using the full saved address label in quotes and a real order file. The number is the member's position starting at one. The order file holds `items`, each line with the fields of an order line, as in `examples/order.json`, and optional `delivery` choices. `examples/shirts.json` and `examples/hat.json` show only the `variant` and `customization` item fields for `product`. Preview adds each line with its ordered quantity and checks the review page against every line. It prints the quote as JSON, with the total, the net shipping charge and each shipment's offered options, selected option and extra cost. Run `./amazon-share product YOUR_ASIN [options.json]` to list the variants and customization fields of an item, including required fields and allowed values. It lists customization fields only when the options file sets `accept_customization_terms` to true. Customization supports text fields and selectable options only. A file upload is reported as unsupported. A preview saves active cart lines of each order ASIN for later. It ticks only the order's rows. It then follows the offer page between the cart and checkout and runs the checkout checks. It stops before submitting. It deletes the order's own units and restores the ticks of other cart items before it returns, both on success and on failure. It moves the rows it saved back to the cart. A saved row stays in Save for later and is reported when its ASIN is still in the active cart. A preview may change checkout preferences. Repeat per member. See the [browser setup](internal/amazon/README.md).
4. Run `./amazon-share verify 1 AMAZON_ORDER_ID` with a known order for that member to test tracking. Verification matches the card only. This reads order details without importing them. Test the same order against a different member and check that verification fails.
5. Only after checking the results, set `live` to true and restart `./amazon-share serve`. A confirmed request can now spend real money. Never share the browser profile with another process. The profile lock only stops another `amazon-share` process. If sign-in expires, stop the server and repeat login.

Other activity on the shared account can still interfere with a checkout:

- Someone adds or ticks an item, or changes the order's quantity, during checkout. The review fails and nothing is bought. The order goes to `failed` while quoting and to `review` after confirmation.
- Someone checks out on another device during the same checkout. Their items are unticked, and their purchase can include the order's items.
- A crash or kill leaves other cart items unticked or in Save for later, and the order's own units in the cart. The row ids are not saved.
- A submission attempt or a failed cleanup can leave the order's units in the active cart. A saved line of the same ASIN stays in Save for later, and the error names the ASIN.
- Someone adds the same ASIN during a failing checkout. The cleanup may reduce or delete their units.
- Every order moves the shared cart, also when `live` is false, because quoting builds the cart and checks out up to the review page.
- A customized item whose cart quantity cannot be raised to the ordered quantity fails checkout.
- A delivery label that shows a relative date, such as `Tomorrow`, can change overnight. A confirmed quote then fails closed and the order goes to `review`.
- An order that produces several Amazon order numbers fails confirmation and goes to `review`.
- Mixed active shipment states retain the previous overall status, initially `ordered`.
- Account-wide address or payment changes during checkout fail the review.

## Recovery

The worker serializes browser access. It wakes for new work, the next quote expiry or a scheduled tracking check. A busy browser can delay the recorded expiry, so confirmation and purchase also check the deadline. An order starts at `quoting` and moves to `pending` with a quote, or to `failed` when the quote fails. A quote expires after 15 minutes from the quote time and sets the order to `expired`. An order that is still `quoting` also expires 15 minutes after its last update. A confirmed order progresses through `queued` and `placing`. Tracking states include `ordered`, `arriving`, `shipped`, `out_for_delivery`, `delayed`, `delivered`, `cancelled` and `partially_delivered`. Live tracking checks active orders about every 15 minutes. Treat status as the last verified observation.

When a checkout, quote or preview fails before submission, the adapter deletes the order's own units from the active cart. It restores the ticks of other cart items. It verifies that none of those units remains before it returns the error. After a submission attempt, it does not delete the order's units, but still restores the ticks of other cart items. If a cleanup fails, the adapter reports that the cart still holds the ASIN. If checkout fails or the process dies during submission, the order enters `review`. **Do not create a replacement order yet.** Stop the service. Inspect the shared cart and Amazon order history. Verify the items, recipient, card, amount and time. Clear any leftover item. Use exactly one of these owner commands, then restart.

- If purchased, run `./amazon-share reconcile LOCAL_ID AMAZON_ORDER_ID`. The service checks the card and the address stored on the order on the Amazon order page. The owner must verify the item matches.
- Only after ruling out a purchase, run `./amazon-share reconcile LOCAL_ID none`. This closes the local request. It cannot cancel an Amazon purchase.

Back up the config and database while stopped. Restoring stale state can lose idempotency records. Check for outstanding purchases before restarting with restored state.

## Verification

Run `go vet ./...` and `go test -race -cover ./...`. Install Hexium to include the browser tests. Tests use temporary profiles and local fixtures. They do not validate current Amazon.ca markup or place a real order.
