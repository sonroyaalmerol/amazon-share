package amazon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

const maxCartHTML = 8 << 20

func (s *session) readCartHTML(ctx context.Context) ([]cartRow, error) {
	ctx, cancel := context.WithTimeout(ctx, valueOr(s.browser.limits.step, timeoutFor("cartSnapshot")))
	defer cancel()
	page := s.page.Context(ctx)
	response, err := (proto.NetworkLoadNetworkResource{
		FrameID: page.FrameID,
		URL:     s.browser.origin + cartPath,
		Options: &proto.NetworkLoadNetworkResourceOptions{DisableCache: true, IncludeCredentials: true},
	}).Call(page)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || response.Resource == nil || response.Resource.Stream == "" {
		return nil, errors.New("cart request failed")
	}
	resource := response.Resource
	stream := rod.NewStreamReader(page, resource.Stream)
	defer func() {
		closeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = (proto.IOClose{Handle: resource.Stream}).Call(page.Context(closeCtx))
	}()
	if !resource.Success || resource.HTTPStatusCode == nil || *resource.HTTPStatusCode != 200 {
		return nil, errors.New("cart unavailable")
	}
	rows, err := parseCartHTML(stream)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return rows, err
}

func parseCartHTML(body io.Reader) ([]cartRow, error) {
	limit := &io.LimitedReader{R: body, N: maxCartHTML + 1}
	doc, err := goquery.NewDocumentFromReader(limit)
	if err != nil || limit.N <= 0 {
		return nil, fmt.Errorf("%w: incomplete cart", errVerification)
	}
	root := doc.Find("#sc-active-cart")
	remaining, err := strconv.Atoi(root.AttrOr("data-cart-total-item-count", ""))
	if !catalogVisible(root) || err != nil || remaining < 0 {
		return nil, fmt.Errorf("%w: missing cart count", errVerification)
	}
	var rows []cartRow
	seen := map[string]bool{}
	for _, node := range root.Find(".sc-list-item[data-asin]").EachIter() {
		if node.AttrOr("data-removed", "") == "true" {
			continue
		}
		id := node.AttrOr("data-itemid", "")
		asin := node.AttrOr("data-asin", "")
		qty, err := strconv.Atoi(node.AttrOr("data-quantity", ""))
		selected := node.AttrOr("data-isselected", "")
		if !catalogVisible(node) || id == "" || seen[id] || strings.TrimSpace(asin) == "" || err != nil || qty <= 0 || qty > remaining || (selected != "0" && selected != "1") {
			return nil, fmt.Errorf("%w: ambiguous cart row", errVerification)
		}
		seen[id] = true
		remaining -= qty
		rows = append(rows, cartRow{ID: id, ASIN: asin, Quantity: qty, Ticked: selected == "1"})
	}
	if remaining != 0 {
		return nil, fmt.Errorf("%w: cart quantity mismatch", errVerification)
	}
	return rows, nil
}
