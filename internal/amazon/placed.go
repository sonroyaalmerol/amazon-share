package amazon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"
)

var errPlacedUnidentified = errors.New("Amazon accepted the purchase, but its order number was not identified")

// historyTimeout keeps an unreadable order history from using up the time a purchase needs.
const historyTimeout = 10 * time.Second

// listedOrder is one entry of the order history.
type listedOrder struct {
	ID    string   `json:"id"`
	ASINs []string `json:"asins"`
}

func (s *session) listOrders(ctx context.Context) ([]listedOrder, error) {
	ctx, cancel := context.WithTimeout(ctx, valueOr(s.browser.limits.history, historyTimeout))
	defer cancel()
	p, err := s.browser.openTab(ctx, s.browser.origin+"/gp/your-account/order-history")
	if err != nil {
		return nil, err
	}
	tab := *s
	tab.page = p
	defer tab.close()
	value, err := tab.step("orderList")
	if err != nil {
		return nil, err
	}
	var orders []listedOrder
	if err := json.Unmarshal([]byte(value), &orders); err != nil {
		return nil, fmt.Errorf("%w: order history", errVerification)
	}
	return orders, nil
}

// rememberOrders notes the orders that exist before a purchase. Without that
// list a purchase still runs, but one without a visible number needs review.
func (s *session) rememberOrders(ctx context.Context) {
	orders, err := s.listOrders(ctx)
	if err != nil {
		log.Printf("Order history not read before the purchase: %v", err)
		return
	}
	s.earlier = map[string]bool{}
	for _, o := range orders {
		s.earlier[o.ID] = true
	}
}

// findPlaced identifies an accepted purchase in the order history, because the
// confirmation page does not show its number. It never submits anything.
func (s *session) findPlaced(ctx context.Context) (string, error) {
	if s.earlier == nil {
		return "", errPlacedUnidentified
	}
	for _, wait := range []time.Duration{0, 2 * time.Second, 5 * time.Second, 10 * time.Second} {
		select {
		case <-ctx.Done():
			return "", errors.Join(errPlacedUnidentified, ctx.Err())
		case <-time.After(wait):
		}
		orders, err := s.listOrders(ctx)
		if err != nil {
			log.Printf("Order history not read after the purchase: %v", err)
			continue
		}
		id, err := newOrder(orders, s.earlier, s.lines)
		if id != "" || err != nil {
			return id, err
		}
	}
	return "", errPlacedUnidentified
}

// newOrder returns the only order that is new and holds exactly the purchased
// products. Several new orders with these products need a person to check.
func newOrder(orders []listedOrder, earlier map[string]bool, lines []Line) (string, error) {
	want := map[string]bool{}
	for _, line := range lines {
		want[line.ASIN] = true
	}
	found := ""
	for _, o := range orders {
		if earlier[o.ID] || !slices.ContainsFunc(o.ASINs, func(asin string) bool { return want[asin] }) {
			continue
		}
		have := map[string]bool{}
		for _, asin := range o.ASINs {
			have[asin] = true
		}
		if found != "" || !orderID.MatchString(o.ID) || !maps.Equal(have, want) {
			return "", errPlacedUnidentified
		}
		found = o.ID
	}
	return found, nil
}
