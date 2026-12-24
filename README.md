# Amazon Share

A private Go 1.27 HTTP service for one household's Amazon.ca account. A future bot can create and confirm a single-item order, read its status and poll a durable feed of changes. The account owner signs in through Hexium. The bot never receives a browser session, saved payment credentials, a list of addresses or Amazon order numbers.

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

Set `TOKEN` privately in the client environment. This example creates a draft for one item.

```sh
base=http://127.0.0.1:8787/v1
curl -sS -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: message-517' \
  -d '{"asin":"B012345678","address":"YOUR_SAVED_LABEL"}' "$base/orders"
curl -sS -H "Authorization: Bearer $TOKEN" "$base/events?after=0"
```

| Request | Result |
| --- | --- |
| `POST /v1/orders` | Creates a pending order (201). Repeating the same key and payload returns the existing record (200). A different payload for that key, including a different address, conflicts (409). |
| `POST /v1/products/options` | Reads the product page and returns variants, customization fields and `ready` for an item, without touching the cart. |
| `POST /v1/orders/{id}/confirm` | Empty body. Authorizes a real purchase in live mode (202). Replays return the current record. Disabled mode returns 403. |
| `GET /v1/orders` | Returns `{"orders":[...]}` for this card, newest first. |
| `GET /v1/orders/{id}` | Returns one order. Unknown ID and other cards' orders both return 404. |
| `GET /v1/events?after=0` | Returns `{"events":[{"cursor":1,"order":{...}}]}` with up to 100 changes after the supplied cursor. |

Orders have `id`, `asin`, `variant`, `customization`, `accept_customization_terms`, `address`, `status`, `created_at` and `updated_at`. A request to create an order takes the same item fields plus `address`. `address` is the full saved label including recipient and unit, with whitespace collapsed. An address that is not saved on the Amazon account fails checkout, and the service adds no address. `variant` maps each option name to its value for that ASIN, as in `examples/shirts.json`. `customization` maps each customization label to a value, as in `examples/hat.json`, and needs `accept_customization_terms` set to true. Text fields and selectable options are supported. A file upload field is unsupported, and the options endpoint reports it in `unsupported`. Call `POST /v1/products/options` with the item fields before creating an order for a variant or customizable item. The response lists `asin`, `title`, `variants`, `customizable`, `fields`, `ready` and `unsupported`. It lists `fields` only when the item sets `accept_customization_terms` to true. Each field has `label`, `type`, `required`, `values`, `selected` and `max_length`. Use a stable idempotency key for each intended purchase, with 1 to 128 ASCII letters, digits or `._:-`. Retry a lost response with the same key. Use the ten-character uppercase ASIN of the exact variant. Quantity is one. There is no seller filter or price quote. A confirmed order buys at Amazon's shown price. The checkout total must be a positive CAD amount. Show the item link to the person and get explicit confirmation before calling the confirm endpoint. The bot holds the authority to do both steps.

Poll the event feed separately per card. Start at zero, deliver changes in order and persist the last processed cursor after delivery. Deduplicate by card and cursor across retries. The server does not contact messaging platforms. It tracks purchases it placed or reconciled, with no general access to the account's order history.

## Connect Amazon.ca

1. Install [Hexium](internal/amazon/README.md). Stop the server before using owner commands. Run `./amazon-share login` on a graphical desktop as the same OS user that runs the service. Sign in manually, including MFA. Press Enter in the terminal once signed in. Run `./amazon-share check` to verify the saved session and that the cart loads. It logs the number of active cart items. This reads Amazon.ca without submitting changes.
2. Run `./amazon-share cart` to review the shared cart in Hexium. Press Enter in the terminal to close Hexium. A profile lock in the browser profile lets only one `amazon-share` process use the profile at a time. Check saved labels and turn off backup payment methods and automatic application of credits. The browser can verify the displayed selection only. It cannot control later payment substitutions, redirects of shipments or manual edits on Amazon.
3. With `live` still false, run `./amazon-share preview 1 "YOUR_SAVED_LABEL" YOUR_ASIN` using a real ASIN and the full saved address label in quotes. The number is the member's position starting at one. For a variant or a customizable item, add an options file after the ASIN, for example `./amazon-share preview 1 "YOUR_SAVED_LABEL" B0DMVWX71C examples/shirts.json`. Run `./amazon-share product YOUR_ASIN [options.json]` to list the variants and customization fields of an item, including required fields and allowed values. It lists customization fields only when the options file sets `accept_customization_terms` to true. Customization supports text fields and selectable options only. A file upload is reported as unsupported. A preview saves active cart lines of the same ASIN for later. It adds one unit and ticks only its own line. It then follows the offer page between the cart and checkout and runs the checkout checks. It stops before submitting. It deletes its own line and restores the ticks of other cart items before it returns, both on success and on failure. A same-ASIN line stays in Save for later until its owner moves it back. A preview may change checkout preferences. Repeat per member. See the [browser setup](internal/amazon/README.md).
4. Run `./amazon-share verify 1 AMAZON_ORDER_ID` with a known order for that member to test tracking. Verification matches the card only. This reads order details without importing them. Test the same order against a different member and check that verification fails.
5. Only after checking the results, set `live` to true and restart `./amazon-share serve`. A confirmed request can now spend real money. Never share the browser profile with another process. The profile lock only stops another `amazon-share` process. If sign-in expires, stop the server and repeat login.

Other activity on the shared account can still interfere with a checkout:

- Someone adds or ticks an item, or changes the order's quantity, during checkout. The review fails, nothing is bought, and the order goes to `review`.
- Someone checks out on another device during the same checkout. Their items are unticked, and their purchase can include the order's item.
- A crash or kill leaves other cart items unticked and possibly the order's line in the cart. The row ids are not saved.
- A line of the same ASIN stays in Save for later until its owner moves it back.
- Someone adds the same ASIN during a failing checkout. The cleanup may delete that line.
- Account-wide address or payment changes during checkout fail the review.

## Recovery

The worker serializes browser access. Unsubmitted requests expire after 15 minutes. A confirmed order progresses through `queued` and `placing`. Tracking states include `ordered`, `arriving`, `shipped`, `out_for_delivery`, `delayed`, `delivered` and `cancelled`. Live tracking polls about every 15 minutes. Treat status as the last verified observation.

When a checkout or preview fails before submission, the adapter deletes its own line from the active cart. It restores the ticks of other cart items. It verifies that no active line of the ASIN remains before it returns the error. After a submission attempt, it does not delete its own line, but still restores the ticks of other cart items. If a cleanup fails, the adapter reports that the cart still holds the ASIN. If checkout fails or the process dies during submission, the order enters `review`. **Do not create a replacement order yet.** Stop the service. Inspect the shared cart and Amazon order history. Verify the item, recipient, card, amount and time. Clear any leftover item. Use exactly one of these owner commands, then restart.

- If purchased, run `./amazon-share reconcile LOCAL_ID AMAZON_ORDER_ID`. The service checks the card and the address stored on the order on the Amazon order page. The owner must verify the item matches.
- Only after ruling out a purchase, run `./amazon-share reconcile LOCAL_ID none`. This closes the local request. It cannot cancel an Amazon purchase.

Back up the config and database while stopped. Restoring stale state can lose idempotency records. Check for outstanding purchases before restarting with restored state.

## Verification

Run `go vet ./...` and `go test -race -cover ./...`. Install Hexium to include the browser tests. Tests use temporary profiles and local fixtures. They do not validate current Amazon.ca markup or place a real order.
