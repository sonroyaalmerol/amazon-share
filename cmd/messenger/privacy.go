package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// vault holds the real values behind the placeholders the model sees. It stays
// in this process. A placeholder keeps its meaning as long as the conversation.
type vault struct {
	places []string        // Saved addresses, [address 1].
	hidden []string        // Names, streets, contact details, [private 1].
	links  []string        // [link 1].
	words  map[string]bool // Words of saved addresses. True if one alone tells who or where.
	loaded bool            // The saved addresses were read at least once.
	card   string
}

var (
	placeholder = regexp.MustCompile(`(?i)\[(?:(address|private|link) (\d+)|card)\]`)
	wordPattern = regexp.MustCompile(`[\pL\pN]+(?:['’][\pL]+)?`)
	urlPattern  = regexp.MustCompile(`(?i)^\W*(?:https?://|www\.|(?:a\.co|amzn\.to)/)`)

	linkInText = regexp.MustCompile(`(?i)\b(?:https?://|www\.|(?:[\pL\pN-]+\.)+[a-z]{2,}/)[^\s"'<>()\[\],]+`)

	// Contact details and places that are private wherever they appear.
	privatePatterns = []*regexp.Regexp{
		regexp.MustCompile(`[\pL\pN._%+-]+@[\pL\pN-]+(?:\.[\pL\pN-]+)+`),
		regexp.MustCompile(`(?i)[\pL\pN._%+-]+\s*[(\[]\s*at\s*[)\]]\s*[\pL\pN.-]+`),
		regexp.MustCompile(`(?i)\b\d+[a-z]?\s+(?:[\pL'.]+\s+){1,3}(?:street|st|avenue|ave|road|rd|drive|boulevard|blvd|crescent|cres|court|lane|ln|terrace|trail|parkway|pkwy|highway|hwy)\b\.?`),
		regexp.MustCompile(`\b\d+\s+(?:\p{Lu}[\pL'.]*\s+){1,3}(?:Way|Place|Pl|Dr|Ct|Circle|Gate|Square)\b\.?`),
		regexp.MustCompile(`@[\pL\pN_][\pL\pN_.]{2,}`),
		// Birth dates. Recent dates stay readable for questions about orders.
		regexp.MustCompile(`\b(?:19\d{2}|20[01]\d)[-/.]\d{1,2}[-/.]\d{1,2}\b|\b\d{1,2}[-/.]\d{1,2}[-/.](?:19\d{2}|20[01]\d)\b`),
		regexp.MustCompile(`(?i)\b[a-z]\d[a-z][ -]?\d[a-z]\d\b`),
		regexp.MustCompile(`(?i)\b(?:unit|apt|apartment|suite)\s*#?\s*\d+[a-z]?\b`),
		regexp.MustCompile(`\b\d{3}-\d{4}\b|\b\d{5}(?:-\d{4})?\b`),
	}
	longNumber = regexp.MustCompile(`(?:^|[^\pL\pN$.,-])\+?\(?\d[\d ().-]{7,}\d\b`)

	// personCue matches words that come right before a person or place.
	selfCue   = regexp.MustCompile(`\b(?i:i['’]?m|this is|it['’]s|ni|nina)\s+(\p{Lu}[\pL'’-]+(?:\s+\p{Lu}[\pL'’-]+){0,2})`)
	personCue = regexp.MustCompile(`(?i)\b(?:kay|kang|kina|si|sina|name is|name's|named|(?:is|one|some|this|these|those|that|it|them|gift|present|order|\d) for|(?:send|ship|deliver|mail|address|padala|ipadala|i-?send|i-?deliver|i-?ship)\b[^.?!\n]{0,40}?\b(?:to|for|sa|is))\s+`)
)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

