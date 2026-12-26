# Amazon.ca browser setup

This adapter targets English desktop checkout at `https://www.amazon.ca`. The tests exercise [checkout selectors](checkout.js) with synthetic pages in local Hexium. Check them against your own account before allowing purchases. Check Amazon's terms before enabling automation.

## Install Hexium

[Docker Compose](../../README.md#run-with-docker-compose) includes Hexium. For native use, install the [Hexium engine for Linux x86_64](https://github.com/HeadlessXLabs/hexium-browser/releases/tag/Hexium-151.0.7922.174.1). Verify the archive against the release checksum and extract it under `~/.hexium`. The adapter checks these paths in order.

1. `browser.binary` in the config
2. `HEXIUM_BINARY_PATH` in the environment
3. `~/.hexium/hexium-v151.0.7922.174.1/chrome`

Overrides must be absolute paths to a trusted Hexium executable. The browser sandbox remains enabled and fingerprint customization is off. Use an empty, private directory for `profile`. Run under a dedicated unprivileged OS user with Chromium sandbox support. The profile stores your signed-in session. Keep other users and untrusted processes off the host, including off the browser's local debugging port.

## Verify the account

Follow the [owner checks](../../README.md#connect-amazonca) for desktop or remote sign-in. Avoid concurrent shopping from other devices during checkout. A lock file in the profile directory lets only one amazon-share process use the profile at a time.

Set `members[].card` to the **complete masked card label** copied from a prior order. An example is `Example MasterCard® •••• 1234`. A quote accepts part of a saved shipping address and resolves it to the full label. A purchase uses that full label including recipient and unit, for example `Alex Example 123 Example Street TORONTO, ON M1M 1M1 Canada`. Order details must match the card and the order's address after whitespace normalization. Checkout selects the saved address and stops when it is not saved on the account, without adding one. The Canadian checkout displays the recipient and address separately. It may insert commas or show only the network and last four digits of the card. The adapter checks those fields at final review. Do not configure indistinguishable payment methods. Never configure card numbers or security codes. Disable backup payment methods, gift balances and reward redemption. Amazon controls the eventual charge and fulfillment.

## Preview and cart cleanup

Review the [selectors](#selector-contract). Run the preview command per member and address, with an order file holding the `items` lines and any `delivery` choices to check. The file holds 1 to 10 lines, each with a quantity from 1 to 10 and a unique ASIN. The `product` command and the options endpoint list customization fields only when the options set `accept_customization_terms` to true.

The adapter reads the product page and selects the requested variant and customization values. It then adds one unit of each line to the real cart and raises the quantity with the cart stepper. A customized item whose cart quantity cannot be raised to the ordered quantity fails. A stepper cap, a missing stepper or a merge into another row fails. Customization supports text fields and selectable options. A file upload field is reported as unsupported and blocks the add. When Amazon offers a protection plan before adding an item, the adapter declines it. The adapter follows the offer page at `/checkout/byg/` that Amazon can show between the cart and checkout. A preview runs the checkout checks, selects each requested delivery option, prints the quote as JSON with `total_cents`, `shipping_cents` and `shipments`, and stops before submitting.

Before it adds the lines, it saves active cart lines of each order ASIN for later. It ticks only the order's rows and restores the ticks of other cart items before it returns. Before submitting a live purchase, the adapter reads the cart ticks again in a second tab. A tick made between that read and the click is not seen. The adapter moves the rows it saved back to the cart with their original ticks and quantities. A saved row stays in Save for later and is reported when its ASIN is still in the active cart. A preview or a failure before a submission attempt deletes the order's own units and verifies that none of them remains. A submission attempt leaves those units in place, and the adapter still restores the ticks of other cart items. A successful preview does not exercise the confirmation or tracking pages.

If a checkout outcome is unclear, follow the [recovery procedure](../../README.md#recovery) before trying again. Stop the server before opening the same profile for manual interaction.

## Browser waits

Checkout observes the document before each read so it can catch changes made by a click in that same read. A page load, navigation, DOM mutation or form event wakes the waiting step. Only the caller can run the next check or click. The observer stops on completion or timeout. The quote stability check and payment panel retry use one-shot timers. A step still times out if the required evidence never appears. Checkout steps get 45 seconds and other steps 15. The log then names the page and what was missing, with digits masked. A quote that hits a stuck page and leaves the cart clean is tried once more. A purchase is never retried. Customization observes the product page and its same-origin form.

## Selector contract

Browser configuration accepts a `selectors` object of trusted CSS overrides, such as `{"currency":"#checkout-currency","address":"#delivery .displayAddressUL"}`. Validate overrides against multiple checkout variants. An overly narrow selector can hide a second product or payment. The click targets for add, checkout, edit, choose, apply and submit are fixed in code.

### Products and cart

- Product variants come from one `twister-js-init-dpx-data` script. The parser reads `dimensions` and `dimensionValuesDisplayData` as JSON fields in the same object, without evaluating the surrounding JavaScript. It accepts either field order and multiline values. Competing scripts, repeated dimension names and duplicate ASIN keys fail verification. A requested variant must match every field for its ASIN.
- `empty` and `count` must identify the empty cart message and numeric count. Add requires the product's ASIN in the button's own form. The adapter reads active cart rows `#sc-active-cart .sc-list-item[data-asin]` with their `data-itemid`, `data-asin`, `data-quantity` and `data-isselected` attributes. It saves each active line of an order ASIN for later with that row's `submit.save-for-later` control and records the new saved row id. It then checks that no active line of those ASINs remains. It raises each line's quantity with `fieldset[name="sc-quantity"][data-steppervalue]` and its `button[data-a-selector="increment"]` control one click at a time. It ticks only the order's rows and restores the ticks of other rows it remembered. Cleanup deletes a row with that row's `submit.delete` input whose value is `Delete` when the row holds no more units than the order added. If the row holds more units than the order added, cleanup clicks `button[data-a-selector="decrement"]` once for each unit the order added. It verifies that none of the order's units remains after cleanup. When an increment click landed before its step failed, cleanup counts that unit as the order's. Saved rows return to the active cart through the row's `submit.move-to-cart.<itemid>` control with `data-action="move-to-cart"` and value `Move to cart`, and get their original tick back.

### Address, payment and items

- `address` and `card` identify the current shipping address and payment method. The surrounding `payment` section must contain the card and all other payment information. Changing either selection requires an edit link, matching radio option and apply control. The `addressOption` and `cardOption` selectors identify all rows, with `addressLabel` and `cardLabel` relative to each row.
- On the Canadian checkout, `line` must identify every product block. Every block pairs one embedded ASIN with one quantity control. The set of ASIN and quantity pairs must equal the order. The adapter also checks the assigned destination, the payment and a single final order total. Other layouts use `items` and `quantity` with the same order match. An extra, missing, duplicate or wrong quantity fails. The summary must include all adjustments and deductions.

### Delivery and costs

- Each visible delivery radio group maps to its enclosing order block, or to every order block under the nearest ancestor that contains any. If the page has any group, every order block must belong to exactly one. When any block of a group contains radios, all of its blocks must. Each offered option must have exactly one visible message and one visible price. Hidden copies do not count. The option label is the text of `.col-delivery-message` with its name and date, such as `Fastest Today 5 p.m. - 10 p.m.`, and any `Order within N hrs N mins` countdown is removed. The price is `FREE` or a CAD amount in `.col-delivery-price`. Duplicate label and price within one block of a group fails. Options across blocks of one group merge when their label and price match. Any visible non-hidden option with an unparsable price fails. A group outside the order's blocks fails. An option that needs a further pick, such as a time slot, day or pickup, is hidden. So is an option that mentions a trial, Prime sign-up or a recurring subscription.
- A `No-Rush Reward:` summary row with a negative CAD amount is accepted only while a No-Rush option is checked. A reward row without a checked No-Rush option makes checkout wait.
- The Canadian checkout summary accepts only `Items:` or `Items (N):`, `Shipping & Handling:`, `No-Rush Reward:`, `Estimated Regulatory Fees:`, `Estimated GST/HST:`, `Estimated PST/RST/QST:`, `Import Fees Deposit` with or without a colon, `Order Total:`, `Promotion applied::` with `--` or a negative CAD amount, and `Free Shipping:` with zero or a negative CAD amount.
- The adapter subtracts a `Free Shipping:` row from `Shipping & Handling:` for net shipping, which is the quoted `shipping_cents`. A net shipping below zero fails. On the Canadian checkout, at least one of the two shipping rows must be present and parsable. The net shipping must equal the sum of the selected delivery prices when every shipment has a selected option. A missing, unparsable or negative shipping row fails closed. On other checkout layouts the adapter reads a `Shipping & Handling:` summary row when one is present and reports zero otherwise. Then it reads the lines, the delivery and the total twice, at least one second apart, and requires equality. A page with no radio group must show each order line in a block without radios.
- A confirmed order applies every shipment's selected option from its quote. It requires the same shipment ASIN sets, the same offered options and a total no higher than the quoted total. A delivery option that is no longer offered fails closed. A shipment that offers no choice has an empty label and a zero price.
- By default a bare dollar sign requires a separate currency element reading `CAD`. With `browser.allow_canadian_dollar_sign` enabled, the adapter also accepts a bare dollar sign on the English Canadian Amazon.ca final review page with recognized summary rows, no detected foreign currency and no active converter. This infers CAD from the page. Turn it off to require explicit currency evidence.

### Confirmation and tracking

`confirmation` must identify a single Amazon order number. On order details pages `orderID`, `orderAddress` and `orderCard` must each be unique and visible. The `status` selector identifies each shipment heading. When all headings agree, the adapter reports their common state. Mixed active shipments retain the previous aggregate state while exposing individual states. Delivered and cancelled shipments together yield `partially_delivered`. Unknown headings leave tracking unchanged. An arriving estimate alone does not establish dispatch.

## Limitations

Orders of up to ten lines each in a quantity from 1 to 10 are supported. Two lines of one ASIN are unsupported. A cart row holds one ASIN, so an order lists each ASIN once. Split payments, subscriptions, digital goods, time slot and pickup delivery, and file upload customization fields are unsupported. So are interstitials other than the `/checkout/byg/` offer page, embedded payment frames, extra authentication and localized flows. The browser cannot independently prove the final charge or detect every unrecognized variation. Stop ordering if the layout changes.
