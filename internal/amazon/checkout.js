(state, wakeAfter, textWithout) => {
    const {step, origin, overrides, pair, order, allowCanadianDollarSign, arg: cartArg} = state
    const lines = state.lines ?? []
    const owned = state.owned ?? []
    const lineASINs = lines.map(line => line.asin)
    const cartRoot = '#sc-active-cart'
    const quantityField = 'fieldset[name="sc-quantity"][data-steppervalue]'
    const disabledControl = ':disabled, [aria-disabled="true"]'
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
        placed: '#widget-purchaseConfirmationStatus .a-alert-inline-success',
        orderEntry: '.order-card',
        orderEntryID: '.yohtmlc-order-id',
        orderID: '[data-component="orderId"]',
        orderAddress: '[data-component="shippingAddress"] ul.a-unordered-list',
        orderCard: '[data-component="viewPaymentPlanSummaryWidget"] .a-section',
        status: '[data-component="shipmentStatus"] h4.od-status-message',
        recipient: '#checkout-delivery-address-panel h2.a-color-base',
        destination: '#deliver-to-address-text',
        selectedPayment: '#selected-payment-methods-list-container',
        selectedCard: '#payment-option-text-default',
        line: '.checkout-experience-item-block',
        lineItem: '.lineitem-container',
        unitCount: '[id^="lineItemQuantity_"] [data-a-selector="inner-value"]',
        totalRow: '.order-summary-line-definition',
    }
    // Hexium drops the message of a thrown Error but keeps a thrown string.
    const check = (ok, reason) => { if (!ok) throw reason ? 'unverified checkout: ' + reason : Error('unverified checkout') }
    check(location.origin === origin)
    for (const [key, value] of Object.entries(overrides ?? {})) {
        check(Object.hasOwn(selectors, key) && value.trim())
        check(!/^(add|checkout|submit)$|Edit$|Choose$|Apply$/.test(key))
        selectors[key] = value
    }
    // Names what a step still waits for, so a timeout can say so in the log.
    const waiting = reason => {
        window.amazonShareWaiting = reason
        return ''
    }
    waiting('')
    if (document.readyState !== 'complete') return waiting('page load')

    const addressStep = 'address'
    const cardStep = 'card'
    const submitStep = 'submit'
    const cardVerify = 'cardVerify'
    const addressVerify = 'addressVerify'
    const edit = 'edit'
    const changeLabel = 'Change'
    const cardChangeInterval = state.cardChangeMs
    const paymentInstrument = 'input[name="ppw-instrumentRowSelection"]'
    const visible = el => el.checkVisibility({opacityProperty: true, visibilityProperty: true}) && el.getClientRects().length
    const visibleMatches = (selector, root = document) => [...root.querySelectorAll(selector)].filter(visible)
    const oneVisible = (selector, root) => {
        const matches = visibleMatches(selector, root)
        check(matches.length <= 1)
        return matches[0]
    }
    const all = (key, root) => visibleMatches(selectors[key], root)
    const one = (key, root) => oneVisible(selectors[key], root)
    const text = el => el.innerText.trim().replace(/\s+/g, ' ')
    const rawText = el => el.textContent.trim().replace(/\s+/g, ' ')
    const click = el => {
        check(el && !el.matches(disabledControl))
        el.click()
        return 'ok'
    }
    const orderNumber = el => text(el).replace(/^Order (?:#|number:?)\s*/i, '')
    const submitButtons = 'input[type="submit"]'

    if (step === 'session') {
        if (location.pathname.startsWith('/ap/') || document.querySelector('#ap_email, #ap_password')) return 'login'
        if (document.querySelector('#nav-item-signout, a[href*="/gp/flex/sign-out"]') &&
            /order-history|your-orders/.test(location.pathname)) return 'signed_in'
        return ''
    }
    const rowRemoved = 'true'
    const cartActiveRows = () => [...document.querySelectorAll(cartRoot + ' .sc-list-item[data-asin]')]
        .filter(el => visible(el) && el.dataset.removed !== rowRemoved && el.dataset.itemid)
    const cartSavedRows = () => [...document.querySelectorAll('.sc-list-item[data-itemtype="saved"][data-itemid][data-asin]')]
        .filter(el => visible(el) && el.dataset.removed !== rowRemoved)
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
    const cartCounters = () => {
        const active = document.querySelector(cartRoot)?.dataset.cartTotalItemCount
        const nav = document.querySelector(selectors.count)
        return [active, nav ? text(nav) : null]
            .map(value => /^\d+$/.test(value ?? '') ? Number(value) : null)
    }
    const cartAllRemoved = () => {
        const rows = [...document.querySelectorAll(cartRoot + ' .sc-list-item[data-asin]')]
        return rows.length > 0 && rows.every(row => row.dataset.removed === rowRemoved) &&
            cartCounters().some(value => value === 0)
    }
    const cartLoaded = () => Boolean(document.querySelector(cartRoot)) &&
        (cartActiveRows().length > 0 || cartEmpty() || cartAllRemoved())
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
            check(lineASINs.includes(row.dataset.asin))
            const buttons = [...row.querySelectorAll(submitButtons)]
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
    if (step === 'cartSaved') {
        if (!cartLoaded()) return ''
        const rows = cartSavedRows()
        check(rows.every(row => /^\d+$/.test(row.dataset.quantity ?? '')))
        return JSON.stringify(rows.map(row => ({
            id: row.dataset.itemid,
            asin: row.dataset.asin,
            quantity: Number(row.dataset.quantity),
        })))
    }
    if (step === 'cartMoveBack') {
        cartRowID(cartArg)
        if (!cartLoaded()) return ''
        const key = 'cartRowMove' + cartArg
        if (!sessionStorage[key]) {
            const matches = cartSavedRows().filter(row => row.dataset.itemid === cartArg)
            check(matches.length <= 1)
            if (!matches.length) return 'ok'
            const row = matches[0]
            const buttons = [...row.querySelectorAll(submitButtons)].filter(el =>
                el.name === 'submit.move-to-cart.' + cartArg &&
                el.dataset.action === 'move-to-cart' &&
                el.value === 'Move to cart' && visible(el))
            if (!buttons.length) return ''
            check(buttons.length === 1)
            const baseline = cartCounters()
            check(baseline.some(value => value !== null))
            const quantity = Number(row.dataset.quantity)
            check(Number.isInteger(quantity) && quantity > 0)
            sessionStorage[key] = '1'
            sessionStorage[key + afterKey] = JSON.stringify(baseline.map(value => value === null ? null : value + quantity))
            click(buttons[0])
            return ''
        }
        if (!cartCountSettled(JSON.parse(sessionStorage[key + afterKey]))) return ''
        sessionStorage.removeItem(key)
        sessionStorage.removeItem(key + afterKey)
        return 'ok'
    }
    if (step === 'cartTickRow') {
        const target = JSON.parse(cartArg)
        cartRowID(target.row_id)
        check(typeof target.ticked === 'boolean')
        if (!cartLoaded()) return ''
        if (!cartTickSettled()) return ''
        const rows = cartActiveRows()
        const row = rows.find(item => item.dataset.itemid === target.row_id)
        check(row)
        if (!cartTick(row, target.ticked)) return ''
        const expected = rows.reduce((sum, item) =>
            sum + (cartCheckbox(item).checked ? Number(item.dataset.quantity) : 0), 0)
        if (cartSubtotalCount() !== expected) return ''
        return 'ok'
    }
    if (step === 'cartSelect') {
        if (!owned.length) return ''
        if (!cartLoaded()) return ''
        if (!cartTickSettled()) return ''
        const rows = cartActiveRows()
        const ours = new Map()
        for (const target of owned) {
            const row = rows.find(item => item.dataset.itemid === target.row_id)
            check(row && row.dataset.asin === target.asin)
            check(Number(row.dataset.quantity) === target.units)
            ours.set(row.dataset.itemid, row)
        }
        for (const row of rows) {
            if (!cartTick(row, ours.has(row.dataset.itemid))) return ''
        }
        const units = [...ours.values()].reduce((sum, row) => sum + Number(row.dataset.quantity), 0)
        if (cartSubtotalCount() !== units) return ''
        return 'ok'
    }
    if (step === 'cartSelected') {
        if (!owned.length) return ''
        if (!cartLoaded()) return ''
        const rows = cartActiveRows()
        const byID = new Map(rows.map(row => [row.dataset.itemid, row]))
        const wanted = new Set(owned.map(target => target.row_id))
        for (const target of owned) {
            const row = byID.get(target.row_id)
            check(row && row.dataset.asin === target.asin)
            check(Number(row.dataset.quantity) === target.units)
            check(row.dataset.isselected === '1' && cartCheckbox(row).checked)
        }
        const ticked = rows.filter(row => row.dataset.isselected === '1')
        check(ticked.length === wanted.size && ticked.every(row => wanted.has(row.dataset.itemid)))
        const units = owned.reduce((sum, target) => sum + target.units, 0)
        check(cartSubtotalCount() === units)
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
    if (step === 'cartRemoveRow') {
        const target = JSON.parse(cartArg)
        cartRowID(target.row_id)
        if (!cartLoaded()) return ''
        const key = 'cartRowRemoved' + target.row_id
        const rows = cartActiveRows()
        const row = rows.find(item => item.dataset.itemid === target.row_id)
        if (!row) {
            if (!sessionStorage[key]) return 'ok'
            const expected = JSON.parse(sessionStorage[key + afterKey])
            if (!cartCountSettled(expected)) return ''
            sessionStorage.removeItem(key)
            sessionStorage.removeItem(key + afterKey)
            return 'ok'
        }
        if (sessionStorage[key]) return ''
        const button = [...row.querySelectorAll(submitButtons)]
            .filter(el => el.name.startsWith('submit.delete') && el.value === 'Delete' && visible(el))
        if (!button.length) return ''
        check(button.length === 1)
        sessionStorage[key] = '1'
        sessionStorage[key + afterKey] = cartCountAfterDrop(row)
        click(button[0])
        return ''
    }
    if (step === 'cartDecrement') {
        const target = JSON.parse(cartArg)
        cartRowID(target.row_id)
        check(Number.isInteger(target.remaining) && target.remaining > 0)
        if (!cartLoaded()) return ''
        const row = cartActiveRows().find(item => item.dataset.itemid === target.row_id)
        if (!row) return 'ok'
        const fieldset = [...row.querySelectorAll(quantityField)].filter(visible)
        if (!fieldset.length) return ''
        check(fieldset.length === 1)
        const field = fieldset[0]
        const current = Number(field.dataset.steppervalue)
        check(Number.isInteger(current) && current >= target.remaining)
        if (Number(row.dataset.quantity) !== current) return ''
        const key = 'cartDecrement' + target.row_id
        if (sessionStorage[key] !== undefined) {
            if (current !== Number(sessionStorage[key])) return ''
            sessionStorage.removeItem(key)
        }
        if (current <= target.remaining) return 'ok'
        const button = [...field.querySelectorAll('button[data-a-selector="decrement"]')].filter(visible)
        if (!button.length) return ''
        check(button.length === 1)
        check(!button[0].matches(disabledControl))
        sessionStorage[key] = String(current - 1)
        click(button[0])
        return ''
    }
    if (step === 'add') {
        check(!document.querySelector('#gestalt-popover-button-announce')?.checkVisibility())
        const count = one('count')
        check(count && /^\d+$/.test(text(count)))
        check(typeof cartArg === 'string' && cartArg.length > 0)
        if (sessionStorage.cartAddKey !== cartArg) {
            sessionStorage.cartAddKey = cartArg
            delete sessionStorage.cartAddCount
            delete sessionStorage.cartAddDeclined
        }
        if (sessionStorage.cartAddCount === undefined) {
            const button = one('add')
            if (!button) return ''
            check(button.form?.querySelector('input[name="ASIN"]')?.value === cartArg)
            sessionStorage.cartAddCount = text(count)
            click(button)
            return ''
        }
        if (Number(text(count)) > Number(sessionStorage.cartAddCount)) return 'ok'
        // Amazon holds the item until its protection plan offer is answered. Decline it once.
        const offer = oneVisible('#attachSiNoCoverage')
        if (offer && !sessionStorage.cartAddDeclined) {
            sessionStorage.cartAddDeclined = '1'
            click(offer.querySelector('input'))
        }
        return ''
    }
    if (step === 'cartIncrement') {
        const target = JSON.parse(cartArg)
        cartRowID(target.row_id)
        check(Number.isInteger(target.want) && target.want > 0)
        if (!cartLoaded()) return ''
        const row = cartActiveRows().find(item => item.dataset.itemid === target.row_id)
        if (!row) return ''
        const fieldset = [...row.querySelectorAll(quantityField)].filter(visible)
        if (!fieldset.length) return ''
        check(fieldset.length === 1)
        const field = fieldset[0]
        const current = Number(field.dataset.steppervalue)
        check(Number.isInteger(current) && current <= target.want)
        if (Number(row.dataset.quantity) !== current) return ''
        const key = 'cartIncrement' + target.row_id
        if (sessionStorage[key] !== undefined) {
            if (current !== Number(sessionStorage[key])) return ''
            sessionStorage.removeItem(key)
        }
        if (current >= target.want) return 'ok'
        const button = [...field.querySelectorAll('button[data-a-selector="increment"]')].filter(visible)
        if (!button.length) return ''
        check(button.length === 1)
        check(!button[0].matches(disabledControl))
        sessionStorage[key] = String(current + 1)
        click(button[0])
        return ''
    }
    if (step === 'checkout') {
        const button = one('checkout')
        if (!button) return ''
        for (const line of lines) {
            const customization = line.customization
            if (!customization || !Object.keys(customization).length) continue
            check(owned.length > 0)
            const row = owned.find(item => item.asin === line.asin)
            check(row)
            const rows = cartActiveRows().filter(item => item.dataset.itemid === row.row_id)
            check(rows.length === 1 && Number(rows[0].dataset.quantity) === line.quantity)
            const actual = [...rows[0].querySelectorAll('.sc-customizations-value')].map(x=>x.textContent.trim())
            check(actual.length === Object.keys(customization).length)
            for (const [label,value] of Object.entries(customization)) {
                check(actual.filter(text=>text===label+' : '+value || text===label+': : '+value).length===1)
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
    const selectedAddress = () => {
        const name = text(one('recipient'))
        check(/^Delivering to /.test(name))
        return normalizeAddress(name.slice('Delivering to '.length)+' '+text(one('destination')))
    }
    const addressMatches = () => {
        return selectedAddress() === normalizeAddress(pair.address)
    }
    const network = () => {
        const parts = /^.*\b(Mastercard|Visa|American Express|Amex)®?(?: \D*)? (?:••••|ending in) (\d{4})$/i.exec(pair.card)
        check(parts)
        return {brand:networkName(parts[1]), digits:parts[2]}
    }
    // Amazon shortens American Express to Amex in some places.
    const networkName = label => label.toLowerCase().replace('american express', 'amex')
    // Describes a card label for the log without its digits.
    const masked = label => JSON.stringify(label.replace(/\d/g, '#').slice(0, 60))
    const cardMatches = () => {
        const {brand, digits} = network()
        const label = text(one('selectedCard'))
        return networkName(label) === 'paying with '+brand+' '+digits &&
            text(one('selectedPayment')) === label
    }
    const paymentChoice = () => {
        const {brand,digits} = network()
        const choices = [...document.querySelectorAll(paymentInstrument)]
        const matching = choices.filter(c => text(c.closest('label')).endsWith(digits))
        check(matching.length <= 1, matching.length + ' saved cards share the same last digits')
        if (!matching.length) return ''
        const choice = matching[0]
        const label = text(choice.closest('label'))
        check(networkName(label) === brand+' ending in '+digits, 'saved card reads ' + masked(label))
        check(choice.checkVisibility(), 'saved card is hidden')
        return choice
    }
    // Finds the saved addresses that a loose description such as "Alex 32 main" fits.
    const addressHint = label => {
        const filler = new Set(['SA','KANG','KAY','NI','NG','NA','ANG','SI','TO','AT','THE','MY','PLEASE','PO','LANG','RA','ADDRESS','BALAY','BAHAY','HOUSE','HOME','PLACE','LOLA','LOLO','UNIT','APT'])
        const plain = value => value.normalize('NFD').replace(/\p{M}/gu,'').toUpperCase()
            .replace(/\b([A-Z]\d[A-Z])[\s-]*(\d[A-Z]\d)\b/g,'$1$2')
        const split = value => plain(value).split(/[^\p{L}\p{N}]+/u).filter(Boolean)
        const wanted = split(label).filter(word => !filler.has(word) && !/^\p{L}$/u.test(word))
        const oneTypo = (a, b) => {
            if (Math.min(a.length, b.length) < 6 || Math.abs(a.length - b.length) > 1) return false
            let start = 0
            while (start < a.length && a[start] === b[start]) start++
            const rest = (word, skip) => word.slice(start + skip)
            return rest(a, 1) === rest(b, 1) || rest(a, 1) === rest(b, 0) || rest(a, 0) === rest(b, 1)
        }
        const fits = (saved, loose) => {
            const words = split(saved)
            const joined = words.join('')
            return wanted.length > 0 && wanted.every(word => words.includes(word) ||
                /\d/.test(word) && /\p{L}/u.test(word) && word.length > 4 && joined.includes(word) ||
                loose && !/\d/.test(word) && (word.length > 4 && joined.includes(word) ||
                    words.some(other => other.length > 1 && !/\d/.test(other) &&
                        (other.startsWith(word) || word.startsWith(other) || oneTypo(word, other)))))
        }
        return entries => {
            const same = entries.filter(saved => plain(normalizeAddress(saved.label)) === plain(normalizeAddress(label)))
            if (same.length) return same
            const strict = entries.filter(saved => fits(saved.text, false))
            return strict.length ? strict : entries.filter(saved => fits(saved.text, true))
        }
    }
    if (step === 'addressFind' && !canadianCheckout) return JSON.stringify({address: pair.address})
    if (canadianCheckout && step.startsWith(addressStep)) {
        if (step === addressStep || step === addressVerify) {
            if (!one('destination')) {
                return step === addressStep && location.pathname.endsWith('/address') ? edit : ''
            }
            if (addressMatches()) return 'ok'
            if (step === addressVerify) {
                const selected = selectedAddress()
                return state.findAddress && selected.toUpperCase() === normalizeAddress(pair.address).toUpperCase() ? selected : ''
            }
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
        const choiceAddress = r => {
            const fields = r.closest('label')?.querySelector('.destination-data-alignment')?.children
            if (!fields || fields.length < 2) return ''
            return normalizeAddress(fields[0].textContent.trim()+' '+fields[1].textContent.trim())
        }
        if (step === 'addressFind') {
            const saved = choices.map(choiceAddress)
            if (!saved.length || saved.includes('')) return ''
            // Entries can still be loading, so judge the list only once it stays the same.
            const now = Date.now()
            const list = saved.join('\n')
            if (window.addressList?.list !== list) window.addressList = {list, at: now}
            const remaining = window.addressList.at + 1500 - now
            if (remaining > 0) return wakeAfter(remaining)
            const entries = choices.map((choice, index) => {
                const walker = document.createTreeWalker(choice.closest('label').querySelector('.destination-data-alignment'), NodeFilter.SHOW_TEXT)
                const parts = []
                while (walker.nextNode()) parts.push(walker.currentNode.data)
                return {label: saved[index], text: parts.join(' ')}
            })
            // Amazon can hold the same address twice. Identical entries count as one.
            const found = new Map()
            for (const {label} of addressHint(pair.address)(entries)) {
                if (!found.has(label.toUpperCase())) found.set(label.toUpperCase(), label)
            }
            const matches = [...found.values()]
            return JSON.stringify({address: matches.length === 1 ? matches[0] : '', matches, saved: saved.length})
        }
        const wanted = normalizeAddress(pair.address)
        const exact = choices.filter(r => choiceAddress(r) === wanted)
        const matches = exact.length ? exact : choices.filter(r => choiceAddress(r).toUpperCase() === wanted.toUpperCase())
        check(new Set(matches.map(choiceAddress)).size <= 1)
        if (!matches.length) return ''
        const choice = matches.find(r => r.checked) ?? matches[0]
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
                check(!location.pathname.endsWith('/spc'), 'review reads ' + masked(text(one('selectedCard'))))
                return ''
            }
            if (document.querySelector(paymentInstrument)) return edit
            const change = document.querySelector('#checkout-payment-option-panel .expand-panel-button')
            if (window.cardChangeAt === undefined) {
                check(text(change) === changeLabel)
                window.cardChangeAt = Date.now()
                click(change)
                return wakeAfter(cardChangeInterval)
            }
            if (!change || change.matches(disabledControl) || text(change) !== changeLabel) return ''
            const remaining = window.cardChangeAt + cardChangeInterval - Date.now()
            if (remaining > 0) return wakeAfter(remaining)
            window.cardChangeAt = Date.now()
            click(change)
            return wakeAfter(cardChangeInterval)
        }
        if (!location.pathname.endsWith('/pay') || !document.querySelector(paymentInstrument)) return ''
        if (!one('recipient') || !one('destination')) return ''
        check(addressMatches(), 'selected address changed')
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

    const centsPerDollar = 100
    const maxDollarDigits = 7
    const quoteSettleMs = state.quoteSettleMs
    const shippingChargeLabel = 'Shipping & Handling:'
    const shippingDiscountLabels = ['Free Shipping:']
    const promotionLabels = ['Promotion applied::']
    const subscriptionLabels = ['Subscription saving:']
    const asinTestID = '[data-testid^="Item_asin_"]'
    const labelTag = 'label'
    const deliveryRow = '.edg-option-in-tango'
    const deliveryMessage = row => oneVisible('.col-delivery-message', row)
    const radioInput = 'input[type="radio"]'
    const cadAmount = `(?:CAD\\s*\\$?|CDN\\$|\\$)\\s*(\\d{1,${maxDollarDigits}})\\.(\\d{2})`
    const amountPrice = value => {
        const price = new RegExp(`^${cadAmount}$`).exec(value)
        return price ? Number(price[1]) * centsPerDollar + Number(price[2]) : null
    }
    const parseOptionPrice = raw => {
        const value = raw.trim()
        if (new RegExp(`^(?:${cadAmount}\\s+)?FREE$`).test(value)) return 0
        return amountPrice(value)
    }
    const parseDiscountPrice = raw => {
        const value = raw.trim()
        if (value === 'FREE') return 0
        const negative = new RegExp(`^-(?:${cadAmount})$`).exec(value)
        if (negative) return -(Number(negative[1]) * centsPerDollar + Number(negative[2]))
        const amount = amountPrice(value)
        return amount === 0 ? 0 : null
    }
    const countdownText = /\border within(?:\s+\d+\s+(?:hrs?|hours?|mins?|minutes?|secs?|seconds?)\b)+/gi
    const deliveryLabel = el => text(el).replace(countdownText, '').replace(/\s+/g, ' ').trim()
    const deliveryLoading = () => [...document.querySelectorAll('#spc-loading, [data-testid="spc-loading"], [aria-busy="true"]')].some(visible)
    const hiddenDeliveryText = value => /\b(?:choose|select)\s+(?:an?\s+)?(?:\w+\s+){0,2}(?:day|date|slot)s?\b|\b(?:slots?|pickup|pick up|pick-up)\b|\btrial\b|\bprime\b.*\b(?:sign[-\s]*up|join|membership)\b|\b(?:sign[-\s]*up|join)\b.*\bprime\b|\bsubscri|\brecurring\b|\bauto[- ]?deliver|\bevery\s+(?:\d+\s+)?(?:week|month|day|year)s?\b|\bmonthly\b/i.test(value)
    const sameASINs = (left, right) => {
        if (left.length !== right.length) return false
        const a = [...left].sort()
        const b = [...right].sort()
        return a.every((value, index) => value === b[index])
    }
    const hiddenDeliveryRows = scope => [...scope.querySelectorAll(deliveryRow)].filter(el => hiddenDeliveryText(rawText(el)))
    const radioRow = input => input.closest(deliveryRow) || input.closest(labelTag) ||
        (input.id ? [...document.querySelectorAll(labelTag)].find(el => el.htmlFor === input.id) : null) ||
        input.parentElement || input
    const visibleRadios = scope => {
        const found = []
        for (const input of scope.querySelectorAll(radioInput)) {
            const row = radioRow(input)
            if (input.closest(disabledControl) || hiddenDeliveryText(rawText(row))) {
                check(!input.checked)
                continue
            }
            if (!visible(row)) continue
            found.push(input)
        }
        return found
    }
    // Amazon puts items that ship together in one block. Each item is a container
    // followed by its own hidden ASIN, so pair them strictly in that order.
    const orderUnits = blocks => blocks.flatMap(block => {
        const ids = [...block.querySelectorAll(asinTestID)]
        check(ids.length > 0)
        const unit = (id, el) => ({asin: id.textContent.trim(), el, block})
        if (ids.length === 1) return [unit(ids[0], block)]
        const containers = visibleMatches(selectors.lineItem, block)
        check(containers.length === ids.length, 'items in one shipment do not pair up')
        const follows = (first, second) => (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
        check(ids.every((id, index) => follows(containers[index], id) &&
            (index === ids.length - 1 || follows(id, containers[index + 1]))), 'items in one shipment do not pair up')
        return ids.map((id, index) => unit(id, containers[index]))
    })
    const blocksIn = scope => [...scope.querySelectorAll(selectors.line)].filter(visible)
    const deliveryGroups = blocks => {
        const inputsByName = new Map()
        for (const input of visibleRadios(document)) {
            check(input.name)
            if (!inputsByName.has(input.name)) inputsByName.set(input.name, [])
            inputsByName.get(input.name).push(input)
        }
        const groups = new Map()
        const byBlock = new Map()
        const usedBoundaries = new Set()
        for (const [name, inputs] of inputsByName) {
            const lca = inputs.slice(1).reduce((root, input) => {
                while (root && !root.contains(input)) root = root.parentElement
                return root
            }, inputs[0])
            check(lca)
            let boundary = null
            for (let el = lca; el && !boundary; el = el.parentElement) {
                if (el.matches(selectors.line) || blocksIn(el).length > 0) boundary = el
            }
            check(boundary && !usedBoundaries.has(boundary))
            check(inputs.every(input => boundary.contains(input)))
            check(visibleRadios(boundary).every(input => input.name === name))
            const members = boundary.matches(selectors.line) ? [boundary] : blocksIn(boundary)
            check(members.length > 0 && members.every(block => blocks.includes(block)))
            const withRadios = members.filter(block => visibleRadios(block).length > 0)
            check(withRadios.length === 0 || withRadios.length === members.length)
            usedBoundaries.add(boundary)
            for (const block of members) {
                check(!byBlock.has(block))
                byBlock.set(block, name)
            }
            groups.set(name, {inputs, blocks: members})
        }
        for (const block of blocks) {
            if (byBlock.has(block)) continue
            check(groups.size === 0)
            check(visibleRadios(block).length === 0)
        }
        return {groups, byBlock}
    }
    const deliveryQuote = (blocks, units, wantedLines) => {
        const choices = state.choices ?? []
        const blockASINs = block => units.filter(unit => unit.block === block).map(unit => unit.asin)
        const {groups, byBlock} = deliveryGroups(blocks)
        const shipments = []
        const seenASINs = new Set()
        const usedGroups = new Set()
        const addShipment = (asins, options, selected) => {
            for (const asin of asins) {
                check(!seenASINs.has(asin))
                seenASINs.add(asin)
            }
            shipments.push({asins, options, selected})
        }
        const shipmentGroup = name => {
            const group = groups.get(name)
            const shipmentASINs = group.blocks.flatMap(blockASINs)
            const offered = []
            const byKey = new Map()
            const perBlock = new Map()
            let checked = null
            for (const input of group.inputs) {
                const row = radioRow(input)
                if (hiddenDeliveryText(row ? rawText(row) : '')) {
                    check(!input.checked)
                    continue
                }
                const messageEl = deliveryMessage(row)
                const priceEl = oneVisible('.col-delivery-price', row)
                check(messageEl && priceEl)
                const label = deliveryLabel(messageEl)
                check(label.length > 0 && !/\border within\b/i.test(label))
                const price = parseOptionPrice(text(priceEl))
                check(price !== null)
                const key = label + '\0' + price
                const ownerBlock = input.closest(selectors.line)
                const blockKeys = perBlock.get(ownerBlock) ?? new Set()
                perBlock.set(ownerBlock, blockKeys)
                check(!blockKeys.has(key))
                blockKeys.add(key)
                let option = byKey.get(key)
                if (!option) {
                    option = {label, price_cents: price, input, block: ownerBlock}
                    byKey.set(key, option)
                    offered.push(option)
                }
                if (input.checked) {
                    check(checked === null || (checked.label === label && checked.price_cents === price))
                    checked = option
                }
            }
            check(offered.length > 0)
            const matchingChoices = choices.filter(choice => sameASINs(choice.asins, shipmentASINs))
            check(matchingChoices.length <= 1)
            let selected = checked
            if (matchingChoices.length === 1) {
                const choice = matchingChoices[0]
                const target = offered.find(option => option.label === choice.label && option.price_cents === choice.price_cents)
                check(target)
                if (checked && checked.label === choice.label && checked.price_cents === choice.price_cents) {
                    selected = checked
                } else if (!target.input.checked) {
                    click(target.input)
                    return null
                } else {
                    selected = target
                }
            } else if (!selected) {
                return null
            }
            return {
                asins: shipmentASINs,
                options: offered.map(option => ({label: option.label, price_cents: option.price_cents})),
                selected: {label: selected.label, price_cents: selected.price_cents},
            }
        }
        for (const block of blocks) {
            const name = byBlock.get(block)
            if (!name) {
                check(!block.querySelector('input[type="radio"]'))
                addShipment(blockASINs(block), [], {label: '', price_cents: 0})
                continue
            }
            if (usedGroups.has(name)) continue
            usedGroups.add(name)
            const shipment = shipmentGroup(name)
            if (shipment === null) return null
            addShipment(shipment.asins, shipment.options, shipment.selected)
        }
        for (const asin of wantedLines.keys()) check(seenASINs.has(asin))
        check(seenASINs.size === wantedLines.size)
        return shipments
    }

    if (step === submitStep || step === 'preview') {
        const submit = one(submitStep)
        if (!submit) return waiting('order button')
        let items,units,total
        const summary = one('summary')
        let extra = ''
        const wantedLines = new Map(lines.map(line => [line.asin, line.quantity]))
        check(wantedLines.size === lines.length)
        const quantityMatches = (el, wanted) =>
            new RegExp(`^(?:(?:Quantity|Qty):?\\s*)?${wanted}$`).test(el?.value ?? text(el))
        let shipments = []
        let summaryChecked = false
        if (canadianCheckout) {
            check(location.pathname.endsWith('/spc'))
            const blocks = all('line')
            const ids = document.querySelectorAll('[data-testid^="Item_asin_"]')
            if (!summary || !blocks.length || !ids.length) return waiting('summary or items')
            if (![selectors.recipient, selectors.destination, selectors.selectedCard, selectors.selectedPayment]
                    .every(selector => [...document.querySelectorAll(selector)].some(visible))) return waiting('address or card')
            check(addressMatches() && cardMatches())
            check(submit.form?.method === 'post' && new URL(submit.form.action).origin === origin)
            if (ids.length < lines.length || ids.length < blocks.length) {
                return waiting(`items: ${blocks.length} blocks, ${ids.length} products, ${lines.length} ordered`)
            }
            units = orderUnits(blocks)
            // A product outside every block can belong to a block that is still loading.
            if (ids.length !== units.length) return waiting('shipment block')
            const seen = new Set()
            for (const {asin, el} of units) {
                check(wantedLines.has(asin) && !seen.has(asin))
                seen.add(asin)
                const qty = one('unitCount', el)
                if (!qty) return waiting('item quantity')
                check(quantityMatches(qty, wantedLines.get(asin)))
            }
            check(seen.size === lines.length)
            items = blocks
            check(!document.querySelector('input[type=checkbox]:checked'))
            if (deliveryLoading()) return waiting('delivery loading')
            summaryChecked = true
        } else {
            const payment = one('payment')
            const card = one(cardStep)
            check(payment.contains(card) && text(one(addressStep)) === pair.address && text(card) === pair.card)
            extra = text(payment).replace(pair.card, '')
            check(!/visa|master\s*card|amex|american express|ending|debit|\d{4}/i.test(extra))
            items = all('items')
            if (items.length < lines.length) return ''
            check(items.length === lines.length)
            const seen = new Set()
            for (const item of items) {
                check(wantedLines.has(item.dataset.asin) && !seen.has(item.dataset.asin))
                seen.add(item.dataset.asin)
                const qty = one('quantity', item)
                check(qty)
                check(quantityMatches(qty, wantedLines.get(item.dataset.asin)))
            }
            check(seen.size === lines.length)
            units = items.map(el => ({asin: el.dataset.asin, el}))
            total = one('total', summary)
            shipments = lines.map(line => ({asins: [line.asin], options: [], selected: {label: '', price_cents: 0}}))
        }
        const summaryRows = summaryChecked ? all('totalRow', summary) : []
        if (summaryChecked) {
            const rows = summaryRows
            const knownLabels = ['Items:', shippingChargeLabel, 'No-Rush Reward:', 'Estimated Regulatory Fees:', 'Estimated GST/HST:', 'Estimated PST/RST/QST:', 'Import Fees Deposit:', 'Import Fees Deposit', 'Order Total:', ...shippingDiscountLabels, ...promotionLabels, ...subscriptionLabels]
            const itemsLabel = /^Items \(\d+\):$/
            const labelKnown = label => knownLabels.includes(label) || itemsLabel.test(label)
            check(rows.length > 0 && rows.every(row => labelKnown(text(row.previousElementSibling))))
            const totals = rows.filter(row => text(row.previousElementSibling) === 'Order Total:')
            check(totals.length === 1 && totals[0] === rows.at(-1))
            total = totals[0]
        }
        const recurring = /subscri|recurring|auto[- ]?deliver|every\s+(?:\d+\s+)?(?:week|month)s?\b|\bmonthly\b/i
        if (canadianCheckout) {
            for (const item of items) {
                const widgets = [...item.querySelectorAll('[id^="sns-item-"]')].filter(el => {
                    const parent = el.parentElement?.closest('[id^="sns-item-"]')
                    if (parent && item.contains(parent)) return false
                    const boxes = [...el.querySelectorAll('input[type="checkbox"]')]
                    return boxes.length === 1 && !boxes[0].checked
                })
                const hiddenOptions = hiddenDeliveryRows(item)
                const hidden = [...widgets, ...hiddenOptions]
                const remaining = textWithout(item, hidden)
                check(!recurring.test(remaining))
            }
        } else {
            for (const item of items) check(!recurring.test(text(item)))
        }
        const noRushChecked = canadianCheckout && [...document.querySelectorAll(radioInput)].some(input => {
            if (!input.checked) return false
            const message = deliveryMessage(radioRow(input))
            const label = message && visibleMatches('span.a-text-bold', message)[0]
            return label ? /^no-rush\b/i.test(text(label)) : false
        })
        const rewardRows = summaryRows.filter(row => text(row.previousElementSibling) === 'No-Rush Reward:')
        check(rewardRows.length <= 1)
        const rewardRow = rewardRows[0] ?? null
        if (rewardRow && !noRushChecked) return waiting('No-Rush option')
        if (rewardRow) check(/^-\$\d+\.\d{2}$/.test(text(rewardRow)))
        const promotionRows = summaryRows.filter(row => promotionLabels.includes(text(row.previousElementSibling)))
        check(promotionRows.length <= 1)
        const promotionRow = promotionRows[0] ?? null
        if (promotionRow) check(/^(?:--|-\$\d+\.\d{2})$/.test(text(promotionRow)))
        // An account with a subscription benefit gets this discount on one-time purchases.
        // Every Subscribe & Save box was checked to be unticked above.
        const subscriptionRows = summaryRows.filter(row => subscriptionLabels.includes(text(row.previousElementSibling)))
        check(subscriptionRows.length <= 1)
        const subscriptionRow = subscriptionRows[0] ?? null
        if (subscriptionRow) check(/^-\$\d+\.\d{2}$/.test(text(subscriptionRow)))
        const shippingChargeRows = summaryRows.filter(row => text(row.previousElementSibling) === shippingChargeLabel)
        const shippingDiscountRows = summaryRows.filter(row => shippingDiscountLabels.includes(text(row.previousElementSibling)))
        check(shippingChargeRows.length <= 1)
        check(shippingDiscountRows.length <= 1)
        const shippingChargeRow = shippingChargeRows[0] ?? null
        const shippingDiscountRow = shippingDiscountRows[0] ?? null
        let netShippingCents = null
        let shippingDiscountCents = 0
        if (shippingChargeRow || shippingDiscountRow) {
            const chargeCents = shippingChargeRow ? parseOptionPrice(text(shippingChargeRow)) : 0
            check(chargeCents !== null)
            shippingDiscountCents = shippingDiscountRow ? parseDiscountPrice(text(shippingDiscountRow)) : 0
            check(shippingDiscountCents !== null)
            if (!shippingChargeRow) check(shippingDiscountCents >= 0)
            netShippingCents = chargeCents + shippingDiscountCents
            check(netShippingCents >= 0)
        }
        const rewardCells = rewardRow ? [rewardRow, rewardRow.previousElementSibling] : []
        const promotionCells = promotionRow ? [promotionRow, promotionRow.previousElementSibling] : []
        const discountCells = shippingDiscountRow && shippingDiscountCents < 0 ? [shippingDiscountRow, shippingDiscountRow.previousElementSibling] : []
        const subscriptionCells = subscriptionRow ? [subscriptionRow, subscriptionRow.previousElementSibling] : []
        const hiddenCells = [...rewardCells, ...promotionCells, ...subscriptionCells, ...discountCells]
        const summaryText = textWithout(summary, hiddenCells)
        check(!/gift[\s-]*(card|certificate)|reward|points|balance|credit|instal+ment|split|financing|affirm|pay later|subscri|recurring|USD|US\$|-\s*\$/i.test(extra+' '+summaryText))
        const amount = text(total)
        const currency = one('currency')
        if (currency) check(text(currency) === 'CAD')
        if (amount.startsWith('$') && !currency) {
            check(allowCanadianDollarSign && canadianCheckout && document.documentElement.lang.toLowerCase() === 'en-ca')
            check(!/\b(?:USD|EUR|GBP|AUD|NZD|CNY|JPY|INR|MXN|CHF|US dollars?|exchange rate|currency conversion|currency converter)\b|US\$|[€£¥₹]/i.test(document.body.innerText))
            check([...document.querySelectorAll('[id^=checkout-currency-converter]')].every(el=>!text(el)))
        }
        const price = new RegExp(`^${cadAmount}$`).exec(amount)
        check(price)
        const cents = Number(price[1]) * centsPerDollar + Number(price[2])
        check(cents > 0)
        check(!one('confirmation'))
        let shippingCents = 0
        if (canadianCheckout) {
            check(netShippingCents !== null)
            shippingCents = netShippingCents
        } else {
            const rows = summaryChecked ? summaryRows : summary ? all('totalRow', summary) : []
            const charged = rows.filter(row => text(row.previousElementSibling) === shippingChargeLabel)
            check(charged.length <= 1)
            if (charged.length === 1) {
                shippingCents = parseOptionPrice(text(charged[0]))
                check(shippingCents !== null)
            }
        }
        if (canadianCheckout) {
            if (deliveryLoading()) return waiting('delivery loading')
            const delivery = deliveryQuote(items, units, wantedLines)
            if (delivery === null) {
                window.amazonShareQuoteCheck = undefined
                return waiting('selected delivery option')
            }
            shipments = delivery
            const unknownPrice = shipments.some(shipment => shipment.selected.label === '')
            if (!unknownPrice) {
                const sum = shipments.reduce((total, shipment) => total + shipment.selected.price_cents, 0)
                if (shippingCents !== sum) {
                    window.amazonShareQuoteCheck = undefined
                    return waiting(`shipping ${shippingCents} to match ${shipments.length} deliveries of ${sum}`)
                }
            }
        }
        const quote = {total_cents: cents, shipping_cents: shippingCents, shipments}
        quote.breakdown = summaryRows.map(row => ({
            label: text(row.previousElementSibling),
            amount_cents: parseOptionPrice(text(row)) ?? parseDiscountPrice(text(row))
        }))
        quote.items = units.map(({asin, el}) => {
            const detail = selector => {
                const matches = visibleMatches(selector, el)
                return matches.length === 1 ? text(matches[0]).slice(0, 512) : ''
            }
            return {
                asin, quantity: wantedLines.get(asin),
                title: detail('.item-title, .lineitem-title-text, [data-testid^="Item_title_"], .a-truncate-cut'),
                seller: detail('.item-seller, .lineitem-seller-section, [data-testid^="Item_seller_"]').replace(/^Sold by\s+/, ''),
                price_cents: amountPrice(detail('.item-price, .lineitem-price-text, [data-testid^="Item_price_"]').replace(/\s*\(.*\)$/, ''))
            }
        })
        const snapshot = JSON.stringify({lines: lines.map(line => [line.asin, line.quantity]), quote})
        const now = Date.now()
        const previous = window.amazonShareQuoteCheck
        if (!previous || previous.snapshot !== snapshot) {
            window.amazonShareQuoteCheck = {snapshot, at: now}
            return wakeAfter(quoteSettleMs)
        }
        if (now - previous.at < quoteSettleMs) return wakeAfter(previous.at + quoteSettleMs - now)
        window.amazonShareQuoteCheck = undefined
        const current = JSON.stringify(quote)
        if (step === 'preview') return current
        check(state.arg === current)
        click(submit)
        return String(cents)
    }
    if (step === 'confirmation') {
        const id = one(step)
        if (id) return orderNumber(id)
        // This page holds a purchase reference that looks like an order number but is not one.
        return location.pathname.startsWith('/gp/buy/thankyou/') && all('placed').length === 1 ? 'placed' : ''
    }
    const productLinks = root => [...new Set([...root.querySelectorAll('a[href]')]
        .map(link => /\/(?:dp|gp\/product)\/([A-Z0-9]{10})(?:\/|$)/.exec(link.pathname ?? '')?.[1]).filter(Boolean))]
    if (step === 'orderList') {
        const entries = all('orderEntry')
        if (!entries.length) {
            return document.readyState === 'complete' && /\b0 orders placed\b/.test(document.body.innerText) ? '[]' : ''
        }
        return JSON.stringify(entries.map(entry => {
            const ids = text(one('orderEntryID', entry)).match(/\b\d{3}-\d{7}-\d{7}\b/g) ?? []
            check(ids.length === 1)
            return {id: ids[0], asins: productLinks(entry)}
        }))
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
        const timing = /^(?:(?:arriving|out for delivery|delivered|shipped|ordered|order placed|delayed|cancelled|canceled)\s+)((?:(?:today|tomorrow|yesterday|monday|tuesday|wednesday|thursday|friday|saturday|sunday|jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?|by|on|at|between|and|to|am|pm)\b|\d{1,2}(?:am|pm)?\b|20\d\d\b|[ ,.:–-])+)$/i
        // A shipment is the largest box around its heading that holds no other heading.
        const headings = [...document.querySelectorAll(selectors.status)]
        const shipmentBox = el => {
            let box = el
            while (box.parentElement && headings.every(other => other === el || !box.parentElement.contains(other))) box = box.parentElement
            return box
        }
        return JSON.stringify(shipments.map(el => ({
            asins: productLinks(shipmentBox(el)),
            status: shipmentState(el),
            timing: text(el).length <= 96 ? text(el).match(timing)?.[1] : undefined
        })))
    }
    throw Error("unknown step")
}
