(step, origin, overrides, pair, asin, maxCents, order, allowCanadianDollarSign, customization) => {
    const selectors = {
        empty: '#sc-active-cart .sc-your-amazon-cart-is-empty, #sc-active-cart .sc-empty-cart-header',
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
    if (step === 'empty') {
        const count = one('count')
        if (!count) return ''
        if (/^[1-9]\d*$/.test(text(count))) return 'occupied'
        check(text(count) === '0')
        return one('empty') ? 'ok' : ''
    }
    if (step === 'remove') {
        const rows = [...document.querySelectorAll('#sc-active-cart .sc-list-item[data-asin]')]
            .filter(el => el.dataset.asin === asin && visible(el))
        if (!rows.length) return 'ok'
        check(rows.length === 1)
        const button = [...rows[0].querySelectorAll('input[type="submit"]')]
            .filter(el => el.name.startsWith('submit.delete') && el.value === 'Delete' && visible(el))
        if (!button.length) return 'ok'
        check(button.length === 1)
        if (sessionStorage.cartRowRemoved) return ''
        sessionStorage.cartRowRemoved = '1'
        click(button[0])
        return ''
    }
    if (step === 'add') {
        check(!document.querySelector('#gestalt-popover-button-announce')?.checkVisibility())
        const button = one('add')
        if (!button) return ''
        check(button.form?.querySelector('input[name="ASIN"]')?.value === asin)
        check(text(one('count')) === '0')
        return click(button)
    }
    if (step === 'checkout') {
        const button = one('checkout')
        if (!button) return ''
        check(text(one('count')) === '1')
        if (customization && Object.keys(customization).length) {
            const rows = document.querySelectorAll('#sc-active-cart .sc-list-item[data-asin]')
            check(rows.length === 1 && rows[0].dataset.asin === asin && rows[0].dataset.quantity === '1')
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
        const parts = /\b(Mastercard|Visa|American Express|Amex)®? (?:••••|ending in) (\d{4})$/i.exec(pair.card)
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
        check(matching.length === 1)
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
            check(text(change) === 'Change')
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
        check(matches.length === 1)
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
            if (one('selectedCard')) {
                if (cardMatches()) return 'ok'
                if (step === cardVerify) {
                    check(!location.pathname.endsWith('/spc'))
                    return ''
                }
                const change = document.querySelector('#checkout-payment-option-panel .expand-panel-button')
                check(text(change) === 'Change')
                click(change)
                return edit
            }
            if (step === cardVerify) return ''
            return document.querySelector(paymentInstrument) ? edit : ''
        }
        if (!location.pathname.endsWith('/pay') || !document.querySelector(paymentInstrument)) return ''
        check(addressMatches())
        const choice = paymentChoice()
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
            check(location.pathname.endsWith('/spc') && addressMatches() && cardMatches())
            check(submit.form?.method === 'post' && new URL(submit.form.action).origin === origin)
            const ids = document.querySelectorAll('[data-testid^="Item_asin_"]')
            if (!ids.length) return ''
            check(ids.length === 1)
            item = one('line')
            if (!item) return ''
            check(item.contains(ids[0]) && ids[0].textContent.trim() === asin)
            qty = one('unitCount',item)
            const rows = all('totalRow',summary)
            check(rows.length > 0 && rows.every(row=>/^(Items|Shipping & Handling|Estimated GST\/HST|Estimated PST\/RST\/QST|Order Total):$/.test(text(row.previousElementSibling))))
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
        check(!/subscri|recurring|auto[- ]?deliver|every \d+ (week|month)/i.test(text(item)))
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
        check(cents > 0 && cents <= maxCents)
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
