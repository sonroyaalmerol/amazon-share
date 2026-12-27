# Private Messenger trial

This experimental Linux client uses [mautrix-meta](https://github.com/mautrix/meta) and whatsmeow directly. It opens outbound connections and registers a Messenger device on first use. You don't need a Page, webhook or Matrix server. Meta may restrict the account or change the protocol. Live compatibility is unverified.

The allowlist controls replies. Signing in gives the client access to the account's inbox, including messages from other people. The client can still acknowledge delivery. Use an account whose inbox you are comfortable exposing to this host. The bot does not log chat text. It keeps a small chat memory for shopping members, described under [shopping chat](#shopping-chat). Protect the private directory and its backups. It contains plaintext session cookies, any configured Amazon tokens and SQLite databases with device keys, protocol state, order subscriptions, event cursors, reply languages and chat memory.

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

Only new encrypted direct messages qualify. Text and shared Amazon link cards work. A shopping member whose text is not understood gets a short hint about the current question. Logs note received and skipped messages without their content. The bot shows a typing indicator while processing longer requests. It skips earlier messages, ignores its own messages and suppresses the last 128 accepted message IDs in memory. Product links a member sends while the bot is busy are answered together. A full queue drops new requests. Use Ctrl+C to stop the native client or run `docker compose stop messenger`. Restart the client after editing the allowlist. Keep the same private directory for the same account. To revoke access, stop the bot and revoke the session and device in Facebook and Messenger settings.

## Shop in a private chat

Run the matching [Amazon Share API](../../README.md#configure-members) on `127.0.0.1:8787`. Replace each approved sender's empty value in `messenger.json` with their own member token and restart Messenger. The client rejects a nonempty token assigned to multiple senders. Each token grants access to that card's order history, previous addresses and checkout. Keep tokens out of messages. The review shows the recipient, saved address and last four digits of the assigned card in chat.

**Review existing mappings before upgrading.** A sender previously enabled for product lookup can now place orders when the API has `live` enabled. Start with `live` false and complete the [owner checks](../../README.md#connect-amazonca) before enabling purchases. Quotes change the real shared Amazon cart even in preview mode. Avoid shopping on the shared account during checkout.

With [shopping chat](#shopping-chat) on, members just talk and the steps below happen in their own words. The rest of this section describes the fixed commands that work without the model.

Share a product from the Amazon app or send its link. The bot asks one question at a time, accepts plain answers and does not ask for the same detail twice. After small talk it repeats an open question at most once. A full cart recap appears for `CART`, after removing items or changing quantities, or when picking up an idle cart. It sends a photo of the selected item, a numbered photo grid for `CHOICES` and the photos again with the order review. Photos come directly from Amazon's image servers. If one cannot be loaded the text still arrives.

1. It shows the product and asks how many. Reply with a number, name a listed choice as in `1 black` or `isa ka black lang`, or send `CHOICES` to see every color, size or style. Details left out stay as selected. If several choices fit, the bot asks which one and keeps the quantity already given. Amazon.ca, Amazon.com, `a.co` and `amzn.to` links use the Canadian offer.
2. It asks where to send it. Reply with the number of an address already used, or type any part of a saved one, such as a name or `123 Main`. Checkout picks the single saved address that fits and the review shows it in full. If several fit, the bot lists up to eight to pick from by number or name. If none fit, it asks again. The cart is kept either way. Once an order through this service has a quote, the bot suggests the address last used with the member's card, preferring completed purchases. Reply `YES` to use it, or `NO` to pick another. The client cannot list the Amazon address book or add an address.
3. Once it has the address it requests the quote right away. Nothing is bought at this point, but the shared Amazon cart changes. To order several products, up to ten, send all the links in one message or one after another. The bot looks them up one by one, about four seconds each, then lists them and asks once how many of each. Reply `1` for one of each, a number per item in the listed order such as `2 1 0`, with 0 to skip one, or `CHOICES 2` to change the color, size or style of item 2. Links it cannot open are named and the rest go ahead. More links can also follow before giving the address. The bot does not check out while a sent product still waits for its quantity. A product added while the total is under review requests a new total. While Amazon is still working on a total, the bot asks to send the product again later. For a cart left for later, it asks before checking the total. If Amazon gives no total, the bot keeps the cart and offers to try again.
4. It sends the items, address, card, delivery and total in CAD. Reply with a number for a different delivery, `EDIT` to change items or `CANCEL` to stop. Each change needs a fresh quote.
5. To buy in live mode, reply `BUY` and the four digits shown. The digits come from that exact quote, so an old message or a plain `YES` cannot buy anything. In preview mode the workflow ends here.
6. Reply `ORDERS` for history and a number to see one. If an order needs to be checked, ask the owner to [check Amazon](../../README.md#recovery) before retrying. Never start a replacement purchase while the result is uncertain.

Personalized items need extra commands. Review the linked terms before replying `ACCEPT TERMS`, then use `OPTIONS 1` and `SET 1 Royal Blue` with the field number and exact value. The direct commands `asin B012345678`, `add 2`, `qty 1 3`, `remove 1`, `delivery 1 2`, `delivery default`, `checkout` and `status` also work.

Local carts and review codes reset when the client restarts or reloads a session. Resume a submitted quote with `ORDERS` and its number. For a lost quote response in the same chat, reply `YES` again without changing the cart to reuse the request key.

`ORDERS`, `STATUS` and automatic updates name every item. If Amazon splits an order, each package is shown with its own status and items. Headings use Messenger's `*bold*` markup.

Messenger checks for updates every ten seconds while connected. The API checks active shipments roughly every 15 minutes. Messenger saves subscriptions and cursors in `tracking.db` for each sender and token. A restart during delivery can repeat a notice. Rotating a token resets automatic subscriptions for that sender. Order history remains available through the replacement token for the same card.

## Languages

The bot introduces itself as Rem and replies in English, Tagalog or Cebuano. It follows the language of each sender's messages, including mixed ones, and keeps the last choice through short commands, order updates and restarts. Detection uses a local word list. A shared link with English text or a single English word does not switch an established Tagalog or Cebuano chat.

Common replies have several wordings in each language and never use the same one twice in a row. Totals, purchase steps and warnings about ordering twice always read the same. Replies use everyday mixed Tagalog-English and Cebuano-English in standard spelling. Short answers can be casual, like `duha lang`, `isa po`, `cge` or `huwag na`. `Dili una` or `huwag muna` leaves an order under review open.

Send `language Tagalog`, `language Cebuano` or `language English` to fix the reply language and `language auto` to follow messages again. Commands, product names, addresses, prices and confirmation codes stay the same in every language.

## Shopping chat

Set `OLLAMA_API_KEY` or `OPENCODE_GO_API_KEY` in the Messenger process environment and members need no commands at all. Every message goes to the model, which works with the shopping tools until it can answer. Members can shop, follow up on anything shown earlier and ask things like "how much was all these?" or "where did the hat go?". Both providers use `deepseek-v4.1-flash`. The bot tries Ollama Cloud first and uses OpenCode Go on provider errors. After an Ollama rate limit it uses OpenCode Go for five minutes before retrying Ollama.

**Chat is on by default when a key is set.** The first reply tells the member that AI reads the messages. Asking to turn the AI off, or `CHAT OFF`, stops this and deletes that member's memory. `CHAT ON` turns it back on. The setting survives restarts. With chat off, `ask what's in my cart?` still sends that one question. The fixed commands and answers [above](#shop-in-a-private-chat) apply only with chat off, without a key, or when no provider answers.

### Buying

**A plain "yes" or "sige, bilhin mo na" can spend money.** No code is needed in chat. The app, not the model, enforces these conditions.

- The review with that exact quote was delivered, and the member's message was received after it.
- A separate model request that sees only Rem's last message and the member's reply reads it as a clear yes. An error counts as no.
- The quote is current and live purchasing is on.

The app writes the review and the purchase result itself. It cuts off reviews the model imitates, and adds a reminder when the model talks as if a waiting order was bought. That word list cannot catch every wrong claim.

### What the providers receive

Requests contain the member's messages, Rem's replies, the cart, product details and, when needed, the member's order history with items, prices, totals, dates and tracking. OpenCode Go also receives a random session ID. Account identifiers, tokens and Amazon order numbers are never attached.

Private details are replaced with placeholders before anything is sent, and swapped back in replies and tool calls. The real values stay in the bot's memory and are lost on a restart, along with the conversation.

| Placeholder | Hides |
| --- | --- |
| `[address 1]` | Saved addresses used in earlier orders |
| `[private 1]` | Parts of those addresses such as a first name or street, email addresses, handles, birth dates, phone and card numbers, typed street addresses and postal codes, names after words such as `send it to` or `kay`, whole answers to the address question, and text for personalized items |
| `[link 1]` | Every link except full Amazon product links, which become the product code |
| `[card]` | Last four digits of the assigned card |

If the saved addresses cannot be read, nothing is sent and the fixed commands apply. The model learns which placeholder belongs to which saved address, but not what either says.

Hidden values are forgotten when the conversation clears. After 300 of them the conversation starts over.

**Masking cannot recognize everything.** A name that is in no saved address and appears in an ordinary sentence, such as "Benny would love this", is sent as written, and so are private words that are misspelled or run together. So are products, prices, dates and everything else a member says about themselves.

The model can use only the tools in [tools.go](tools.go), up to ten rounds per message. It can open only products whose link or code came from the member, an order, a note or another tool. It cannot search Amazon by keyword, run shell commands, browse arbitrary URLs or switch members.

### Context and memory

The conversation includes tool results and automatic order updates. It clears after 12 hours without a message or a restart, and drops its oldest part at about 96 KB. Requests only grow at the end, so providers can reuse their prompt cache. Logs show prompt and cached token counts without message content. A count of zero can mean that the provider does not report caching.

The bot saves short notes in `tracking.db` about messages, products viewed, items put in the cart, and quotes and purchases requested. It skips messages that set an address or personalization text. Each member keeps the latest 200 notes for up to 90 days, and the model can search them, for example for "the shirt last week". Rotating a member's token starts a new memory. Notes under the old token stay in the database.

## Verification

This directory is a separate Go module to isolate the unofficial client's dependencies. Run `go test -race -cover ./...` and `go vet ./...` here separately from the root checks. The HTTP dependency replacement follows mautrix-meta's go.mod.
