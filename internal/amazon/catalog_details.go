package amazon

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

var (
	imageSize     = regexp.MustCompile(`\._[^/]*_(\.\w+)$`)
	catalogAmount = regexp.MustCompile(`^(?:CA|CDN\s*)?\$\s*(\d{1,9}|\d{1,3}(?:,\d{3}){1,2})\.(\d{2})$`)
	starLabel     = regexp.MustCompile(`(?i)^([0-5](?:\.\d+)?) out of 5 stars$`)
	reviewLabel   = regexp.MustCompile(`(?i)^\(?([\d,]+)\)?(?: (?:global )?ratings?)?$`)
)

func catalogText(s *goquery.Selection) string {
	return strings.Join(strings.Fields(s.Text()), " ")
}

func catalogPhoto(src string) string {
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "m.media-amazon.com" && u.Host != "images-na.ssl-images-amazon.com") || !strings.HasPrefix(u.EscapedPath(), "/images/I/") {
		return ""
	}
	return "https://" + u.Host + imageSize.ReplaceAllString(u.EscapedPath(), "$1")
}

func catalogImages(doc *goquery.Document, p *Product) {
	for _, img := range doc.Find("#landingImage, #imgBlkFront, #altImages .imageThumbnail img").EachIter() {
		for _, key := range []string{"data-old-hires", "src"} {
			if src := catalogPhoto(img.AttrOr(key, "")); src != "" {
				if !slices.Contains(p.Images, src) {
					p.Images = append(p.Images, src)
				}
				break
			}
		}
	}
	if len(p.Variants) == 0 {
		return
	}
	swatches := make(map[string]string)
	for _, img := range doc.Find("img.swatch-image[alt], [id^=variation_] li img[alt]").EachIter() {
		label := strings.TrimSpace(img.AttrOr("alt", ""))
		if src := catalogPhoto(img.AttrOr("src", "")); src != "" && swatches[label] == "" {
			swatches[label] = src
		}
	}
	p.VariantImages = make(map[string]string)
	for id, values := range p.Variants {
		for _, value := range values {
			if src := swatches[value]; src != "" {
				if prev := p.VariantImages[id]; prev != "" && prev != src {
					delete(p.VariantImages, id)
					break
				}
				p.VariantImages[id] = src
			}
		}
	}
}

func enrichCatalog(doc *goquery.Document, p *Product) {
	catalogImages(doc, p)
	read := func(selector string) string { return catalogText(doc.Find(selector).First()) }
	labels := func(nodes *goquery.Selection) []string {
		var result []string
		for _, s := range nodes.EachIter() {
			if label := catalogText(s); label != "" && catalogVisible(s) && !slices.Contains(result, label) {
				result = append(result, label)
			}
		}
		return result
	}
	p.Byline = read("#bylineInfo")
	p.Categories = labels(doc.Find("#wayfinding-breadcrumbs_feature_div a"))
	p.Features = labels(doc.Find("#feature-bullets li .a-list-item"))
	p.Description = read("#productDescription")
	p.Specifications = make(map[string]string)
	for _, row := range doc.Find("#productOverview_feature_div tr, #productDetails_techSpec_section_1 tr, #productDetails_detailBullets_sections1 tr").EachIter() {
		cells := row.ChildrenFiltered("td, th")
		if cells.Length() != 2 || cells.Last().Find("#averageCustomerReviews").Length() != 0 {
			continue
		}
		if key, value := catalogText(cells.First()), catalogText(cells.Last()); key != "" && value != "" {
			p.Specifications[key] = value
		}
	}
	stars := read("#acrPopover .a-icon-alt")
	if stars == "" {
		stars = doc.Find("#acrPopover").AttrOr("title", "")
	}
	if m := starLabel.FindStringSubmatch(stars); m != nil {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && n <= 5 {
			p.Rating = n
		}
	}
	if m := reviewLabel.FindStringSubmatch(read("#acrCustomerReviewText")); m != nil {
		if n, err := strconv.Atoi(strings.ReplaceAll(m[1], ",", "")); err == nil {
			p.RatingCount = n
		}
	}
	core := doc.Find("#corePriceDisplay_desktop_feature_div, #corePrice_feature_div")
	prices := core.Find(".priceToPay .a-offscreen, .apexPriceToPay .a-offscreen, .apex-pricetopay-value .a-offscreen").AddSelection(doc.Find("#priceblock_ourprice, #priceblock_dealprice"))
	p.Price = strings.Join(labels(prices), " / ")
	if m := catalogAmount.FindStringSubmatch(p.Price); m != nil {
		if n, err := strconv.Atoi(strings.ReplaceAll(m[1], ",", "") + m[2]); err == nil {
			p.PriceCents = &n
		}
	}
	p.ListPrice = catalogText(core.Find(".basisPrice .a-offscreen").First())
	p.Availability, _, _ = strings.Cut(read("#availability"), "{")
	p.Availability = strings.TrimSpace(p.Availability)
	p.Seller = read("#sellerProfileTriggerId")
	if p.Seller == "" {
		p.Seller = read("#merchantInfoFeature_feature_div .offer-display-feature-text-message")
	}
	p.ShipsFrom = read("#fulfillerInfoFeature_feature_div .offer-display-feature-text-message")
	p.Delivery = read("#mir-layout-DELIVERY_BLOCK-slot-PRIMARY_DELIVERY_MESSAGE_LARGE")
	p.Returns = read("#returnsInfoFeature_feature_div .offer-display-feature-text-message")
}
