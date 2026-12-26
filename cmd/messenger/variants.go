package main

import (
	"math/rand/v2"
	"slices"
	"sync"
)

// alternatives are other ways to say a phrase. They keep the same placeholders
// and command words as the phrase in that language. Totals, purchase steps and
// warnings about ordering twice have none, so they always read the same.
type alternatives struct{ en, tl, ceb []string }

var variants = map[string]alternatives{
	introduction: {
		[]string{"Hey, I'm Rem 🐾 Small dachshund, big on Amazon orders.", "Hello! Rem here, your mini dachshund for all things Amazon 🐾"},
		[]string{"Hello! Ako si Rem, ang mini dachshund na bahala sa Amazon orders niyo 🐾", "Uy, hi! Rem ito 🐾 Maliit na aso, pero ako ang taga-order sa Amazon."},
		[]string{"Hello! Ako si Rem, ang mini dachshund nga bahala sa inyong Amazon orders 🐾", "Uy, hi! Rem ni 🐾 Gamay nga iro, pero ako ang tig-order sa Amazon."},
	},
	hello: {
		[]string{"Hey hey 🐾", "Hello! Good to hear from you 🐾", "Hi there! *tail wag*", "Oh hey, you're back 🐾"},
		[]string{"Uy, hello! 🐾", "Hi hi! *wagwag buntot*", "Uy, nandito ka ulit 🐾", "Hello! Kumusta? 🐾"},
		[]string{"Uy, hello! 🐾", "Hi hi! *kiwil-kiwil ikog*", "Uy, naa na pud ka 🐾", "Hello! Kumusta? 🐾"},
	},
	notUnderstood: {
		[]string{"You lost me there 😅 Send me an Amazon link, or reply HELP.", "Oops, that one went over my head. An Amazon link works, or reply HELP."},
		[]string{"Ay, hindi ko nakuha iyon 😅 Amazon link lang, o reply ka ng HELP.", "Teka, naguluhan ako. Send mo yung Amazon link, o reply ka ng HELP."},
		[]string{"Ay, wala nako nakuha 😅 Amazon link lang, o reply lang og HELP.", "Kadiyot, nalibog ko. I-send ang Amazon link, o reply lang og HELP."},
	},
	shoppingOnly: {
		[]string{"Ha, that's beyond this little dog. Amazon shopping is my thing! Send me a link, or reply HELP.", "I wish I could help with that, but I only do Amazon 😅 Send me a link, or reply HELP."},
		[]string{"Naku, hindi ko na sakop iyan 😅 Amazon lang ang alam ko. Send ka ng link, o reply ka ng HELP."},
		[]string{"Naku, dili na na nako sakop 😅 Amazon ra akong nahibaw-an. Send lang og link, o reply lang og HELP."},
	},
	unavailable: {
		[]string{"Ugh, something's not working on my end. Try me again in a few minutes?", "Sorry, I hit a snag. Give me a few minutes and try again."},
		[]string{"Ay, may aberya sa akin. Balikan mo ako maya-maya ha.", "Sorry, ayaw gumana ngayon. Subukan mo ulit mamaya-maya."},
		[]string{"Ay, naay aberya diri nako. Balika lang ko unya-unya ha.", "Sorry, dili mogana karon. Sulayi lang balik unya-unya."},
	},
	hintNumber: {
		[]string{"Which number? Just 1, for example.", "I just need a number here, like 1."},
		[]string{"Anong number? Kahit 1 lang, ganyan.", "Number lang ang kailangan ko, like 1."},
		[]string{"Unsa nga number? Bisan 1 lang, ingon ana.", "Number ra akong kinahanglan, like 1."},
	},
	hintYes: {
		[]string{"Is that a YES or a NO?", "Sorry, was that YES or NO?"},
		[]string{"Oo ba iyan o hindi?", "Teka, oo o hindi?"},
		[]string{"Oo ba na o dili?", "Kadiyot, oo o dili?"},
	},
	noCardLink: {
		[]string{"Hmm, no Amazon item in there that I can see. Can you copy the link and paste it here?"},
		[]string{"Hmm, walang Amazon item na lumabas sa akin. Puwede mo bang i-copy yung link at i-paste dito?"},
		[]string{"Hmm, walay Amazon item nga nigawas diri. Pwede nimo i-copy ang link ug i-paste diri?"},
	},
	needProduct: {
		[]string{"I need an Amazon link first.", "Which item? Send me the Amazon link."},
		[]string{"Kailangan ko muna yung Amazon link.", "Aling item? Send mo yung Amazon link."},
		[]string{"Kinahanglan una nako ang Amazon link.", "Unsa nga item? I-send ang Amazon link."},
	},
	"Got something in mind? Send me the Amazon link and I'll take it from there. Not sure how? Reply HELP.": {
		[]string{"What are we shopping for? Drop me an Amazon link, or reply HELP to see how it works.", "Send over an Amazon link whenever you're ready. Reply HELP if you'd like the steps."},
		[]string{"Ano'ng bibilhin natin? Send mo lang yung Amazon link, o reply ka ng HELP kung paano.", "Kapag may nagustuhan ka, send mo lang yung Amazon link. HELP naman kung gusto mong malaman kung paano."},
		[]string{"Unsay paliton nato? I-send lang ang Amazon link, o reply lang og HELP kung unsaon.", "Kung naa kay naibgan, i-send lang ang Amazon link. HELP pud kung gusto ka makabalo unsaon."},
	},
	"You already have an order waiting on you. Want to see it? Reply YES.": {
		[]string{"There's still an order waiting for your answer. Reply YES and I'll pull it up.", "Before anything else, one order still needs your answer. Reply YES to take a look."},
		[]string{"May isa ka pang order na naghihintay ng sagot mo. Ipakita ko?", "Naka-pending pa yung isang order mo. Tingnan natin?"},
		[]string{"Naa pa kay usa ka order nga naghulat sa imong tubag. Ipakita nako?", "Naka-pending pa imong usa ka order. Tan-awon nato?"},
	},
	"Your cart is empty. Send me an Amazon link to add something.": {
		[]string{"Your cart is empty right now. Send me an Amazon link and we'll fix that.", "Nothing in there yet, it's empty! Got an Amazon link for me?"},
		[]string{"Wala pang laman ang cart mo eh. May Amazon link ka ba diyan?", "Bakante pa yung cart mo. Send mo lang yung Amazon link kapag may gusto ka."},
		[]string{"Wala pay sulod imong cart oy. Naa kay Amazon link diha?", "Bakante pa imong cart. I-send lang ang Amazon link kung naa kay gusto."},
	},
	"I don't see that one for this item.": {
		[]string{"Hmm, this one doesn't come in that.", "No luck, I can't find that option for this item."},
		[]string{"Hmm, wala yatang ganyan dito.", "Ay, wala silang ganyan para dito."},
		[]string{"Hmm, murag walay ingon ana diri.", "Ay, wala silay ingon ana ani."},
	},
	"Got it, %s.": {
		[]string{"Nice, %s.", "Alright, %s.", "%s, noted!"},
		[]string{"Okay, %s.", "Noted, %s.", "Ayos, %s."},
		[]string{"Okay, %s.", "Noted, %s.", "Ayos, %s."},
	},
	"Your cart:": {
		[]string{"Here's what's in your cart:", "So far you've got:", "In your cart right now:"},
		[]string{"Ito ang laman ng cart mo:", "So far, ito na:", "Nasa cart mo ngayon:"},
		[]string{"Mao ni sulod sa imong cart:", "So far, mao ni:", "Naa karon sa imong cart:"},
	},
	"Want me to check the total with tax and delivery? Nothing gets bought yet.\nOr send another link if there's more to add.": {
		[]string{"Shall I check the total with tax and delivery? I won't buy anything yet.\nStill shopping? Just send the next link.", "Should I go check the total, tax and delivery included? Nothing gets bought yet.\nIf you want something else too, send me the link."},
		[]string{"Kunin ko na ba yung total, kasama tax at delivery? Hindi ko pa ito bibilhin.\nKung may gusto ka pa, send mo lang yung link.", "Gusto mo bang i-check ko na ang total with tax and delivery? Wala pang bibilhin.\nPuwede ka pang magdagdag, link lang."},
		[]string{"Kuhaon na nako ang total, apil tax ug delivery? Dili pa nako ni paliton.\nKung naa pa kay gusto, i-send lang ang link.", "Gusto nimo i-check na nako ang total with tax and delivery? Wala pay paliton.\nPwede pa ka magdugang, link lang."},
	},
	"Wrong address? Reply ADDRESS.": {
		[]string{"Need it to go somewhere else? Reply ADDRESS.", "Not the right place? Reply ADDRESS."},
		[]string{"Hindi diyan? Reply ka lang ng ADDRESS.", "Kung sa iba pala, reply ka ng ADDRESS."},
		[]string{"Dili diha? Reply lang og ADDRESS.", "Kung sa lain diay, reply lang og ADDRESS."},
	},
	"There's nothing more to show.": {
		[]string{"That's all of them.", "That's the whole list."},
		[]string{"Wala na, iyon na lahat.", "Hanggang diyan na lang."},
		[]string{"Wala na, mao ra to tanan.", "Hangtod diha ra."},
	},
	"To see more, reply MORE.": {
		[]string{"There's more! Reply MORE.", "Want the rest? Reply MORE."},
		[]string{"May kasunod pa, reply ka ng MORE.", "Gusto mo pa ng iba? Reply ka ng MORE."},
		[]string{"Naa pay sunod, reply lang og MORE.", "Gusto pa ka og uban? Reply lang og MORE."},
	},
	"Where should I send it? Just the name or street is fine, I'll find the saved address on Amazon.": {
		[]string{"Where's this one going? A name or street is enough, I'll look up the saved address on Amazon.", "Who's it for, or what street? I'll track down the saved address on Amazon."},
		[]string{"Kanino o saan ko ito ipapadala? Name lang o street, hahanapin ko na sa mga naka-save sa Amazon."},
		[]string{"Kang kinsa o asa nako ni ipadala? Name lang o street, pangitaon ra nako sa mga naka-save sa Amazon."},
	},
	"Where should I send it?": {
		[]string{"Where's this one going?", "Where do you want it delivered?"},
		[]string{"Saan ko ito ipapadala?", "Saan natin ide-deliver?"},
		[]string{"Asa nako ni ipadala?", "Asa nato ni i-deliver?"},
	},
	"Send me the number. If it's not there, just the name or street is fine.": {
		[]string{"The number is enough. Somewhere new? Give me the name or street.", "Just tell me the number, or a name or street if it's not listed."},
		[]string{"Number lang, okay na. Kung wala diyan, name o street.", "Alin diyan? Number lang, o name o street kung wala sa list."},
		[]string{"Number lang, okay na. Kung wala diha, name o street.", "Asa ana? Number lang, o name o street kung wala sa list."},
	},
	"Same address as last time?\n%s": {
		[]string{"Sending it to the same place again?\n%s", "Should it go here, like last time?\n%s"},
		[]string{"Dito pa rin ba ide-deliver?\n%s", "Sa dati pa rin?\n%s"},
		[]string{"Diri ra gihapon i-deliver?\n%s", "Sa daan ra gihapon?\n%s"},
	},
	"If so, reply YES and I'll check the total with tax and delivery. Nothing gets bought yet. If not, reply NO.": {
		[]string{"Reply YES and I'll go check the total with tax and delivery, no buying yet. Reply NO to pick another place."},
		[]string{"Kung oo, kukunin ko na yung total with tax and delivery. Wala pang bibilhin. Kung hindi, sabihin mo lang hindi."},
		[]string{"Kung oo, kuhaon na nako ang total with tax and delivery. Wala pay paliton. Kung dili, ingna lang ko og dili."},
	},
	"You don't have any orders yet. Send me an Amazon link to start one.": {
		[]string{"No orders yet! Send me an Amazon link and we'll get your first one going."},
		[]string{"Wala pa tayong na-order para sa iyo. Send ka ng Amazon link, simulan natin."},
		[]string{"Wala pa tay na-order para nimo. Send lang og Amazon link, sugdan nato."},
	},
	"Your orders:": {
		[]string{"Here's what you've ordered:", "Here are your orders:"},
		[]string{"Ito lahat ng order mo:", "Heto yung mga order mo:"},
		[]string{"Mao ni tanan nimong order:", "Ania imong mga order:"},
	},
	"Reply with a number to see that order.": {
		[]string{"Want a closer look at one? Send me its number.", "Which one are you curious about? The number will do."},
		[]string{"May gusto ka bang silipin? Number lang.", "Kung gusto mong makita yung isa, send mo yung number niya."},
		[]string{"Naa kay gusto silipon? Number lang.", "Kung gusto nimo makita ang usa, i-send ang number niya."},
	},
	"Okay, I'll check the total with Amazon.": {
		[]string{"On it! I'll go get the total from Amazon.", "Sure thing, asking Amazon for the total now."},
		[]string{"Okay, kukunin ko na yung total sa Amazon.", "Sige, tatanungin ko na si Amazon kung magkano lahat."},
		[]string{"Okay, kuhaon na nako ang total sa Amazon.", "Sige, pangutan-on na nako si Amazon kung tagpila tanan."},
	},
	"Okay, I'll check the new total with Amazon.": {
		[]string{"Got it, I'll ask Amazon for the new total.", "Changed! Let me get the new total from Amazon."},
		[]string{"Okay, kukunin ko yung bagong total sa Amazon."},
		[]string{"Okay, kuhaon nako ang bag-ong total sa Amazon."},
	},
	"I'll message you here when there's news.": {
		[]string{"I'll let you know as soon as I hear something.", "You'll hear from me when there's an update.", "I'll bark when there's news 🐾"},
		[]string{"Sasabihan kita agad kapag may update.", "Tatahol ako kapag may balita 🐾"},
		[]string{"Ingnon dayon tika kung naay update.", "Mopaghot ko kung naay balita 🐾"},
	},
	"Sorry, I can't order this one for you. Please send me a different link.": {
		[]string{"Aw, this one I can't order. Do you have a different link?"},
		[]string{"Ay, hindi ko kaya itong isang ito. May ibang link ka ba?"},
		[]string{"Ay, dili nako kaya kining usa. Naa kay laing link?"},
	},
	"I can't see the price yet. I'll show you the full price before you buy anything.": {
		[]string{"The price isn't showing for me yet, but you'll see the full amount before you buy anything."},
		[]string{"Ayaw pang lumabas ng presyo. Makikita mo muna yung total bago bilhin."},
		[]string{"Dili pa mogawas ang presyo. Makita una nimo ang total before paliton."},
	},
	"It's %s.": {
		[]string{"This one's %s.", "Going for %s."},
		[]string{"%s ito.", "Nasa %s siya."},
		[]string{"%s ni.", "Naa sa %s ang presyo."},
	},
	"Selected: %s": {
		[]string{"You've got: %s", "This is the one in: %s"},
		[]string{"Ito yung: %s", "Naka-select: %s"},
		[]string{"Mao ni ang: %s", "Naka-select: %s"},
	},
	"How many do you want?": {
		[]string{"How many should I get?", "How many would you like?", "Want it? Tell me how many."},
		[]string{"Ilan ang kukunin ko?", "Ilan ang bibilhin natin?", "Gusto mo ito? Ilan?"},
		[]string{"Pila akong kuhaon?", "Pila kabuok atong paliton?", "Gusto ka ani? Pila kabuok?"},
	},
	"Want another color, size or style? Reply CHOICES.": {
		[]string{"There are other options too, reply CHOICES to see them.", "Not quite the one? Reply CHOICES for the others."},
		[]string{"May iba pang klase nito, reply ka ng CHOICES.", "Hindi ito yung gusto mo? Reply ka ng CHOICES para sa iba."},
		[]string{"Naa pay laing klase ani, reply lang og CHOICES.", "Dili ni ang imong gusto? Reply lang og CHOICES para sa uban."},
	},
	"This item comes in only one style.": {
		[]string{"There's just the one version of this.", "No other options here, just this one."},
		[]string{"Ito lang talaga, walang ibang klase."},
		[]string{"Mao ra gyud ni, walay laing klase."},
	},
	"Which one do you want?": {
		[]string{"Which one's the winner?", "Which of these do you like?", "Take your pick:"},
		[]string{"Alin ang trip mo?", "Pili ka lang:", "Alin sa mga ito?"},
		[]string{"Asa ani imong ganahan?", "Pili lang:", "Hain ani?"},
	},
	"Just send me the number.": {
		[]string{"The number is all I need.", "Tell me the number."},
		[]string{"Number lang, okay na.", "Sabihin mo lang yung number."},
		[]string{"Number lang, okay na.", "Ingna lang ko sa number."},
	},
	"Sorry, I couldn't find that product. Please check the link or try again in a minute.": {
		[]string{"Hmm, I sniffed around but couldn't find that one. Can you check the link, or try again in a minute?"},
		[]string{"Hmm, inamoy-amoy ko na pero hindi ko makita. Paki-check yung link, o ulitin mo maya-maya."},
		[]string{"Hmm, gisimhot-simhot na nako pero wala nako makit-an. I-check ang link, o balika lang unya-unya."},
	},
	"I'm still waiting for Amazon's price.": {
		[]string{"Still waiting on Amazon for the price.", "Amazon hasn't given me the price yet."},
		[]string{"Wala pa yung presyo ni Amazon, hinihintay ko pa.", "Ang tagal ni Amazon, wala pang presyo."},
		[]string{"Wala pa ang presyo ni Amazon, gihulat pa nako.", "Dugaya ni Amazon oy, wala pay presyo."},
	},
	"Here's what I found:": {
		[]string{"Ooh, a shopping spree! Here's the list:", "Here you go 🐾"},
		[]string{"Uy, ang dami! Ito yung listahan:", "Heto na 🐾"},
		[]string{"Uy, daghana! Mao ni ang lista:", "Ania na 🐾"},
	},
	"Got it, I'm adding these:": {
		[]string{"Okay, these are going in:", "Sure, adding these:"},
		[]string{"Okay, isasama ko ito:"},
		[]string{"Okay, iapil nako ni:"},
	},
	"Okay, I won't add it. Send me another link any time.": {
		[]string{"No problem, we'll skip it. Send me another link whenever you like.", "Alright, not that one. Got another link?"},
		[]string{"Sige, skip natin iyon. Send ka lang ng ibang link.", "Okay, hindi na iyon. May iba ka bang link?"},
		[]string{"Sige, skip nato to. Send lang og laing link.", "Okay, dili na to. Naa kay laing link?"},
	},
	"Okay, nothing was bought. Your cart is saved. Reply CART when you're ready.": {
		[]string{"No rush, nothing was bought. I've saved your cart, so reply CART when you're ready.", "Sure, it can wait. Nothing was bought and your cart is saved. Reply CART to pick it back up."},
		[]string{"Sige, walang nagmamadali. Wala pang binili, nasa cart mo pa rin. Reply ka ng CART kapag handa ka na."},
		[]string{"Sige, walay apura. Wala pay napalit, naa ra sa imong cart. Reply lang og CART kung andam na ka."},
	},
	"Okay. Reply STATUS when you want to see it.": {
		[]string{"No problem, reply STATUS when you want a look.", "Sure, later then. Just reply STATUS."},
		[]string{"Sige, mamaya na lang. Reply ka ng STATUS."},
		[]string{"Sige, unya na lang. Reply lang og STATUS."},
	},
}

func (l language) wordings(s string) []string {
	base, other := s, variants[s].en
	switch p, ok := translations[s]; {
	case ok && l == tagalog:
		base, other = p.tl, variants[s].tl
	case ok && l == cebuano:
		base, other = p.ceb, variants[s].ceb
	}
	return append([]string{base}, other...)
}

// choose picks one of n wordings. Tests replace it to get the first one.
var choose = freshChoice()

// freshChoice picks at random but never the same wording twice in a row.
func freshChoice() func(key string, n int) int {
	var mu sync.Mutex
	last := map[string]int{}
	return func(key string, n int) int {
		mu.Lock()
		defer mu.Unlock()
		previous, seen := last[key]
		if !seen {
			last[key] = rand.IntN(n)
			return last[key]
		}
		if n > 1 {
			last[key] = (previous + 1 + rand.IntN(n-1)) % n
		}
		return last[key]
	}
}

func (l language) text(s string) string {
	options := l.wordings(s)
	if len(options) == 1 {
		return options[0]
	}
	return options[choose(string(l)+"\x00"+s, len(options))]
}

// says reports whether a reply is any wording of a phrase.
func (l language) says(reply, s string) bool { return slices.Contains(l.wordings(s), reply) }
