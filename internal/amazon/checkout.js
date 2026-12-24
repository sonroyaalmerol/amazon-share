(step, origin, overrides, pair, asin, order, allowCanadianDollarSign, customization, cartArg) => {
    const cartRoot = '#sc-active-cart'
    const selectors = {
        empty: cartRoot + ' .sc-your-amazon-cart-is-empty, ' + cartRoot + ' .sc-empty-cart-header',
        count: '#nav-cart-count',
        add: '#add-to-cart-button',
        checkout: 'input[name="proceedToRetailCheckout"], #sw-ptc-form input[name="proceedToCheckout"]',

        address: '#shipaddress .displayAddressUL',
        addressEdit: '#addressChangeLinkId',
        addressOption: '.address-book-entry',
        addressLabel: '.displayAddressUL',
        addressChoose: 'input[type="radio"]',
        addressApply: 'input[name="shipToThisAddress"]',
        card: '#payment-information .payment-method',
        payment: '#payment-information',
        cardEdit: '#paymentChangeLinkId',
        cardOption: '.pmts-payment-instrument',
        cardLabel: '.pmts-instrument-display-name',
        cardChoose: 'input[type="radio"]',
        cardApply: 'input[name="ppw-widgetEvent:SetPaymentPlanSelectContinueEvent"]',

        items: '#spc-orders [data-asin]',
        quantity: '.quantity',
        total: '#subtotals-marketplace-table tr.grand-total-price td:last-child',
        summary: '#subtotals-marketplace-table',
        currency: '.payment-currency',
        submit: '#submitOrderButtonId input[name="placeYourOrder1"]',
        confirmation: '#order-number, [data-testid="order-number"]',
        orderID: '[data-component="orderId"]',
        orderAddress: '[data-component="shippingAddress"] ul.a-unordered-list',
        orderCard: '[data-component="viewPaymentPlanSummaryWidget"] .a-section',
        status: '[data-component="shipmentStatus"] h4.od-status-message',
        recipient: '#checkout-delivery-address-panel h2.a-color-base',
        destination: '#deliver-to-address-text',
        selectedPayment: '#selected-payment-methods-list-container',
        selectedCard: '#payment-option-text-default',
        line: '.checkout-experience-item-block',
        unitCount: '[id^="lineItemQuantity_"] [data-a-selector="inner-value"]',
        totalRow: '.order-summary-line-definition',
    }
    const check = ok => { if (!ok) throw Error("unverified checkout") }
    check(location.origin === origin)
    for (const [key, value] of Object.entries(overrides ?? {})) {
        check(Object.hasOwn(selectors, key) && value.trim())
        check(!/^(add|checkout|submit)$|Edit$|Choose$|Apply$/.test(key))
        selectors[key] = value
    }
    if (document.readyState !== 'complete') return ''

    const addressStep = 'address'
    const cardStep = 'card'
    const cardVerify = 'cardVerify'
    const addressVerify = 'addressVerify'
    const edit = 'edit'
    const changeLabel = 'Change'
    const cardChangeInterval = 2000
    const paymentInstrument = 'input[name="ppw-instrumentRowSelection"]'
    const visible = el => el.checkVisibility({opacityProperty: true, visibilityProperty: true}) && el.getClientRects().length
    const all = (key, root = document) => [...root.querySelectorAll(selectors[key])].filter(visible)
    const one = (key, root) => {
        const matches = all(key, root)
        check(matches.length <= 1)
        return matches[0]
    }
    const text = el => el.innerText.trim().replace(/\s+/g, ' ')
    const click = el => {
        check(el && !el.matches(':disabled, [aria-disabled="true"]'))
        el.click()
        return 'ok'
    }
    const orderNumber = el => text(el).replace(/^Order (?:#|number:?)\s*/i, '')

    if (step === 'session') {
        if (location.pathname.startsWith('/ap/') || document.querySelector('#ap_email, #ap_password')) return 'login'
        if (document.querySelector('#nav-item-signout, a[href*="/gp/flex/sign-out"]') &&
            /order-history|your-orders/.test(location.pathname)) return 'signed_in'
        return ''
    }
    const cartActiveRows = () => [...document.querySelectorAll(cartRoot + ' .sc-list-item[data-asin]')]
        .filter(el => visible(el) && el.dataset.removed !== 'true' && el.dataset.itemid)
    const cartRowID = id => {
        check(typeof id === 'string' && id.length > 0)
        return id
    }
    const cartCheckbox = row => {
        const boxes = [...row.querySelectorAll('.sc-item-check-checkbox-selector input[type="checkbox"]')]
            .filter(box => visible(box.closest('label, .sc-item-check-checkbox-selector') ?? box))
        check(boxes.length === 1)
        return boxes[0]
    }
    const cartSubtotalCount = () => {
        const label = document.querySelector('#sc-subtotal-label-buybox')
        if (!label) return null
        const value = text(label)
        if (value === 'No items selected') return 0
        const match = /^Subtotal \((\d+) items?\):$/.exec(value)
        return match ? Number(match[1]) : null
    }
    const cartEmpty = () => [...document.querySelectorAll(overrides?.empty ? selectors.empty : selectors.empty + ', #sc-empty-cart')].some(visible)
    const cartLoaded = () => Boolean(document.querySelector(cartRoot)) &&
        (cartActiveRows().length > 0 || cartEmpty())
    const cartCounters = () => {
        const active = document.querySelector(cartRoot)?.dataset.cartTotalItemCount
        const nav = document.querySelector(selectors.count)
        return [active, nav ? text(nav) : null]
            .map(value => /^\d+$/.test(value ?? '') ? Number(value) : null)
    }
    const cartCountSettled = expected => cartCounters()
        .some((value, index) => value !== null && expected[index] !== null && value === expected[index])
    const cartCountAfterDrop = row => {
        const baseline = cartCounters()
        const quantity = Number(row.dataset.quantity)
        check(baseline.some(value => value !== null && value >= quantity))
        return JSON.stringify(baseline.map(value => value === null ? null : value - quantity))
    }
    const tickExpectedKey = 'cartTickExpected'
    const tickRowKey = 'cartRowTick'
    const afterKey = 'After'
    const cartTickSettled = () => {
        const expected = sessionStorage.getItem(tickExpectedKey)
        if (expected === null) return true
        if (cartSubtotalCount() !== Number(expected)) return false
        sessionStorage.removeItem(tickExpectedKey)
        return true
    }
    const cartTick = (row, want) => {
        const box = cartCheckbox(row)
        const key = tickRowKey + (want ? 'on' : 'off') + row.dataset.itemid
        if (box.checked === want) {
            delete sessionStorage[key]
            return true
        }
        if (sessionStorage[key]) return false
        sessionStorage[key] = '1'
        const units = cartActiveRows().reduce((sum, item) =>
            sum + (cartCheckbox(item).checked ? Number(item.dataset.quantity) : 0), 0)
        sessionStorage.setItem(tickExpectedKey, String(units + (want ? 1 : -1) * Number(row.dataset.quantity)))
        click(box)
        return false
    }
    if (step === 'cartReset') {
        for (let index = sessionStorage.length - 1; index >= 0; index--) {
            const key = sessionStorage.key(index)
            if (key === tickExpectedKey || key.startsWith(tickRowKey)) sessionStorage.removeItem(key)
        }
        return 'ok'
    }
    if (step === 'cartSnapshot') {
        if (!cartLoaded()) return ''
        const rows = cartActiveRows()
        const total = document.querySelector(cartRoot).dataset.cartTotalItemCount
        check(/^\d+$/.test(total ?? ''))
        const quantities = rows.map(row => Number(row.dataset.quantity))
        check(rows.every((row, index) => Number.isInteger(quantities[index]) && quantities[index] > 0 &&
            (row.dataset.isselected === '1' || row.dataset.isselected === '0')))
        check(quantities.reduce((sum, value) => sum + value, 0) === Number(total))
        return JSON.stringify(rows.map((row, index) => ({
            id: row.dataset.itemid,
            asin: row.dataset.asin,
            quantity: quantities[index],
            ticked: row.dataset.isselected === '1',
        })))
    }
    if (step === 'cartSave') {
        cartRowID(cartArg)
        const key = 'cartRowSave' + cartArg
        if (!sessionStorage[key]) {
            const matches = cartActiveRows().filter(row => row.dataset.itemid === cartArg)
            check(matches.length <= 1)
            if (!matches.length) return 'ok'
            const row = matches[0]
            check(row.dataset.asin === asin)
            const buttons = [...row.querySelectorAll('input[type="submit"]')]
                .filter(el => el.name.startsWith('submit.save-for-later.') && visible(el))
            if (!buttons.length) return ''
            check(buttons.length === 1)
            sessionStorage[key] = '1'
            sessionStorage[key + afterKey] = cartCountAfterDrop(row)
            click(buttons[0])
            return ''
        }
        return cartCountSettled(JSON.parse(sessionStorage[key + afterKey])) ? 'ok' : ''
    }
    if (step === 'cartSelect') {
        cartRowID(cartArg)
        if (!cartLoaded()) return ''
        if (!cartTickSettled()) return ''
        const rows = cartActiveRows()
        const ours = rows.find(row => row.dataset.itemid === cartArg)
        check(ours && ours.dataset.asin === asin)
        for (const row of rows) {
            if (!cartTick(row, row === ours)) return ''
        }
        if (cartSubtotalCount() !== Number(ours.dataset.quantity)) return ''
        return 'ok'
    }
    if (step === 'cartSelected') {
        cartRowID(cartArg)
        if (!cartLoaded()) return ''
        const ticked = cartActiveRows().filter(row => row.dataset.isselected === '1')
        check(ticked.length === 1 && ticked[0].dataset.itemid === cartArg)
        check(ticked[0].dataset.quantity === '1' && cartCheckbox(ticked[0]).checked)
        check(cartSubtotalCount() === 1)
        return 'ok'
    }
    if (step === 'cartRestore') {
        const ids = JSON.parse(cartArg)
        check(Array.isArray(ids))
        ids.map(cartRowID)
        if (!cartLoaded()) return ''
        if (!cartTickSettled()) return ''
        const wanted = new Set(ids)
        const rows = cartActiveRows()
        if (!rows.length) return 'ok'
        for (const row of rows) {
            if (!wanted.has(row.dataset.itemid)) continue
            if (!cartTick(row, true)) return ''
        }
        const expected = rows.reduce((sum, row) =>
            sum + (cartCheckbox(row).checked ? Number(row.dataset.quantity) : 0), 0)
        if (cartSubtotalCount() !== expected) return ''
        return 'ok'
    }
    if (step === 'remove') {
        const removedKey = 'cartRowRemoved'
        if (sessionStorage[removedKey]) {
            return cartCountSettled(JSON.parse(sessionStorage[removedKey + afterKey])) ? 'ok' : ''
        }
        if (!cartLoaded()) return ''
        const rows = cartActiveRows().filter(row => row.dataset.asin === asin)
        if (!rows.length) return 'ok'
        check(rows.length === 1)
        const button = [...rows[0].querySelectorAll('input[type="submit"]')]
            .filter(el => el.name.startsWith('submit.delete') && el.value === 'Delete' && visible(el))
        if (!button.length) return ''
        check(button.length === 1)
        sessionStorage[removedKey] = rows[0].dataset.itemid
        sessionStorage[removedKey + afterKey] = cartCountAfterDrop(rows[0])
        click(button[0])
        return ''
    }
    if (step === 'add') {
        check(!document.querySelector('#gestalt-popover-button-announce')?.checkVisibility())
        const count = one('count')
        check(count && /^\d+$/.test(text(count)))
        if (sessionStorage.cartAddCount === undefined) {
            const button = one('add')
            if (!button) return ''
            check(button.form?.querySelector('input[name="ASIN"]')?.value === asin)
            sessionStorage.cartAddCount = text(count)
            click(button)
            return ''
        }
        return Number(text(count)) > Number(sessionStorage.cartAddCount) ? 'ok' : ''
    }
    if (step === 'checkout') {
        const button = one('checkout')
        if (!button) return ''
        if (customization && Object.keys(customization).length) {
            const rows = cartActiveRows().filter(row => row.dataset.asin === asin)
            check(rows.length === 1 && rows[0].dataset.quantity === '1')
            const actual = [...rows[0].querySelectorAll('.sc-customizations-value')].map(x=>x.textContent.trim())
            check(actual.length === Object.keys(customization).length)
            for (const [label,value] of Object.entries(customization)) {
                check(actual.filter(line=>line===label+' : '+value || line===label+': : '+value).length===1)
            }
        }
        return click(button)
    }

    if (step === addressStep && location.pathname.startsWith('/checkout/byg/')) {
        const skip = document.querySelector('a[name="checkout-byg-ptc-button"]')
        if (!skip || window.offersSkipped) return ''
        check(new URL(skip.href).origin === origin)
        window.offersSkipped = true
        click(skip)
        return ''
    }

    const canadianCheckout = /^\/checkout\/p\/[^/]+\/(address|pay|spc)$/.test(location.pathname)
    const normalizeAddress = label => label.replace(/, /g,' ').replace(/\s+/g,' ').trim()
    const addressMatches = () => {
        const name = text(one('recipient'))
        check(/^Delivering to /.test(name))
        return normalizeAddress(name.slice('Delivering to '.length)+' '+text(one('destination'))) === normalizeAddress(pair.address)
    }
    const network = () => {
        const parts = /^.*\b(Mastercard|Visa|American Express|Amex)®?(?: \D*)? (?:••••|ending in) (\d{4})$/i.exec(pair.card)
        check(parts)
        return {brand:parts[1].toLowerCase(), digits:parts[2]}
    }
    const cardMatches = () => {
        const {brand, digits} = network()
        const label = text(one('selectedCard'))
        return label.toLowerCase() === 'paying with '+brand+' '+digits &&
            text(one('selectedPayment')) === label
    }
    const paymentChoice = () => {
        const {brand,digits} = network()
        const choices = [...document.querySelectorAll(paymentInstrument)]
        const matching = choices.filter(c => text(c.closest('label')).endsWith(digits))
        check(matching.length <= 1)
        if (!matching.length) return ''
        const choice = matching[0]
        check(choice.checkVisibility() && text(choice.closest('label')).toLowerCase() === brand+' ending in '+digits)
        return choice
    }
    if (canadianCheckout && step.startsWith(addressStep)) {
        if (step === addressStep || step === addressVerify) {
            if (!one('destination')) {
                return step === addressStep && location.pathname.endsWith('/address') ? edit : ''
            }
            if (addressMatches()) return 'ok'
            if (step === addressVerify) return ''
            const change = document.querySelector('#checkout-delivery-address-panel a.expand-panel-button')
            check(text(change) === changeLabel)
            click(change)
            return edit
        }
        if (!location.pathname.endsWith('/address')) return ''
        const expand = document.querySelector('#sasp-tango-non-mobile-address-book-expander a.a-expander-header[aria-expanded=false]')
        if (expand) {
            click(expand)
            return ''
        }
        const choices = [...document.querySelectorAll('#shipping-address-selection-panel input[name=destinationSubmissionUrl]')]
        const matches = choices.filter(r => {
            const fields = r.closest('label').querySelector('.destination-data-alignment')?.children
            if (!fields || fields.length < 2) return false
            const address = normalizeAddress(fields[0].textContent.trim()+' '+fields[1].textContent.trim())
            return address.toUpperCase() === normalizeAddress(pair.address).toUpperCase()
        })
        check(matches.length <= 1)
        if (!matches.length) return ''
        const choice = matches[0]
        if (!choice.checkVisibility()) return ''
        if (step === 'addressChoose') return choice.checked ? 'ok' : click(choice)
        if (step === 'addressApply') {
            const button = document.querySelector('#checkout-primary-continue-button-id')
            check(choice.checked && text(button)==='Deliver to this address')
            return click(button.querySelector('input[type=submit]'))
        }
    }
    if (canadianCheckout && step.startsWith(cardStep)) {
        if (step === cardVerify || step === cardStep) {
            if (!one('selectedCard')) return document.querySelector(paymentInstrument) ? edit : ''
            if (cardMatches()) return 'ok'
            if (step === cardVerify) {
                check(!location.pathname.endsWith('/spc'))
                return ''
            }
            if (document.querySelector(paymentInstrument)) return edit
            const change = document.querySelector('#checkout-payment-option-panel .expand-panel-button')
            if (window.cardChangeAt === undefined) {
                check(text(change) === changeLabel)
                window.cardChangeAt = Date.now()
                click(change)
                return ''
            }
            if (!change || change.matches(':disabled, [aria-disabled="true"]') || text(change) !== changeLabel) return ''
            if (Date.now() - window.cardChangeAt < cardChangeInterval) return ''
            window.cardChangeAt = Date.now()
            click(change)
            return ''
        }
        if (!location.pathname.endsWith('/pay') || !document.querySelector(paymentInstrument)) return ''
        check(addressMatches())
        const choice = paymentChoice()
        if (!choice) return ''
        if (step === 'cardChoose') return choice.checked ? 'ok' : click(choice)
        if (step === 'cardApply') {
            const button = document.querySelector('#checkout-primary-continue-button-id')
            check(choice.checked && !document.querySelector('input[type=checkbox]:checked'))
            check(text(button) === 'Use this payment method')
            return click(button.querySelector('input[type=submit]'))
        }
    }
    for (const field of [addressStep, cardStep]) {
        if (step === field || step === field + 'Verify') {
            const current = one(field)
            if (!current) return ''
            if (text(current) === pair[field]) return 'ok'
            if (step !== field) return ''
            click(one(field+'Edit'))
            return edit
        }
        if (step === field+'Choose') {
            const options = all(field+'Option')
            if (!options.length) return ''
            const matches = options.filter(el => text(one(field+'Label', el)) === pair[field])
            check(matches.length === 1)
            return click(one(field+'Choose', matches[0]))
        }
        if (step === field+'Apply') {
            const apply = one(field+'Apply')
            return apply ? click(apply) : ''
        }
    }

    if (step === 'submit' || step === 'preview') {
        const submit = one('submit')
        if (!submit) return ''
        let item,qty,total
        const summary = one('summary')
        let extra = ''
        if (canadianCheckout) {
            check(location.pathname.endsWith('/spc'))
            item = one('line')
            if (!summary || !item || !one('unitCount', item) ||
                ![selectors.recipient, selectors.destination, selectors.selectedCard, selectors.selectedPayment]
                    .every(selector => [...document.querySelectorAll(selector)].some(visible))) return ''
            check(addressMatches() && cardMatches())
            check(submit.form?.method === 'post' && new URL(submit.form.action).origin === origin)
            const ids = document.querySelectorAll('[data-testid^="Item_asin_"]')
            if (!ids.length) return ''
            check(ids.length === 1)
            check(item.contains(ids[0]) && ids[0].textContent.trim() === asin)
            qty = one('unitCount',item)
            const rows = all('totalRow',summary)
            check(rows.length > 0 && rows.every(row=>/^(Items|Shipping & Handling|Estimated Regulatory Fees|Estimated GST\/HST|Estimated PST\/RST\/QST|Order Total):$/.test(text(row.previousElementSibling))))
            const totals = rows.filter(row=>text(row.previousElementSibling)==='Order Total:')
            check(totals.length === 1 && totals[0] === rows.at(-1))
            total = totals[0]
            check(!document.querySelector('input[type=checkbox]:checked'))
        } else {
            const payment = one('payment')
            const card = one(cardStep)
            check(payment.contains(card) && text(one(addressStep)) === pair.address && text(card) === pair.card)
            extra = text(payment).replace(pair.card, '')
            check(!/visa|master\s*card|amex|american express|ending|debit|\d{4}/i.test(extra))
            item = one('items')
            check(item.dataset.asin === asin)
            qty = one('quantity', item)
            total = one('total', summary)
        }
        const recurring = /subscri|recurring|auto[- ]?deliver|every \d+ (week|month)/i
        if (canadianCheckout) {
            const widgets = [...item.querySelectorAll('[id^="sns-item-"]')].filter(el => {
                const parent = el.parentElement?.closest('[id^="sns-item-"]')
                if (parent && item.contains(parent)) return false
                const boxes = [...el.querySelectorAll('input[type="checkbox"]')]
                return boxes.length === 1 && !boxes[0].checked
            })
            const displays = widgets.map(el => el.style.display)
            for (const el of widgets) el.style.display = 'none'
            const remaining = text(item)
            widgets.forEach((el, index) => { el.style.display = displays[index] })
            check(!recurring.test(remaining))
        } else {
            check(!recurring.test(text(item)))
        }
        check(/^(?:(?:Quantity|Qty):?\s*)?1$/.test(qty.value ?? text(qty)))
        check(!/gift[\s-]*(card|certificate)|reward|points|balance|credit|instal+ment|split|financing|affirm|pay later|subscri|recurring|USD|US\$|-\s*\$/i.test(extra+' '+text(summary)))
        const amount = text(total)
        const currency = one('currency')
        if (currency) check(text(currency) === 'CAD')
        if (amount.startsWith('$') && !currency) {
            check(allowCanadianDollarSign && canadianCheckout && document.documentElement.lang.toLowerCase() === 'en-ca')
            check(!/\b(?:USD|EUR|GBP|AUD|NZD|CNY|JPY|INR|MXN|CHF|US dollars?|exchange rate|currency conversion|currency converter)\b|US\$|[€£¥₹]/i.test(document.body.innerText))
            check([...document.querySelectorAll('[id^=checkout-currency-converter]')].every(el=>!text(el)))
        }
        const price = /^(?:CAD\s*\$?|CDN\$|\$)\s*(\d{1,7})\.(\d{2})$/.exec(amount)
        check(price)
        const cents = Number(price[1]) * 100 + Number(price[2])
        check(cents > 0)
        check(!one('confirmation'))
        return step === 'preview' ? 'ok' : click(submit)
    }
    if (step === 'confirmation') {
        const id = one(step)
        return id ? orderNumber(id) : ''
    }
    const shipmentState = status => {
        const label = text(status)
        if (/^Arriving\b/i.test(label)) return 'arriving'
        if (/^Out for delivery\b/i.test(label)) return 'out_for_delivery'
        if (/^Delivered\b/i.test(label)) return 'delivered'
        if (/^Cancel(l)?ed\b/i.test(label)) return 'cancelled'
        if (/^Delayed\b/i.test(label)) return 'delayed'
        if (/^Shipped\b/i.test(label)) return 'shipped'
        if (/^(Ordered|Order placed|Not yet shipped)\b/i.test(label)) return 'ordered'
        throw Error("unknown shipment status")
    }
    if (step === 'status') {
        const shipments = all('status')
        const card = one('orderCard')
        if (!shipments.length || !card || !text(card)) return ''
        check(orderNumber(one('orderID')) === order)
        check(text(card) === pair.card)
        if (pair.address) check(normalizeAddress(text(one('orderAddress'))) === normalizeAddress(pair.address))
        const states = shipments.map(shipmentState)
        check(states.every(value => value === states[0]))
        return states[0]
    }
    throw Error("unknown step")
}
