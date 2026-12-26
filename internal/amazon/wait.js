(state, timeout, read) => {
    const events = new AbortController()
    const {promise, resolve} = Promise.withResolvers()
    let timer
    const stop = () => {
        observer.disconnect()
        events.abort()
        clearTimeout(timer)
    }
    const wake = () => {
        stop()
        resolve(true)
    }
    const observer = new MutationObserver(wake)
    const observe = () => observer.observe(document, {
        childList:true, subtree:true, attributes:true, characterData:true
    })
    const textWithout = (root, hidden) => {
        if (observer.takeRecords().length) wake()
        observer.disconnect()
        const displays = hidden.map(el=>el.style.display)
        try {
            for (const el of hidden) el.style.display = 'none'
            return root.innerText.trim().replace(/\s+/g,' ')
        } finally {
            hidden.forEach((el,index)=>{ el.style.display = displays[index] })
            if (!events.signal.aborted) observe()
        }
    }
    observe()
    for (const type of ['load','readystatechange','input','change','transitionend','animationend','pageshow','hashchange','popstate']) {
        window.addEventListener(type, wake, {capture:true, signal:events.signal})
    }
    window.navigation?.addEventListener('currententrychange', wake, {signal:events.signal})
    let delay = timeout
    const wakeAfter = ms => {
        delay = Math.min(delay, ms)
        return ''
    }
    try {
        const result = read(state, wakeAfter, textWithout)
        if (result) {
            stop()
            return result
        }
        if (!events.signal.aborted) {
            timer = setTimeout(delay < timeout ? wake : () => {
                stop()
                resolve(false)
            }, delay)
        }
        return promise
    } catch (error) {
        stop()
        throw error
    }
}
