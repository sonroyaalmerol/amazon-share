# Private Messenger trial

This experimental Linux client uses [mautrix-meta](https://github.com/mautrix/meta) and whatsmeow directly. It opens outbound connections and registers a Messenger device on first use. You don't need a Page, webhook or Matrix server. Meta may restrict the account or change the protocol. Live compatibility is unverified.

The allowlist controls replies. Signing in gives the client access to the account's inbox, including messages from other people. The client can still acknowledge delivery. Use an account whose inbox you are comfortable exposing to this host. The bot does not log chat text or maintain a transcript. Protect the private directory and its backups. It contains plaintext session cookies, any configured Amazon tokens and a SQLite database with device keys and protocol state.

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

Only new encrypted direct messages qualify. The bot skips earlier messages, ignores its own messages and suppresses the last 128 accepted message IDs in memory. A full queue drops new requests. Use Ctrl+C to stop the native client or run `docker compose stop messenger`. Restart the client after editing the allowlist. Keep the same private directory for the same account. To revoke access, stop the bot and revoke the session and device in Facebook and Messenger settings.

## Optional product lookup

Start [Amazon Share](../../README.md#configure-members) at `127.0.0.1:8787`. Replace a member's empty value with their Amazon Share token locally and restart. **The token grants spending access to the API.** Leave it empty for a connectivity test. The bot only calls the product options endpoint and has no order commands.

Send `asin B012345678` or a full link such as `https://www.amazon.ca/dp/B012345678`. The bot extracts the ASIN and returns the title and displayed price. It ignores shortened links. Send `help` for available commands.

## Verification

This directory is a separate Go module to isolate the unofficial client's dependencies. Run `go test -race -cover ./...` and `go vet ./...` here separately from the root checks. The HTTP dependency replacement follows mautrix-meta's go.mod.
