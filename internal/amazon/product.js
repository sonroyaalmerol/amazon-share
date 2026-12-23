async (origin, item, add) => {
    const check = ok => { if (!ok) throw Error('unverified selection') }
    const list = (root, selector) => [...root.querySelectorAll(selector)]
    const visible = el => el?.checkVisibility({visibilityProperty:true}) && el.getClientRects().length
    const text = el => el.innerText.trim()
    const wait = async read => {
        for (let n=0; n<80; n++) {
            const result=read()
            if (result) return result
            await new Promise(resolve=>setTimeout(resolve,100))
        }
        throw Error('selection not available')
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
    const source = [...document.scripts].find(s=>s.textContent.includes('twister-js-init-dpx-data') &&
        s.textContent.includes('"dimensionValuesDisplayData"'))?.textContent
    if (source) {
        const dimensions = JSON.parse(source.match(/"dimensions"\s*:\s*(\[[^\n]*?\])/)[1])
        const rows = JSON.parse(source.match(/"dimensionValuesDisplayData"\s*:\s*(\{[^\n]*?\})\s*,/)[1])
        check(Array.isArray(dimensions) && dimensions.every(k=>/^[a-zA-Z0-9_]+$/.test(k)))
        product.variants = Object.create(null)
        for (const [id,values] of Object.entries(rows)) {
            if (!/^[A-Z0-9]{10}$/.test(id) || !Array.isArray(values) || values.length!==dimensions.length ||
                !values.every(v=>typeof v==='string' && v.length<=512)) continue
            product.variants[id] = Object.fromEntries(dimensions.map((key,n)=>[key,values[n]]))
        }
    }
    if (item.variant && Object.keys(item.variant).length) check(equal(item.variant,product.variants?.[item.asin]||{}))
    const answers=item.customization||{}
    if (!product.customizable) {
        check(!Object.keys(answers).length && !item.accept_customization_terms)
        product.ready=!!visible(document.querySelector('#add-to-cart-button'))
        if (!product.ready) product.unsupported='no standard add-to-cart control'
        return JSON.stringify(product)
    }
    if (!item.accept_customization_terms) return JSON.stringify(product)
    check(text(customize).toLowerCase()==='customize now')
    customize.click()
    const doc=await wait(()=>{
        const d=document.querySelector('#gc-iframe')?.contentDocument
        return d?.location.origin===origin && d.location.pathname==='/customization/form' &&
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
            check(found.length===1 && !found[0].disabled && found[0].getAttribute('aria-disabled')!=='true')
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
            f.values=choices.map(radioText)
            read=()=>{const r=el.querySelector('[role=radio][aria-checked=true]');return r ? radioText(r) : ''}
            if (requested && requested!==read()) match(choices,radioText).click()
        } else if (el.classList.contains('gc-TextInputComponent')) {
            f.type='text'
            const input=el.querySelector('input[type=text],input:not([type]),textarea')
            check(input && !input.disabled)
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
            button.scrollIntoView({block:'center'})
            if (button.getAttribute('aria-expanded')!=='true') button.click()
            const pane=await wait(()=>doc.getElementById(button.getAttribute('aria-controls')))
            const choices=list(pane,font?'[role=option]':'[role=radio]')
            check(choices.length>0)
            f.values=choices.map(optionName)
            if(requested && requested!==read()) match(choices,optionName).click()
            else button.click()
        }
        await new Promise(resolve=>doc.defaultView.requestAnimationFrame(()=>resolve()))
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
        !!visible(button) && !button.disabled && !doc.querySelector('[aria-invalid=true],input[type=file]') &&
        !list(doc,'input,textarea,select').some(x=>visible(x)&&!x.closest(typeSelector))
    if (add && product.ready) {
        check(asin()===item.asin && text(document.querySelector('#nav-cart-count'))==='0')
        check(list(doc,'button[role=combobox]').some(x=>visible(x)&&text(x)==='Quantity: 1'))
        for(const [el,read] of applied) check(visible(el) && read()===(answers[labelOf(el)]||''))
        check(text(button)==='Add to cart')
        button.click()
        await wait(()=>doc.querySelector('[data-testid=gc-add-another-button-go-to-cart]'))
    }
    return JSON.stringify(product)
}