var (
	// genericPlace words say nothing alone. Some are also colors or everyday words.
	genericPlace = wordSet(`street st avenue ave road rd drive dr boulevard blvd crescent cres court ct lane ln way place pl terrace trail
		circle square gate parkway pkwy highway hwy unit apt apartment suite floor po box main park hill hills lake river bay green grove valley view
		king queen new old north south east west n s e w ne nw se sw the of and a on bc ab qc mb sk ns nb nl pe yt nt nu ontario alberta canada ca
		black white red blue brown grey gray orange pink purple yellow gold silver small medium large at to go in is it no ok ko ni na sa`)
	kin = wordSet(`my our the friend sister brother tita tito ate kuya lola lolo ninong ninang aunt auntie uncle cousin mr mrs ms dr sir maam
		akong ang among atong kay si wife husband boss neighbor neighbour`)
	// ordinary words are never a name or a place someone could be found by.
	ordinary = wordSet(`me you him her them us it he she they this that these those there here one two three same address place home house work office
		mama papa mom dad mum nanay tatay mommy daddy instead please pls palihug too also now na lang ra po ha rem thanks thank and or with by on in at as
		last time before again asap for to from of is are if when but not no yes ok okay sure done a an all both only just maybe can could will tomorrow today
		monday tuesday wednesday thursday friday saturday sunday january february march april may june july august september october november december
		balay bahay amo amin ila kanila iyo imo ako akin akoa ko ka siya sila diri dito didto doon dayon gihapon rin din pa ug og at ang mga naman muna una
		order cart total price item items black white red blue brown grey gray green orange pink purple yellow small medium large
		christmas birthday kids adults men women work school free cheap buy whatever wherever anywhere usual default current new other another different
		sale real winter summer cat cats dog dogs babies boy boys girl girls running travel camping sure example outside inside indoor outdoor everyone everybody`)
)

var accents = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ú", "u", "ù", "u", "û", "u", "ü", "u", "ñ", "n", "ç", "c")

// plainWord makes "Peña's" and "pena" the same word.
func plainWord(word string) string {
	word = accents.Replace(strings.ToLower(word))
	return strings.TrimSuffix(strings.TrimSuffix(word, "'s"), "’s")
}

func (v *vault) learn(orders ...order) {
	for _, o := range orders {
		places := slices.Clone(o.Matches)
		if o.Quote != nil && o.Address != "" {
			places = append(places, o.Address)
		} else if o.Address != "" && !slices.Contains(v.places, o.Address) {
			v.hide(o.Address) // Only what a member typed.
		}
		for _, place := range places {
			if slices.Contains(v.places, place) {
				continue
			}
			v.places = append(v.places, place)
			if v.words == nil {
				v.words = map[string]bool{}
			}
			for _, word := range wordPattern.FindAllString(place, -1) {
				word = plainWord(word)
				if strings.ContainsFunc(word, unicode.IsLetter) {
					v.words[word] = !genericPlace[word] && len(word) > 1
				} else if len(word) > 2 {
					v.words[word] = false
				}
			}
		}
		for _, l := range o.Items {
			v.learnItem(l.item)
		}
	}
}

// learnItem hides the text a member had put on a product.
func (v *vault) learnItem(i item) {
	for _, value := range i.Customization {
		if !allOrdinary(value) {
			v.hide(value)
		}
	}
}

func allOrdinary(text string) bool {
	for _, word := range wordPattern.FindAllString(strings.ToLower(text), -1) {
		if !ordinary[word] {
			return false
		}
	}
	return true
}

func stored(list *[]string, kind, value string) string {
	i := slices.IndexFunc(*list, func(s string) bool { return strings.EqualFold(s, value) })
	if i < 0 {
		*list = append(*list, value)
		i = len(*list) - 1
	}
	return fmt.Sprintf("[%s %d]", kind, i+1)
}

// hide returns the placeholder for a private value.
func (v *vault) hide(value string) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) < 2 || placeholder.MatchString(value) {
		return value
	}
	return stored(&v.hidden, "private", value)
}

// outside changes text but leaves placeholders alone.
func outside(text string, change func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range placeholder.FindAllStringIndex(text, -1) {
		b.WriteString(change(text[last:m[0]]) + text[m[0]:m[1]])
		last = m[1]
	}
	return b.String() + change(text[last:])
}

func partOfWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// replaceWhole replaces a value in any letter case, but not inside a longer word.
func replaceWhole(text, value, with string) string {
	words := strings.Fields(strings.ToLower(value))
	if len(words) == 0 || !strings.Contains(strings.ToLower(text), words[0]) {
		return text // Skips the slow search nearly always.
	}
	pattern := regexp.MustCompile(`(?i)` + strings.Join(strings.Fields(regexp.QuoteMeta(value)), `\s+`))
	return outside(text, func(s string) string {
		var b strings.Builder
		last := 0
		for _, m := range pattern.FindAllStringIndex(s, -1) {
			before, _ := utf8.DecodeLastRuneInString(s[:m[0]])
			after, _ := utf8.DecodeRuneInString(s[m[1]:])
			if partOfWord(before) || partOfWord(after) {
				continue
			}
			b.WriteString(s[last:m[0]] + with)
			last = m[1]
		}
		return b.String() + s[last:]
	})
}

