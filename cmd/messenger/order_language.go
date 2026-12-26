package main

var orderPhrases = []phrase{
	{help,
		`Ipadala ang link mula sa Amazon.ca, a.co o amzn.to, o ang asin B012345678. Para sa mga pagpipilian, ipadala ang variants o product.
add 2 · magdagdag ng dalawa
buy · magsimula ng cart para sa isang produkto
cart · tingnan ang laman ng cart
qty 1 3 · gawing tatlo ang dami ng item 1
remove 1 · alisin ang item 1
addresses · pumili ng dating address
address FULL LABEL · gumamit ng naka-save na address
checkout · kunin ang presyo gamit ang totoong cart
status · tingnan ang pinakabagong quote
delivery 1 2 · pakete 1, opsyon 2
edit · baguhin ang quote bago kumpirmahin
cancel · alisin ang cart o quote na hindi pa kumpirmado
orders · tingnan ang mga dating order
status ID · tingnan ang lagay ng order`,
		`Ipadala ang link gikan sa Amazon.ca, a.co o amzn.to, o ang asin B012345678. Para makita ang mga kapilian, ipadala ang variants o product.
add 2 · pagdugang og duha
buy · pagsugod og cart para sa usa ka produkto
cart · tan-awa ang sulod sa cart
qty 1 3 · himoang tulo ang gidaghanon sa item 1
remove 1 · tangtanga ang item 1
addresses · pagpili og kanhing address
address FULL LABEL · gamita ang naka-save nga address
checkout · kuhaa ang presyo gamit ang tinuod nga cart
status · tan-awa ang pinakabag-ong quote
delivery 1 2 · pakete 1, opsyon 2
edit · usba ang quote sa dili pa kumpirmahon
cancel · tangtanga ang cart o quote nga wala pa makumpirma
orders · tan-awa ang mga miaging order
status ID · tan-awa ang kahimtang sa order`},
	{"\nOptional shopping chat · ask QUESTION or chat on for 15 minutes. Ollama Cloud or OpenCode Go receives free-form questions and cart counts. Keep personal details out of questions.",
		"\nKung gusto mong makipag-chat, ipadala ang ask QUESTION o chat on para sa 15 minuto. Matatanggap ng Ollama Cloud o OpenCode Go ang mga tanong mo at ang bilang ng mga item sa cart. Huwag isama ang personal na detalye.",
		"\nKung gusto kang makig-chat, ipadala ang ask QUESTION o chat on para sa 15 minutos. Madawat sa Ollama Cloud o OpenCode Go ang imong mga pangutana ug ang ihap sa mga item sa cart. Ayaw iapil ang personal nga detalye."},
	{"Send ping to test the connection. Shopping is disabled.", "Ipadala ang ping para subukan ang koneksyon. Naka-off ang pamimili.", "Ipadala ang ping para sulayan ang koneksyon. Naka-off ang pagpamalit."},
	{"Send checkout by itself to request a quote.", "Ipadala lang ang checkout para makakuha ng quote.", "Ipadala lang ang checkout para makakuha og quote."},
	{"Send status to check your order. Use edit to change a pending quote.", "Ipadala ang status para tingnan ang order mo. Gamitin ang edit para baguhin ang quote bago kumpirmahin.", "Ipadala ang status para tan-awon ang imong order. Gamita ang edit para usbon ang quote sa dili pa kumpirmahon."},
	{"Send addresses first and choose a listed number.", "Ipadala muna ang addresses at pumili ng numero sa listahan.", "Ipadala una ang addresses ug pagpili og numero sa listahan."},
	{"Send address followed by the complete saved label including recipient and unit (up to 512 bytes).", "Ipadala ang address, kasunod ang buong naka-save na address, kasama ang pangalan ng tatanggap at unit (hanggang 512 bytes).", "Ipadala ang address ug isunod ang kompletong naka-save nga address, apil ang ngalan sa modawat ug ang unit (hangtod sa 512 bytes)."},
	{"Your cart already has items. Send add to include this product or cart to review.", "May laman na ang cart mo. Ipadala ang add para idagdag ang produktong ito o cart para tingnan ang laman.", "Naa nay sulod ang imong cart. Ipadala ang add para idugang kini nga produkto o cart para makita ang sulod."},
	{"Already in cart. Send qty %d N to change quantity or remove %d to replace it.", "Nasa cart na ito. Ipadala ang qty %d N para baguhin ang dami o remove %d para mapalitan ito.", "Naa na ni sa cart. Ipadala ang qty %d N para usbon ang gidaghanon o remove %d para mapulihan kini."},
	{"Your cart already has 10 products.", "May 10 produkto na sa cart mo.", "Naa nay 10 ka produkto sa imong cart."},
	{"Send cart to see line numbers.", "Ipadala ang cart para makita ang mga numero ng item.", "Ipadala ang cart para makita ang mga numero sa item."},
	{"Send remove followed by one line number.", "Ipadala ang remove, kasunod ang numero ng isang item.", "Ipadala ang remove ug isunod ang numero sa usa ka item."},
	{"Send qty LINE QUANTITY with a quantity from 1 to 10.", "Ipadala ang qty LINE QUANTITY. Pumili ng dami mula 1 hanggang 10.", "Ipadala ang qty LINE QUANTITY. Pagpili og gidaghanon gikan sa 1 hangtod sa 10."},
	{"Send status to review order ", "Ipadala ang status para suriin ang order ", "Ipadala ang status para masusi ang order "},
	{"Ship to", "Ipadala sa", "Ipadala sa"},
	{"Your cart is empty. Choose a product and send add.", "Walang laman ang cart mo. Pumili ng produkto at ipadala ang add.", "Walay sulod ang imong cart. Pagpili og produkto ug ipadala ang add."},
	{"Send addresses or address followed by the complete saved Amazon address, including recipient and unit.", "Ipadala ang addresses o kaya ang address, kasunod ang buong address na naka-save sa Amazon, kasama ang pangalan ng tatanggap at unit.", "Ipadala ang addresses o ang address ug isunod ang kompletong address nga naka-save sa Amazon, apil ang ngalan sa modawat ug ang unit."},
	{"Send checkout for a quote. This changes the shared Amazon cart. No purchase until you confirm.", "Ipadala ang checkout para sa quote. Mababago ang Amazon cart na gamit ng lahat. Walang bibilhin hangga't hindi mo kinukumpirma.", "Ipadala ang checkout para sa quote. Mausab ang Amazon cart nga gigamit sa tanan. Walay paliton hangtod nga mokumpirma ka."},
	{"No previous labels. Send address followed by the full saved Amazon address, including recipient and unit.", "Wala pang dating address. Ipadala ang address, kasunod ang buong address na naka-save sa Amazon, kasama ang pangalan ng tatanggap at unit.", "Wala pay nagamit nga address. Ipadala ang address ug isunod ang kompletong address nga naka-save sa Amazon, apil ang ngalan sa modawat ug ang unit."},
	{"No orders yet.", "Wala pang order.", "Wala pay order."},
	{"\nFor more send %s %d.", "\nPara makita ang iba pa, ipadala ang %s %d.", "\nPara makita ang uban pa, ipadala ang %s %d."},
	{"\nSend address N to reuse a previous label. Check it is still saved on Amazon.", "\nIpadala ang address N para magamit ulit ang dating address. Tiyaking naka-save pa ito sa Amazon.", "\nIpadala ang address N para magamit pag-usab ang kanhing address. Siguroha nga naka-save pa kini sa Amazon."},
	{"\nSend status ID to check an order.", "\nIpadala ang status ID para tingnan ang order.", "\nIpadala ang status ID para tan-awon ang order."},
	{"I couldn't reach Amazon Share. Try again later.", "Hindi ako makakonekta sa Amazon Share. Subukan ulit mamaya.", "Dili ko makakonekta sa Amazon Share. Sulayi pag-usab unya."},
	{"Check your cart, address and customization length. The order was rejected.", "Hindi tinanggap ang order. Tingnan ang cart, address at haba ng text para sa customization.", "Wala dawata ang order. Susiha ang cart, address ug gitas-on sa text para sa customization."},
	{"The order changed. Send orders and check its status before trying again.", "Nagbago ang order. Ipadala ang orders at tingnan ang status bago subukan ulit.", "Nausab ang order. Ipadala ang orders ug susiha ang status sa dili pa mosulay pag-usab."},
	{"Update uncertain. Send status to reload your order.", "Hindi tiyak kung nabago ang order. Ipadala ang status para tingnan ito ulit.", "Dili sigurado kung nausab ang order. Ipadala ang status para tan-awon kini pag-usab."},
	{"Quote request uncertain. Send checkout again to retry this cart safely.", "Hindi tiyak kung natanggap ang hiling na quote. Ipadala ulit ang checkout nang hindi binabago ang cart.", "Dili sigurado kung nadawat ang hangyo para sa quote. Ipadala pag-usab ang checkout nga walay usbon sa cart."},
	{". Send status to check it.", ". Ipadala ang status para tingnan ito.", ". Ipadala ang status para tan-awon kini."},
	{" Automatic updates unavailable.", " Walang awtomatikong update ngayon.", " Walay awtomatikong update karon."},
	{"Send orders to find an order, then status ID.", "Ipadala ang orders para hanapin ang order, saka ang status ID.", "Ipadala ang orders para pangitaon ang order, dayon ang status ID."},
	{"You are editing order ", "Binabago mo ang order ", "Giusab pa nimo ang order "},
	{". Finish checkout or cancel that quote before switching orders.", ". Tapusin ang checkout o ipadala ang cancel para alisin ang quote bago lumipat sa ibang order.", ". Humana ang checkout o ipadala ang cancel para tangtangon ang quote sa dili pa mobalhin sa laing order."},
	{"Order not found. Send orders to see your IDs.", "Hindi makita ang order. Ipadala ang orders para makita ang mga ID mo.", "Wala makit-i ang order. Ipadala ang orders para makita ang imong mga ID."},
	{"Order %s · %s", "Order %s · %s", "Order %s · %s"},
	{"\nShipment %d · %s %s", "\nPakete %d · %s %s", "\nPakete %d · %s %s"},
	{"\nSend status to resume your current quote for %s.", "\nIpadala ang status para bumalik sa quote mo para sa %s.", "\nIpadala ang status para mobalik sa imong quote para sa %s."},
	{"\nAsk the owner to check Amazon. Do not order again until resolved.", "\nIpasuri ang Amazon sa may-ari ng account. Huwag umorder ulit hanggang sa maayos ito.", "\nIpasusi ang Amazon sa tag-iya sa account. Ayaw pag-order pag-usab hangtod masulbad kini."},
	{"\nCheck the shared cart before retrying.", "\nTingnan ang cart na gamit ng lahat bago subukan ulit.", "\nTan-awa ang cart nga gigamit sa tanan sa dili pa mosulay pag-usab."},
	{"\nFinish or cancel your current cart before resuming this order.", "\nTapusin o i-cancel muna ang kasalukuyang cart bago bumalik sa order na ito.", "\nHumana o i-cancel una ang imong cart sa dili pa mobalik niini nga order."},
	{"\nWaiting for Amazon. Send status again later.", "\nHinihintay pa ang Amazon. Ipadala ulit ang status mamaya.", "\nNaghulat pa sa Amazon. Ipadala pag-usab ang status unya."},
	{"Incomplete quote. Check status later.", "Kulang ang quote. Ipadala ang status mamaya.", "Kulang ang quote. Ipadala ang status unya."},
	{"This quote has expired. Send status again for the final order state.", "Nag-expire na ang quote. Ipadala ulit ang status para makita ang huling lagay ng order.", "Nag-expire na ang quote. Ipadala pag-usab ang status para makita ang kataposang kahimtang sa order."},
	{"\nEditing your cart. Send checkout to update the quote or cancel to discard it.", "\nBinabago mo ang cart. Ipadala ang checkout para i-update ang quote o cancel para alisin ito.", "\nGiusab nimo ang cart. Ipadala ang checkout para i-update ang quote o cancel para tangtangon kini."},
	{"\nShip to ", "\nIpadala sa ", "\nIpadala sa "},
	{"\nAssigned card ending in ", "\nCard mo na nagtatapos sa ", "\nImong card nga nagtapos sa "},
	{"\nShipment %d · %s", "\nPakete %d · %s", "\nPakete %d · %s"},
	{"\nSelected %s %s", "\nNapili mo ang %s %s", "\nGipili nimo ang %s %s"},
	{"\nShipping %s · Total CAD %s\nExpires %s\nSend delivery SHIPMENT OPTION, edit or cancel.", "\nBayad sa pagpapadala %s · Kabuuan CAD %s\nMag-e-expire sa %s\nIpadala ang delivery SHIPMENT OPTION, edit o cancel.", "\nBayad sa pagpadala %s · Kinatibuk-an CAD %s\nMo-expire sa %s\nIpadala ang delivery SHIPMENT OPTION, edit o cancel."},
	{"\nTo purchase, send confirm %s", "\nPara bilhin, ipadala ang confirm %s", "\nPara paliton, ipadala ang confirm %s"},
	{"\nPreview only. Purchasing is disabled.", "\nPreview lang ito. Naka-off ang pagbili.", "\nPreview ra ni. Naka-off ang pagpalit."},
	{"Send ", "Ipadala ang ", "Ipadala ang "},
	{" by itself.", " lang.", " lang."},
	{"Local cart cleared. Existing orders are unchanged.", "Inalis ang laman ng cart sa chat. Walang nabago sa mga order mo.", "Gitangtang ang sulod sa cart sa chat. Walay nausab sa imong mga order."},
	{"Send status to review a current quote first.", "Ipadala muna ang status para suriin ang kasalukuyang quote.", "Ipadala una ang status para susihon ang kasamtangang quote."},
	{"Purchasing is disabled.", "Naka-off ang pagbili.", "Naka-off ang pagpalit."},
	{"Incorrect or expired code. Send status to review.", "Mali o nag-expire na ang code. Ipadala ang status para suriin ang quote.", "Sayop o nag-expire na ang code. Ipadala ang status para susihon ang quote."},
	{"Live purchasing unavailable. Send status to review.", "Hindi puwedeng bumili ngayon. Ipadala ang status para suriin ang quote.", "Dili makapalit karon. Ipadala ang status para susihon ang quote."},
	{"Send delivery SHIPMENT OPTION using the numbers shown or delivery default.", "Ipadala ang delivery SHIPMENT OPTION gamit ang mga numerong nakalista o ang delivery default.", "Ipadala ang delivery SHIPMENT OPTION gamit ang mga numero sa lista o ang delivery default."},
	{"Order changed or unavailable. Send status.", "Nagbago o hindi makita ang order. Ipadala ang status.", "Nausab o dili makita ang order. Ipadala ang status."},
	{"Quote changed or expired. Send status.", "Nagbago o nag-expire na ang quote. Ipadala ang status.", "Nausab o nag-expire na ang quote. Ipadala ang status."},
	{"Result uncertain. Send status before trying again. Do not place another order.", "Hindi tiyak ang resulta. Ipadala ang status bago subukan ulit. Huwag gumawa ng panibagong order.", "Dili sigurado ang resulta. Ipadala ang status sa dili pa mosulay pag-usab. Ayaw paghimo og laing order."},
	{"Quote cancelled. An update may still arrive.", "Kinansela ang quote. Posible ka pang makatanggap ng update.", "Gikansela ang quote. Posible pa kang makadawat og update."},
	{"Quote cancelled. No purchase was made.", "Kinansela ang quote. Walang binili.", "Gikansela ang quote. Walay gipalit."},
	{"Automatic updates unavailable. Check status ", "Walang awtomatikong update. Ipadala ang status ", "Walay awtomatikong update. Ipadala ang status "},
	{". Send status ", ". Ipadala ang status ", ". Ipadala ang status "},
	{" to check progress.", " para tingnan ang lagay ng order.", " para makita ang kahimtang sa order."},
	{"quoting", "kinukuha ang quote", "gikuha pa ang quote"},
	{"pending", "naghihintay ng kumpirmasyon", "naghulat sa kumpirmasyon"},
	{"queued", "nakapila", "nakapila"},
	{"placing", "isinusumite ang order", "gipadala pa ang order sa Amazon"},
	{"review", "kailangang suriin", "kinahanglang susihon"},
	{"failed", "hindi natuloy", "wala madayon"},
	{"expired", "nag-expire na", "nag-expire na"},
	{"ordered", "na-order na", "na-order na"},
	{"arriving", "parating na", "paabot na"},
	{"shipped", "naipadala na", "napadala na"},
	{"out for delivery", "papunta na sa iyo", "padulong na nimo"},
	{"delayed", "naantala", "nalangan"},
	{"delivered", "naihatid na", "nahatod na"},
	{"cancelled", "kinansela", "gikansela"},
	{"partially delivered", "may ilan nang naihatid", "naa nay nahatod"},
}
