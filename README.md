# Amazon Share

Amazon Share lets a household use one Amazon.ca account through a private HTTP API. A bot can look up products, request quotes for up to ten items, select delivery, confirm purchases and track shipments. The owner signs in through Hexium. The API keeps the browser session, payment credentials and Amazon order numbers private. It never lists the whole address book. A quote shows the full saved address that matches a member's request, and if several fit, the member sees up to eight of them to choose from.

**Live purchasing is off by default. Quotes and previews still change the real cart.** The browser adapter uses the retail website. Its selectors are provisional and tested with local pages. Amazon may change checkout, require interaction or reject automation. Check the terms for your account before enabling it. Use a dedicated operating system account on a trusted host. Anyone able to control the browser profile can access the shared account directly.

Start with [Docker Compose](#run-with-docker-compose) or [build from source](#start-locally). Then [configure members](#configure-members) and [check the account](#connect-amazonca). See the [bot API](#bot-contract) for integration or [recovery](#recovery) for uncertain purchases.

The optional [Messenger client](cmd/messenger/README.md#shop-in-a-private-chat) supports product selection, carts, quotes, delivery, purchase confirmation and tracking in encrypted direct messages. **When live purchasing is on, each sender with a configured token can spend on the assigned card.** Review the allowlist before upgrading. [Shopping chat](cmd/messenger/README.md#shopping-chat) lets members do everything in their own words, including confirming a purchase, through Ollama Cloud or OpenCode Go.

## Run with Docker Compose

Use Docker Engine with Compose on x86-64 Linux. The image builds both Go commands and bundles SQLite support, certificates, fonts and the checksum-verified Hexium browser. Compose uses host networking so the API stays on `127.0.0.1:8787`. Run on a trusted host with unprivileged user namespaces enabled. The API runs as a non-root user with only SYS_CHROOT in its capability bounding set and uses a [modified Moby seccomp profile](https://github.com/moby/profiles/blob/8c7b0d245fcc96dcb12ded02e1c2a976933cda90/seccomp/default.json) to allow user, PID and network namespaces for Hexium's sandbox.

Clone the repository and prepare the local files as a non-root user.

```sh
git clone https://github.com/sonroyaalmerol/amazon-share.git
cd amazon-share
export APP_UID="$(id -u)" APP_GID="$(id -g)"
install -d -m 700 state
test -e config.json || install -m 600 config.example.json config.json
```

Build both images locally with `docker compose build api login`. To use prebuilt images instead, sign in with `docker login ghcr.io` if the packages require access. Then run

```sh
export IMAGE_PREFIX=ghcr.io/sonroyaalmerol/ IMAGE_TAG="$(git rev-parse HEAD)"
docker compose pull api login
```

[CI](https://github.com/sonroyaalmerol/amazon-share/actions/workflows/ci.yml) checks both Go modules and builds both Linux amd64 images on pull requests and pushes to `main`. Successful pushes publish `amazon-share` (API and Messenger) and `amazon-share-login` (remote sign-in) to GHCR with the full commit SHA and `latest`. Choose a published commit to keep both images in sync with the checkout. Repeat the image exports in each shell when using GHCR.

Repeat the UID and GID export in new shells if your UID or GID differs from 1000. Compose mounts `config.json` read-only and persists the database and browser profile in `./state`. Keep `browser.profile` at `state/hexium` and omit `browser.binary` to use the bundled engine. Stop any native instance before sharing its state.

For a new config, run `docker compose run --rm api token` privately for each member. Follow the [member setup](#configure-members). Keep `live` false during setup.

```sh
docker compose up -d api
docker compose logs api
```

After config edits, run `docker compose up -d --force-recreate api`. Use `docker compose down` to stop. For owner commands, replace `./amazon-share` below with `docker compose run --rm api`. For [remote sign-in](#remote-sign-in), skip the desktop commands below. For desktop cart inspection or local login, use X11 or XWayland with an Xauthority file. Replace `login` with `cart` to inspect the cart.

```sh
docker compose stop api
docker compose run --rm -e DISPLAY -e XAUTHLOCALHOSTNAME="$(hostname)" -e XAUTHORITY=/tmp/xauth \
  -v /tmp/.X11-unix:/tmp/.X11-unix:ro \
  -v "${XAUTHORITY:-$HOME/.Xauthority}:/tmp/xauth:ro" api login
docker compose run --rm api check
docker compose up -d api
```

## Remote sign-in

Run the optional login service on the trusted Docker host. No desktop is required. Complete the Docker setup above first. The login service needs both directories even if you only use Amazon. For the optional [Messenger trial](cmd/messenger/README.md), prepare the sender allowlist in the same private directory. Set `MESSENGER_DIR` to override its location.

From your computer, open an SSH session to the host with local forwarding and keep it open.

```sh
ssh -L 127.0.0.1:8788:127.0.0.1:8788 user@server
```

In that session, run these commands from the project root. Stop the API before Amazon sign-in so the profile is free. Wait for any purchases to finish first. For Facebook alone, skip the stop and leave Messenger running.

```sh
export APP_UID="$(id -u)" APP_GID="$(id -g)"
install -d -m 700 "${MESSENGER_DIR:-$HOME/.local/share/amazon-share-messenger}"
docker compose stop api
docker compose up -d login
docker compose exec login cat /tmp/login-url
```

Open the printed private link on the computer running the tunnel. The link grants full browser control until the login service stops. Keep it out of chat, logs and shared terminals. Use the original link again after a refresh. Never expose this port publicly.

Select **Sign in** for Amazon or Facebook, check the address in the remote browser, sign in and complete verification. Select **Finish sign-in** before closing the tab. On a phone, use **Zoom in** to pan and **Keyboard** after tapping a field. Only one browser runs at a time. Closing the tab or five minutes without input ends the display. Closing does not undo changes to the browser profile or sign you out.

- Amazon uses `state/hexium`. Finish checks order history and cart access. The timestamp records the last successful remote check. It cannot detect subsequent expiry.
- Facebook uses a separate `hexium` profile inside the Messenger directory. Finish saves the required session values privately in `session.json`. The Messenger client reloads them automatically. **Session saved** means the file exists. **Connected** requires a recent Messenger connection report. If login fails, check `docker compose logs messenger` and use the same Facebook account as the registered device.

Stop the login service when done. Restart the API only when you have finished all [owner checks](#connect-amazonca). Start Messenger separately as described in the [Messenger setup](cmd/messenger/README.md).

```sh
docker compose stop login
docker compose up -d api
```

Protect both directories and their backups. The login container has access to both accounts. The display uses a private X11 authorization file and a local socket pair for VNC. Only the owner page listens on `127.0.0.1:8788`.

### Private HTTPS proxy

For a private ingress such as Tailscale, set `LOGIN_HTTPS_HOST` on the login container to its lowercase DNS name, for example `login.example.ts.net`. This switches the login listener from loopback to plain HTTP on all interfaces on port 8788. Restrict access to the proxy with a network policy. Keep the proxy private, terminate HTTPS on port 443, preserve the original Host and Origin headers and allow WebSocket upgrades. Avoid logging authorization headers and query strings.

Open the HTTPS link from `/tmp/login-url` in the login container. The token changes on restart. Leave `LOGIN_HTTPS_HOST` unset for the SSH tunnel setup.

## Start locally

From the project root on Linux with Go 1.27 installed, run

```sh
go build -o amazon-share ./cmd/amazon-share
test -e config.json || install -m 600 config.example.json config.json
./amazon-share token
```

[Configure members](#configure-members), then run `./amazon-share serve`. To use another configuration file, run `./amazon-share -config /private/path/config.json serve`. Install [Hexium](internal/amazon/README.md) for account operations, quotes, tracking and interactive customization. Most standard product lookups work without Hexium, which remains their fallback.

## Configure members

Keep `config.json` private (mode `0600`) and `live` set to `false` during setup. The default listener is `127.0.0.1:8787`. Only numeric loopback addresses are accepted. Keep the bot on the same host or use an authenticated encrypted tunnel. Relative browser profiles and `state/orders.db` resolve beside the config. The database holds plaintext purchase history. Protect that directory and its backups.

For each entry in `members`, set both fields in [the example config](config.example.json) after copying it to `config.json`.

- `token` replaces `CHANGE_ME` with a fresh value from `./amazon-share token` or `docker compose run --rm api token`. Keep tokens out of chat. In live mode, anyone with a token can charge the member's card and ship to any saved address. There is no spending limit.
- `card` is the **complete masked card label** ending in four digits, copied from an existing order's details. Never enter a card number, CVV or Amazon password. Use a different label for each member. Amazon may show only the brand and last four digits, so avoid cards that look identical at checkout.

The normalized card label identifies the member for order history, events and idempotency. Rotating a token preserves history. Changing the label creates a separate history. The service cannot read databases from the earlier address-and-card model.

## Connect Amazon.ca

Wait for active purchases to finish and stop the API before using the profile. For Compose, substitute `docker compose run --rm api` for `./amazon-share`. The profile lock coordinates Amazon Share processes only. Keep other browsers away from the profile.

1. Use [remote sign-in](#remote-sign-in) or run `./amazon-share login` on a desktop as the service user. For desktop login, complete verification and press Enter in the terminal to close Hexium. Run `./amazon-share check` to verify sign-in and read the cart count.
2. Inspect the shared cart with `./amazon-share cart` on a desktop or check it directly on Amazon.ca. Verify the saved labels and disable backup payments and automatic credits. The adapter cannot prevent later payment substitutions or shipment redirects.
3. Keep `live` false. Use `./amazon-share product YOUR_ASIN [options.json]` to check [variants](examples/shirts.json) or [customization](examples/hat.json). For each member, prepare an [order file](examples/order.json) containing `items` and optional `delivery`. Compose includes the examples in the image. Mount a separate file for your own order.
4. Run `./amazon-share preview 1 "YOUR_SAVED_LABEL" examples/order.json`. Replace `1` with the member's position starting at one and supply the full saved address including recipient and unit. Check the total, shipping and delivery choices. Preview stops at review and attempts to restore the cart. It can change checkout preferences. See [browser behavior](internal/amazon/README.md).
5. Run `./amazon-share verify 1 AMAZON_ORDER_ID` with a known order for that member. This checks tracking and the card without importing the order. Verify that a different member fails the same check.
6. Enable `live` only after the checks pass. Restart the API with `./amazon-share serve` or `docker compose up -d --force-recreate api`. **Confirmation can now spend real money.** If sign-in expires, stop the API and sign in again.

### Shared cart risks

Avoid shopping on the account during a quote or purchase. Amazon Share saves matching rows for later and selects only the requested rows. Someone checking out concurrently could buy those items. Concurrent changes can also cause verification to fail or cleanup to remove another person's units of the same ASIN.

A crash can leave unchecked rows, extra units or items in Save for later. Row IDs do not survive a restart. A saved row stays saved if its ASIN remains active. Inspect any ASIN reported during cleanup.

An unexpected quantity, payment or address can fail a quote or send a confirmed order to `review`. A relative delivery label such as `Tomorrow` can change overnight. Multiple Amazon order numbers also require [manual review](#recovery).

## Bot contract

Map an authenticated chat identity to its token on the bot's backend. Choose the token from that mapping for every request. Do not let chat text choose the token or the card. The bot sends the address label chosen for each order. Send updates only to the corresponding private conversation. The API trusts whoever presents the token.

Set `TOKEN` privately in the client environment. Replace the sample ASIN and address before using this example. The first request starts a quote against the real cart.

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
| `GET /v1/capabilities` | Returns the live setting, assigned card’s last four digits, catalog configuration, currency and limits. |
| `POST /v1/orders/{id}/selection` | Replaces items and address on a pending order and requests a fresh quote (202). |
| `POST /v1/products/options` | Reads the product page and returns variants, customization fields and `ready` for an item, without touching the cart. |
| `POST /v1/orders/{id}/delivery` | Sets `delivery` on a pending order, clears its quote and returns the order at `quoting` (202). An empty list clears the stored choices. A non-pending order conflicts (409). Invalid choices return 400. An optional `quote` ID must match the current quote (409). Works while `live` is false. |
| `POST /v1/orders/{id}/cancel` | Send `{"quote":"CURRENT_QUOTE_ID"}` to discard a pending quote (200). A stale quote or other order state conflicts (409). This cannot cancel a submitted purchase. |
| `POST /v1/orders/{id}/confirm` | Sends `{"quote":"<id>"}` with the current quote ID. Moves a pending order to `queued` in live mode (202). A missing or different quote ID conflicts (409). An expired order conflicts (409). Other non-pending orders return the current record (200). Disabled mode returns 403. |
| `GET /v1/orders` | Returns `{"orders":[...]}` for this card, newest first. |
| `GET /v1/orders/{id}` | Returns one order. Unknown ID and other cards' orders both return 404. |
| `GET /v1/events?after=0` | Returns `{"events":[{"cursor":1,"order":{...}}]}` with up to 100 changes after the supplied cursor. |

### Discover and choose a product

Call `GET /v1/capabilities` with the member token before showing checkout controls. The response gives `live`, `card_last_four`, `product_options`, `currency`, `max_lines`, `max_quantity`, `max_address_bytes` and `quote_lifetime_seconds`. A configured catalog can still be busy (503). An unverifiable product or selection returns 422.

1. Send `{"asin":"B012345678"}` to `POST /v1/products/options`. Use the exact ten-character uppercase ASIN. The CLI and API fetch public product HTML with Colly and parse it with goquery. They send no account cookies. If that page is an interstitial, a redirect or cannot be verified, the lookup is repeated in a temporary signed-out Hexium profile and the log says why. Prices, quantities and `ready` reflect the signed-out page and can change at checkout.
2. Choose an entry in `variants`, keyed by ASIN. Send that ASIN and its full map as `variant` to check the selected product, as in [shirts.json](examples/shirts.json). Recheck each variant for availability and price. When present, `quantities` lists enabled numeric choices within the service limit on the product page. Checkout verifies the requested quantity.
3. If `customizable` is true, get consent before sending `accept_customization_terms: true`. That request opens a temporary signed-out Hexium profile for the interactive form. The response then includes `fields` with `label`, `type`, `required` and, where applicable, `values`, `selected` and `max_length`. Send a `customization` map from labels to text or enabled choices, including defaults you intend to keep. See [hat.json](examples/hat.json). Repeat discovery to check dependent fields and `ready`. Check `unsupported` for problems such as file uploads.

Along with `asin` and `title`, the response can include the following fields when the page supplies them.

| Data | Fields |
| --- | --- |
| Product | `byline`, `categories`, `images`, `variant_images` (photo by ASIN), `description`, `features`, `specifications` |
| Reviews | `rating` out of five and `rating_count` |
| Current offer | `price`, `price_cents`, `list_price`, `availability`, `seller`, `ships_from`, `delivery`, `returns` |

Product prices precede customization. Price ranges retain their display text and omit `price_cents`. The signed-in checkout can show different prices and delivery. Seller information is descriptive. The API uses the standard offer and the member's assigned card.

### Create or revise an order

Send `items`, `address` and optionally `delivery` to `POST /v1/orders`. Use a stable `Idempotency-Key` of 1 to 128 ASCII letters, digits or `._:-` per intended purchase. Retry a lost response with the original key, items and address. After an edit, replaying the original request returns the current order.

An order takes 1 to 10 distinct ASINs. Each line combines the product request with `quantity` from 1 to 10. `address` can be the full saved label or any words from it, such as a recipient name or house number and street. The quote selects the one saved address that contains them all and replaces `address` with its full label. When none or several fit, the order becomes `failed` with `problem` set to `address`. If several fit, `address_matches` lists up to eight full labels. Send one of them in a new order. Purchases always require the full label from the quote. The service never adds an address. Orders include `id`, `status`, `created_at`, `updated_at`, the current request and, when available, `quote` and `tracking`.

To replace the items or address while pending, send the entire selection to `POST /v1/orders/{id}/selection` with the current quote ID.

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

Each shipment lists `asins`, `options` and `selected`. Copy the entire shipment's ASIN set and the exact option label and price to `POST /v1/orders/{id}/delivery`. Include the quote ID to guard against stale edits.

```json
{
  "quote": "CURRENT_QUOTE_ID",
  "delivery": [{"asins": ["B012345678"], "label": "Monday", "price_cents": 599}]
}
```

Omit shipments to use Amazon's defaults. Skip shipments with no options and an empty selected label. An empty array resets all choices. Invalid options leave a pending quote intact. If Amazon changes the choices during a requote, the order can still fail.

Show the fresh quote and get explicit confirmation before sending its ID to the confirm endpoint. The bot holds the authority to do both steps. Checkout requires a positive CAD total no higher than the confirmed total and verifies the quoted lines and delivery.

### Follow a purchase

After verification, `tracking` lists each shipment's `status` and any recognized `timing` text, such as `tomorrow`, as seen when the order was updated. `asins` names the ordered products in that shipment and is absent when the page does not show them. It does not say how many units each shipment holds. The list follows the order details page. Its positions do not identify quote shipments. Changes to shipment details generate events even if the overall status stays the same. A mix of delivered and cancelled shipments ends tracking as `partially_delivered`.

Poll the event feed separately per card. Start at zero, deliver changes in order and persist the last processed cursor after delivery. Deduplicate by card and cursor across retries. The server does not contact messaging platforms. It tracks purchases it placed or reconciled, with no general access to the account's order history.

## Recovery

The worker serializes browser access. It wakes for new work, the next quote expiry or a scheduled tracking check. A busy browser can delay the recorded expiry, so confirmation and purchase also check the deadline. An order starts at `quoting` and moves to `pending` with a quote, or to `failed` when the quote fails. A quote expires after 15 minutes from the quote time and sets the order to `expired`. An order that is still `quoting` also expires 15 minutes after its last update. A confirmed order progresses through `queued` and `placing`. Tracking states include `ordered`, `arriving`, `shipped`, `out_for_delivery`, `delayed`, `delivered`, `cancelled` and `partially_delivered`. Live tracking checks active orders about every 15 minutes. Treat status as the last verified observation.

When a checkout, quote or preview fails before submission, the adapter deletes the order's own units from the active cart. It restores the ticks of other cart items. It verifies that none of those units remains before it returns the error. After a submission attempt, it does not delete the order's units, but still restores the ticks of other cart items. If a cleanup fails, the adapter reports that the cart still holds the ASIN. If checkout fails or the process dies during submission, the order enters `review`. **Do not create a replacement order yet.** Stop the service. Inspect the shared cart and Amazon order history. Verify the items, recipient, card, amount and time. Clear any leftover item. Use exactly one of these owner commands, then restart.

- If purchased, run `./amazon-share reconcile LOCAL_ID AMAZON_ORDER_ID`. The service checks the card and the address stored on the order on the Amazon order page. The owner must verify the item matches.
- Only after ruling out a purchase, run `./amazon-share reconcile LOCAL_ID none`. This closes the local request. It cannot cancel an Amazon purchase.

Back up the config and database while stopped. Restoring stale state can lose idempotency records. Check for outstanding purchases before restarting with restored state.

## Verification

Run both modules from the repository root with Go 1.27.5 and a C compiler.

```sh
go vet ./...
go test -race -cover ./...
(cd cmd/messenger && go vet ./... && go test -race -cover ./...)
```

Install [Hexium](internal/amazon/README.md) to include the browser tests. Tests use temporary profiles and local fixtures. They do not validate current Amazon.ca markup or place a real order.