// redact replaces every value already known to be private.
func (v *vault) redact(text string) string {
	type secret struct{ value, name string }
	var secrets []secret
	for i, place := range v.places {
		secrets = append(secrets, secret{place, fmt.Sprintf("[address %d]", i+1)})
	}
	for i, value := range v.hidden {
		secrets = append(secrets, secret{value, fmt.Sprintf("[private %d]", i+1)})
	}
	for i, link := range v.links {
		secrets = append(secrets, secret{link, fmt.Sprintf("[link %d]", i+1)})
	}
	// Longest first, in case one value is part of another.
	slices.SortStableFunc(secrets, func(a, b secret) int { return len(b.value) - len(a.value) })
	for _, s := range secrets {
		text = replaceWhole(text, s.value, s.name)
	}
	if v.card != "" {
		text = replaceWhole(text, v.card, "[card]")
	}
	return outside(text, v.hideKnownWords)
}

// hideKnownWords hides parts of saved addresses, such as a first name or a
// street. Everyday words count only next to another part.
func (v *vault) hideKnownWords(text string) string {
	words := wordPattern.FindAllStringIndex(text, -1)
	var b strings.Builder
	last := 0
	for i := 0; i < len(words); {
		telling, known := v.words[plainWord(text[words[i][0]:words[i][1]])]
		if !known {
			i++
			continue
		}
		j := i + 1
		for ; j < len(words) && len(strings.Trim(text[words[j-1][1]:words[j][0]], " ,.#-")) == 0; j++ {
			more, ok := v.words[plainWord(text[words[j][0]:words[j][1]])]
			if !ok {
				break
			}
			telling = telling || more
		}
		run := text[words[i][0]:words[j-1][1]]
		if telling || j-i > 1 && strings.ContainsFunc(run, unicode.IsDigit) {
			b.WriteString(text[last:words[i][0]] + v.hide(run))
			last = words[j-1][1]
		}
		i = j
	}
	return b.String() + text[last:]
}

// mask also finds private details in free text that were never seen before.
func (v *vault) mask(text string) string {
	text = v.redact(text)
	text = outside(text, func(s string) string {
		return linkInText.ReplaceAllStringFunc(s, func(link string) string { return stored(&v.links, "link", link) })
	})
	text = outside(text, func(s string) string {
		return longNumber.ReplaceAllStringFunc(s, func(number string) string {
			digits := 0
			for _, r := range number {
				if unicode.IsDigit(r) {
					digits++
				}
			}
			if digits < 9 { // Dates have eight.
				return number
			}
			// The match starts with the character before the number.
			start := strings.IndexAny(number, "+(0123456789")
			return number[:start] + v.hide(number[start:])
		})
	})
	for _, pattern := range privatePatterns {
		text = outside(text, func(s string) string { return pattern.ReplaceAllStringFunc(s, v.hide) })
	}
	text = outside(text, func(s string) string {
		return selfCue.ReplaceAllStringFunc(s, func(match string) string {
			name := selfCue.FindStringSubmatch(match)[1]
			if first, _, _ := strings.Cut(name, " "); ordinary[strings.ToLower(first)] {
				return match
			}
			return strings.TrimSuffix(match, name) + v.hide(name)
		})
	})
	return outside(text, v.hidePeople)
}

// hidePeople hides who or what follows words such as "send it to" or "kay".
func (v *vault) hidePeople(text string) string {
	from := 0
	for from < len(text) {
		m := personCue.FindStringIndex(text[from:])
		if m == nil {
			break
		}
		start := from + m[1]
		end := start
		at := start
		for count := 0; count < 5; count++ {
			w := wordPattern.FindStringIndex(text[at:])
			if w == nil || strings.Trim(text[at:at+w[0]], " -'’") != "" {
				break
			}
			word := strings.ToLower(text[at+w[0] : at+w[1]])
			if end == start && kin[word] {
				start = at + w[1]
				end, at = start, start
				continue
			}
			if ordinary[word] {
				break
			}
			at += w[1]
			end = at
		}
		value := strings.TrimSpace(text[start:end])
		if !strings.ContainsFunc(value, unicode.IsLetter) {
			from += m[1]
			continue
		}
		lead := text[start:end][:strings.Index(text[start:end], value)]
		name := v.hide(value)
		text = text[:start] + lead + name + text[end:]
		from = start + len(lead) + len(name)
	}
	return text
}

// reveal puts the real values back.
func (v *vault) reveal(text string) string {
	return placeholder.ReplaceAllStringFunc(text, func(s string) string {
		m := placeholder.FindStringSubmatch(s)
		list := v.hidden
		switch strings.ToLower(m[1]) {
		case "":
			if v.card != "" {
				return v.card
			}
			return s
		case "address":
			list = v.places
		case "link":
			list = v.links
		}
		if n, _ := strconv.Atoi(m[2]); n > 0 && n <= len(list) {
			return list[n-1]
		}
		return s
	})
}

