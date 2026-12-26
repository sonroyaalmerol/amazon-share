async (origin, item, add, maxQuantity) => {
    const check = ok => { if (!ok) throw Error('unverified selection') }
    const list = (root, selector) => [...root.querySelectorAll(selector)]
    const visible = el => el?.checkVisibility({visibilityProperty:true}) && el.getClientRects().length
    const text = el => el.innerText.trim()
    const wait = async read => {
        const {promise,resolve,reject}=Promise.withResolvers()
        const changes={subtree:true,childList:true,attributes:true,characterData:true}
        let observed
        const update=()=>{
            try {
                const frame=document.querySelector('#gc-iframe')?.contentDocument
                if (frame && frame!==observed) {
                    observer.observe(frame,changes)
                    observed=frame
                }
                const result=read()
                if (result) resolve(result)
            } catch (err) {
                reject(err)
            }
        }
        const observer=new MutationObserver(update)
        const deadline=setTimeout(()=>reject(Error('selection not available')),8000)
        try {
            observer.observe(document,changes)
            document.addEventListener('load',update,true)
            update()
            return await promise
        } finally {
            clearTimeout(deadline)
            observer.disconnect()
            document.removeEventListener('load',update,true)
        }
    }
    const equal = (a,b) => Object.keys(a).length === Object.keys(b).length &&
        Object.entries(a).every(([key,value])=>Object.hasOwn(b,key) && b[key]===value)
    check(location.origin===origin)
    const asin = () => document.querySelector('#ASIN')?.value ||
        document.querySelector('#add-to-cart-button')?.form?.querySelector('input[name=ASIN]')?.value
    check(asin()===item.asin)
    const customize = document.querySelector('#gestalt-popover-button-announce')
    const product = {asin:item.asin,title:document.querySelector('#productTitle')?.innerText.trim()||'',
        customizable:!!visible(customize),ready:false}
    const photo = src => {
        const url = URL.parse(src)
        return url?.protocol==='https:' && ['m.media-amazon.com','images-na.ssl-images-amazon.com'].includes(url.hostname) &&
            url.pathname.startsWith('/images/I/') ? url.origin+url.pathname.replace(/\._[^/]*_(?=\.\w+$)/,'') : ''
    }
    const enabled = el => !el.closest(':disabled,[aria-disabled="true"]')
    if (!add) {
        product.quantities = list(document,'select#quantity option').filter(enabled)
            .map(option=>Number(option.value)).filter(n=>Number.isInteger(n) && n>=1 && n<=maxQuantity)
        const content = el => el?.textContent.trim().replace(/\s+/g,' ') || ''
        const read = selector => content(document.querySelector(selector))
        const labels = selector => list(document,selector).filter(visible).map(content).filter(Boolean)
        product.byline = read('#bylineInfo')
        product.categories = labels('#wayfinding-breadcrumbs_feature_div a')
        product.features = labels('#feature-bullets li .a-list-item')
        product.description = document.querySelector('#productDescription')?.innerText.trim()
        product.specifications = Object.create(null)
        for (const row of list(document,'#productOverview_feature_div tr, #productDetails_techSpec_section_1 tr, #productDetails_detailBullets_sections1 tr')) {
            const [key,value] = row.cells
            if (row.cells.length===2 && content(key) && content(value) && !value.querySelector('#averageCustomerReviews'))
                product.specifications[content(key)] = content(value)
        }
        const images = new Set()
        for (const image of list(document,'#landingImage, #imgBlkFront, #altImages .imageThumbnail img')) {
            for (const src of [image.dataset.oldHires,image.src]) {
                if (photo(src)) {
                    images.add(photo(src))
                    break
                }
            }
        }
        product.images = [...images]
        const stars = read('#acrPopover .a-icon-alt') || document.querySelector('#acrPopover')?.title
        const rating = stars?.match(/^([0-5](?:\.\d+)?) out of 5 stars$/i)
        if (rating && Number(rating[1])<=5) product.rating = Number(rating[1])
        const count = read('#acrCustomerReviewText').match(/^\(?([\d,]+)\)?(?: (?:global )?ratings?)?$/i)
        if (count && Number.isSafeInteger(Number(count[1].replaceAll(',',''))))
            product.rating_count = Number(count[1].replaceAll(',',''))

        const core = ':is(#corePriceDisplay_desktop_feature_div, #corePrice_feature_div)'
        const prices = new Set(labels(core+' .priceToPay .a-offscreen, '+core+' .apexPriceToPay .a-offscreen, '+core+' .apex-pricetopay-value .a-offscreen, #priceblock_ourprice, #priceblock_dealprice'))
        if (prices.size) product.price = [...prices].join(' / ')
        const amount = product.price?.match(/^(?:CA|CDN\s*)?\$\s*(\d{1,9}|\d{1,3}(?:,\d{3}){1,2})\.(\d{2})$/)
        if (amount) product.price_cents = Number(amount[1].replaceAll(',',''))*100 + Number(amount[2])
        product.list_price = read(core+' .basisPrice .a-offscreen')
        product.availability = read('#availability').replace(/\s*\{.*$/,'')
        product.seller = read('#sellerProfileTriggerId') || read('#merchantInfoFeature_feature_div .offer-display-feature-text-message')
        product.ships_from = read('#fulfillerInfoFeature_feature_div .offer-display-feature-text-message')
        product.delivery = read('#mir-layout-DELIVERY_BLOCK-slot-PRIMARY_DELIVERY_MESSAGE_LARGE')
        product.returns = read('#returnsInfoFeature_feature_div .offer-display-feature-text-message')
    }
    const variantData = source => {
        const tokens = /"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|`(?:\\[\s\S]|[^`\\])*`|\/\/[^\n]*|\/\*[\s\S]*?\*\/|[{}[\]]/g
        const stack = []
        let data
        for (const match of source.matchAll(tokens)) {
            const token = match[0]
            const current = stack.at(-1)
            if (token.startsWith('"') && current?.opener==='{') {
                const colon = /^\s*:\s*/.exec(source.slice(match.index+token.length))
                if (!colon) continue
                const key = JSON.parse(token)
                if (current.rowIDs) {
                    check(!current.rowIDs.has(key))
                    current.rowIDs.add(key)
                } else if (key==='dimensions' || key==='dimensionValuesDisplayData') {
                    check(!Object.hasOwn(current.fields,key))
                    const start = match.index+token.length+colon[0].length
                    check(source[start]===(key==='dimensions'?'[':'{'))
                    current.pending = key
                }
            } else if (token==='{' || token==='[') {
                const key = current?.pending
                if (current) current.pending = undefined
                const frame = {opener:token,key,start:match.index,fields:{}}
                if (key==='dimensionValuesDisplayData') frame.rowIDs = new Set()
                stack.push(frame)
            } else if (token==='}' || token===']') {
                check(current?.opener===(token==='}'?'{':'['))
                stack.pop()
                if (current.key) {
                    check(/^\s*[,}]/.test(source.slice(match.index+1)))
                    stack.at(-1).fields[current.key] = JSON.parse(source.slice(current.start,match.index+1))
                }
                if (current.fields.dimensionValuesDisplayData) {
                    check(!data && current.fields.dimensions)
                    data = current.fields
                }
            }
        }
        check(data && !stack.length)
        return data
    }
    const marker = 'twister-js-init-dpx-data'
    const sources = [...document.scripts].filter(s=>(s.id===marker || s.textContent.includes(marker)) &&
        s.textContent.includes('"dimensionValuesDisplayData"'))
    if (sources.length) {
        check(sources.length===1)
        const {dimensions,dimensionValuesDisplayData:rows} = variantData(sources[0].textContent)
        check(Array.isArray(dimensions) && dimensions.length<=16 && new Set(dimensions).size===dimensions.length &&
            dimensions.every(k=>typeof k==='string' && /^[a-zA-Z0-9_]+$/.test(k)))
        product.variants = Object.create(null)
        for (const [id,values] of Object.entries(rows)) {
            if (!/^[A-Z0-9]{10}$/.test(id) || !Array.isArray(values) || values.length!==dimensions.length ||
                !values.every(v=>typeof v==='string' && v.length<=512)) continue
            product.variants[id] = Object.fromEntries(dimensions.map((key,n)=>[key,values[n]]))
        }
    }
    if (!add && product.variants) {
        product.variant_images = Object.create(null)
        for (const image of list(document,'img.swatch-image[alt], [id^="variation_"] li img[alt]')) {
            const src = photo(image.src)
            if (!src) continue
            for (const [id,values] of Object.entries(product.variants))
                if (Object.values(values).includes(image.alt.trim())) product.variant_images[id] ??= src
        }
    }
    if (item.variant && Object.keys(item.variant).length) check(equal(item.variant,product.variants?.[item.asin]||{}))
    const answers=item.customization||{}
    if (!product.customizable) {
        check(!Object.keys(answers).length && !item.accept_customization_terms)
        const button=document.querySelector('#add-to-cart-button')
        product.ready=!!visible(button) && enabled(button)
        if (!product.ready) product.unsupported='no standard add-to-cart control'
        return JSON.stringify(product)
    }
    if (!item.accept_customization_terms) return JSON.stringify(product)
    check(text(customize).toLowerCase()==='customize now')
    customize.click()
    const doc=await wait(()=>{
        const d=document.querySelector('#gc-iframe')?.contentDocument
        return d?.location.origin===origin && d.location.pathname==='/customization/form' && d.readyState!=='loading' &&
            d.querySelector('.gc-component') && d
    })
    const clean = s=>s.trim().replace(/:\s*$/,'').trim()
    const typeSelector='.gc-OptionChooserComponent,.gc-TextInputComponent,.gc-FontChooserComponent,.gc-ColorChooserComponent,.gc-ImageInputComponent'
    const components=()=>list(doc,typeSelector).filter(visible)
    const labelOf = el=>clean(el.querySelector('.gc-component-label')?.textContent ||
        el.querySelector('button[aria-label]')?.getAttribute('aria-label')?.split('::')[0] || '')
    const radioText = radio=>text(radio.querySelector('.gc-swatch-label'))
    const radios=el=>list(el,'[role=radio]').filter(visible)
    const applied=new Map()
    product.fields=[]
    for (let n=0; n<32; n++) {
        const el=components().find(x=>!applied.has(x))
        if (!el) break
        const label=labelOf(el)
        check(label && !product.fields.some(f=>f.label===label))
        const requested=Object.hasOwn(answers,label) ? answers[label] : undefined
        const f={label,required:!el.querySelector('.gc-component-label-optional')}
        const match=(choices,read)=>{
            const found=choices.filter(x=>read(x)===requested)
            check(found.length===1 && enabled(found[0]))
            return found[0]
        }
        let read
        if (el.classList.contains('gc-ImageInputComponent')) {
            f.type='upload'
            product.unsupported='file uploads'
            read=()=>''
        } else if (el.classList.contains('gc-OptionChooserComponent')) {
            f.type='choice'
            const expand=el.querySelector('.gc-toggle-list-toggle-button')
            if (expand && /^See all/i.test(text(expand))) {
                const before=radios(el).length
                expand.click()
                await wait(()=>radios(el).length>before)
            }
            const choices=radios(el)
            check(choices.length>0)
            f.values=choices.filter(enabled).map(radioText)
            read=()=>{const r=el.querySelector('[role=radio][aria-checked=true]');return r ? radioText(r) : ''}
            const target=requested && match(choices,radioText)
            if (target && requested!==read()) target.click()
        } else if (el.classList.contains('gc-TextInputComponent')) {
            f.type='text'
            const input=el.querySelector('input[type=text],input:not([type]),textarea')
            check(input && enabled(input) && !input.readOnly)
            f.max_length=Number(text(el).match(/\/(\d+) characters/i)?.[1]||Math.max(0,input.maxLength))
            read=()=>input.value
            if (requested) {
                check(!f.max_length || requested.length<=f.max_length)
                const setter=Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input),'value').set
                setter.call(input,requested)
                input.dispatchEvent(new doc.defaultView.Event('input',{bubbles:true}))
                input.blur()
            }
        } else {
            const font=el.classList.contains('gc-FontChooserComponent')
            f.type=font?'font':'colour'
            const button=el.querySelector('button[aria-haspopup]')
            const optionName=x=>font?text(x):x.getAttribute('aria-label')
            read=()=>font?text(button):button.getAttribute('aria-label').split('::').at(-1).trim()
            check(button && enabled(button))
            button.scrollIntoView({block:'center'})
            if (button.getAttribute('aria-expanded')!=='true') button.click()
            const pane=await wait(()=>doc.getElementById(button.getAttribute('aria-controls')))
            const choices=list(pane,font?'[role=option]':'[role=radio]')
            check(choices.length>0)
            f.values=choices.filter(enabled).map(optionName)
            const target=requested && match(choices,optionName)
            if (target && requested!==read()) target.click()
            else button.click()
        }
        await new Promise(resolve=>doc.defaultView.requestAnimationFrame(()=>resolve()))
        if (requested) await wait(()=>read()===requested)
        f.selected=read()
        if (requested) check(f.selected===requested)
        applied.set(el,read)
        product.fields.push(f)
    }
    check(components().length===applied.size && components().every(el=>applied.has(el)))
    check(Object.keys(answers).every(k=>product.fields.some(f=>f.label===k)))
    const button=doc.querySelector('[data-testid=gc-add-to-cart-button]')
    product.ready=!product.unsupported && product.fields.length>0 &&
        product.fields.every(f=>f.selected ? answers[f.label]===f.selected : !f.required) &&
        !!visible(button) && enabled(button) && !doc.querySelector('[aria-invalid=true],input[type=file]') &&
        !list(doc,'input,textarea,select').some(x=>visible(x)&&!x.closest(typeSelector))
    if (add && product.ready) {
        check(asin()===item.asin)
        check(list(doc,'button[role=combobox]').some(x=>visible(x)&&text(x)==='Quantity: 1'))
        for(const [el,read] of applied) check(visible(el) && read()===(answers[labelOf(el)]||''))
        check(text(button)==='Add to cart')
        button.click()
        await wait(()=>doc.querySelector('[data-testid=gc-add-another-button-go-to-cart]'))
    }
    return JSON.stringify(product)
}
