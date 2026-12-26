# Private Messenger trial

This experimental Linux client uses [mautrix-meta](https://github.com/mautrix/meta) and whatsmeow directly. It opens outbound connections and registers a Messenger device on first use. You don't need a Page, webhook or Matrix server. Meta may restrict the account or change the protocol. Live compatibility is unverified.

The allowlist controls replies. Signing in gives the client access to the account's inbox, including messages from other people. The client can still acknowledge delivery. Use an account whose inbox you are comfortable exposing to this host. The bot does not log chat text or maintain a transcript. Protect the private directory and its backups. It contains plaintext session cookies, any configured Amazon tokens and SQLite databases with device keys, protocol state, order subscriptions, event cursors and reply languages.

## Start with no Amazon credentials

From the repository root, prepare a private directory for the login service and Messenger. Keep it outside the checkout.

```sh
export MESSENGER_DIR="${MESSENGER_DIR:-$HOME/.local/share/amazon-share-messenger}"
install -d -m 700 "$MESSENGER_DIR"
test -e "$MESSENGER_DIR/messenger.json" || install -m 600 \
  cmd/messenger/messenger.example.json "$MESSENGER_DIR/messenger.json"
```

Edit `$MESSENGER_DIR/messenger.json` locally. Replace the sample key with a trusted sender's numeric Facebook account ID, verified outside Messenger. Add one entry per sender. Exclude the account used to sign in. Leave each value empty for the trial. Never send cookies or tokens in chat or put them in shell commands.

### Run with Compose

Follow the [Compose setup](../../README.md#run-with-docker-compose) through creation of `config.json`, `state` and the API image. For a Messenger-only trial you can leave the sample config unchanged and skip starting the API. Messenger uses the API image.

```sh
docker compose up -d messenger
docker compose logs -f messenger
```

### Run the client from source

Use Go 1.27.5 with CGO enabled and a C compiler. Run one client per directory.

```sh
(cd cmd/messenger && go build .)
./cmd/messenger/messenger "$MESSENGER_DIR"
```

### Sign in and test

Follow [remote sign-in](../../README.md#remote-sign-in) for Facebook in another terminal. Use the same `MESSENGER_DIR`. The client waits for a session. Once it reports `Messenger connected`, send `ping` from an approved account in a new encrypted one-to-one message. Expect `pong`. Check that an unlisted account and a group chat get no bot reply.

The login service saves the session to `session.json` with mode 0600. The client checks every two seconds for a replacement. If the connection fails permanently, sign in again. Existing configurations with a `cookies` field still work when no session file exists at startup. Remove that field after migration so a restart cannot restore an old session.

Only new encrypted direct messages qualify. Text and shared Amazon link cards work. A shopping member whose text is not understood gets a short hint. Logs note received and skipped messages without their content. The bot shows a typing indicator while processing longer requests. It skips earlier messages, ignores its own messages and suppresses the last 128 accepted message IDs in memory. A full queue drops new requests. Use Ctrl+C to stop the native client or run `docker compose stop messenger`. Restart the client after editing the allowlist. Keep the same private directory for the same account. To revoke access, stop the bot and revoke the session and device in Facebook and Messenger settings.

## Shop in a private chat

Run the matching [Amazon Share API](../../README.md#configure-members) on `127.0.0.1:8787`. Replace each approved sender's empty value in `messenger.json` with their own member token and restart Messenger. The client rejects a nonempty token assigned to multiple senders. Each token grants access to that card's order history, previous addresses and checkout. Keep tokens out of messages. The review shows the recipient, saved address and last four digits of the assigned card in chat.

**Review existing mappings before upgrading.** A sender previously enabled for product lookup can now place orders when the API has `live` enabled. Start with `live` false and complete the [owner checks](../../README.md#connect-amazonca) before enabling purchases. Quotes change the real shared Amazon cart even in preview mode. Avoid shopping on the shared account during checkout.

Send one command per message. Use `help` for a summary.

1. Send an Amazon.ca product link, an `a.co` or `amzn.to` short link, or `asin B012345678` with a real ten-character ASIN. Short links that point to Amazon.ca or Amazon.com use the Canadian offer for the same ASIN. If a link fails, send the full Amazon.ca link or ASIN. Use `variants` and `variant 2` to select an option. Send `product` to see the current selection. For customization, review the linked terms before sending `accept terms`. Use `options 1` and `set 1 Royal Blue` with the field number and exact value. Complete fields in order. Changing a field clears later answers.
2. Send `add` for one unit or `add 2` for two. Repeat with more links for up to ten distinct products. Use `buy 2` to start a single-product cart when empty. It still requires checkout and confirmation. Send `cart` to see line numbers, `qty 1 3` to set line 1 to three units, or `remove 1` to remove it.
3. Send `address` followed by the complete saved Amazon address label, including recipient and unit. You can also send `addresses` and then `address 1` to reuse a label from your Amazon Share history. Check that the address is still saved. The client cannot browse the Amazon address book or add an address.
4. Send `checkout`. Wait for the quote or send `status`. Check the items, address, assigned card, shipping, total in CAD and expiry. For shipment 1, option 2, send `delivery 1 2`. Use `delivery default` to restore Amazon's defaults. To change items or address send `edit`, make changes and send `checkout` again. Each update requires a fresh review.
5. Send `cancel` to clear a local cart or discard a reviewed pending quote. If the quote is still being prepared, wait for review first. This cannot cancel a submitted purchase. In preview mode the workflow ends at review. In live mode, send the exact `confirm CODE` from the current quote within 15 minutes to authorize the purchase. A queued order still needs Amazon verification.
6. Send `orders` for history or `status ID` to check an order. If submission is uncertain or the status is `review`, ask the owner to [check Amazon](../../README.md#recovery) before retrying. Never start a replacement purchase while the result is uncertain.

Local carts and review codes reset when the client restarts or reloads a session. Resume a submitted quote with `orders` and `status ID`. For a lost quote response in the same chat, repeat `checkout` without changing the cart to reuse the request key.

Messenger checks for updates every ten seconds while connected. The API checks active shipments roughly every 15 minutes. Messenger saves subscriptions and cursors in `tracking.db` for each sender and token. A restart during delivery can repeat a notice. Rotating a token resets automatic subscriptions for that sender. Order history remains available through the replacement token for the same card.

## Languages

The bot introduces itself as Rem and replies in English, Tagalog or Cebuano. It follows the language of each sender's messages, including mixed ones, and keeps the last choice through short commands, order updates and restarts. Detection uses a local word list. A shared link with English text or a single English word does not switch an established Tagalog or Cebuano chat.

Send `language Tagalog`, `language Cebuano` or `language English` to fix the reply language and `language auto` to follow messages again. Commands, product names, addresses, prices and confirmation codes stay the same in every language.

## Optional shopping chat

Set `OLLAMA_API_KEY` or `OPENCODE_GO_API_KEY` in the Messenger process environment. Both providers use `deepseek-v4.1-flash`. The bot tries Ollama Cloud first and uses OpenCode Go on provider errors. After an Ollama rate limit it uses OpenCode Go for five minutes before retrying Ollama. Direct commands work without either key.

Send `ask what's in my cart?` for one question or `chat on` for 15 minutes of free-form shopping requests. For example, send a product link, then "add two of those", then "show me my cart". Send `chat off` to stop. During chat, messages the bot treats as free-form questions go to the configured providers. Keep personal details out of questions. The bot sends the current request, cart line count and whether a product, address or quote is present. It does not attach chat history, cart contents, order records or account identifiers. OpenCode Go also receives a random session ID.

The model may select one validated `amazon_share` action per request. The bot renders responses locally and ignores free-form model output. The model can look up items, select options, adjust the local cart and retrieve shopping information for the sender. It can suggest a delivery command. Address entry, customization consent, checkout, delivery changes, cancellation and purchase confirmation require direct commands. No tool can run shell commands, browse arbitrary URLs or switch members.

## Verification

This directory is a separate Go module to isolate the unofficial client's dependencies. Run `go test -race -cover ./...` and `go vet ./...` here separately from the root checks. The HTTP dependency replacement follows mautrix-meta's go.mod.