// maxHidden limits the values kept for one conversation.
const maxHidden = 300

// tidyVault forgets hidden values once no message refers to them. A full vault
// also ends the conversation. Saved addresses stay.
func (c *conversation) tidyVault() {
	if len(c.vault.hidden)+len(c.vault.links) > maxHidden {
		c.history = history{last: c.history.last}
	}
	if len(c.history.entries) > 0 {
		return
	}
	c.vault.hidden, c.vault.links = nil, nil
	// The cart may still hold something private.
	c.vault.learn(order{selection: c.draft})
	c.vault.learnItem(c.product.Item)
	for _, s := range c.queue {
		c.vault.learnItem(s.Item)
	}
	if c.active == "" && len(c.draft.Items) == 0 {
		c.titles, c.images = nil, nil
	}
}

// outgoing prepares a member's message for the provider.
func (c *conversation) outgoing(text string) string {
	if c.answersPrivately(text) {
		return c.vault.hide(text)
	}
	var parts, plain []string
	flush := func() {
		if len(plain) > 0 {
			parts = append(parts, c.vault.mask(strings.Join(plain, " ")))
			plain = nil
		}
	}
	for _, word := range strings.Fields(text) {
		link := strings.Trim(word, `"'()[]<>,.!`)
		switch asin := productASIN(link); {
		case asin != "":
			flush()
			parts = append(parts, "Amazon item "+asin) // Drops tracking data from the link.
		case urlPattern.MatchString(word):
			flush()
			if short := shortURL(link); short != "" {
				link = short
			}
			parts = append(parts, stored(&c.vault.links, "link", link))
		default:
			plain = append(plain, word)
		}
	}
	flush()
	return strings.Join(parts, " ")
}

// answersPrivately reports whether a whole message is an address, a name or a
// text for a product, going by what was asked.
func (c *conversation) answersPrivately(text string) bool {
	if slices.ContainsFunc(strings.Fields(text), urlPattern.MatchString) || !typedAddress(text) {
		return false
	}
	words := wordPattern.FindAllString(strings.ToLower(text), -1)
	if len(words) == 0 || c.product.offers(strings.TrimSpace(text)) {
		return false
	}
	if c.wantsText() {
		return !allOrdinary(text)
	}
	if c.step != askAddress {
		return false
	}
	if n, err := strconv.Atoi(words[0]); err == nil {
		return n > 10 && len(words) > 1 // Smaller numbers are quantities.
	}
	return !slices.ContainsFunc(words, func(word string) bool {
		return ordinary[word] || kin[word] || c.product.offers(word)
	})
}

// wantsText reports whether the next open field of a personalized item takes
// the member's own text.
func (c *conversation) wantsText() bool {
	if !c.product.Item.AcceptTerms {
		return false
	}
	for _, f := range c.product.Product.Fields {
		if _, filled := c.product.Item.Customization[f.Label]; !filled {
			return f.Type == "text"
		}
	}
	return false
}

// loadPlaces makes sure the saved addresses are known before anything is sent.
func (c *conversation) loadPlaces(ctx context.Context) bool {
	if !c.vault.loaded {
		_, err := c.loadOrders(ctx)
		return err == nil
	}
	return true
}

// fits tells the model which saved addresses its placeholders belong to, so it
// can notice that a named person is not the suggested one.
func (v *vault) fits(masked string) string {
	var b strings.Builder
	for _, name := range slices.Compact(slices.Sorted(slices.Values(placeholder.FindAllString(masked, -1)))) {
		if !strings.HasPrefix(name, "[private") {
			continue
		}
		var places []string
		for i, place := range v.places {
			if containsWords(place, v.reveal(name)) {
				places = append(places, fmt.Sprintf("[address %d]", i+1))
			}
		}
		if len(places) > 0 {
			fmt.Fprintf(&b, "\n[App] %s is part of %s and of no other saved address.", name, strings.Join(places, ", "))
		}
	}
	return b.String()
}

// only returns the saved address a message names, if there is exactly one.
func (v *vault) only(masked string) string {
	found := ""
	for _, name := range placeholder.FindAllString(masked, -1) {
		for _, place := range v.places {
			if value := v.reveal(name); value != place && !containsWords(place, value) || place == found {
				continue
			}
			if found != "" {
				return ""
			}
			found = place
		}
	}
	return found
}
