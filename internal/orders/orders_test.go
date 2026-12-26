package orders

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
	bolt "go.etcd.io/bbolt"
)

var family = []Member{
	{Card: "Visa ending in 1234", Token: strings.Repeat("a", 32)},
	{Card: "Visa ending in 5678", Token: strings.Repeat("b", 32)},
	{Card: "Visa ending in 9012", Token: strings.Repeat("c", 32)},
}

var (
	expectedLine  = amazon.Line{Item: amazon.Item{ASIN: "B012345678"}, Quantity: 1}
	expectedPair  = amazon.Pair{Address: address, Card: family[0].Card}
	expectedQuote = amazon.Quote{
		TotalCents:    1210,
		ShippingCents: 699,
		Shipments: []amazon.Shipment{{
			ASINs:    []string{"B012345678"},
			Options:  []amazon.Option{{Label: "Tomorrow", PriceCents: 0}, {Label: "Monday", PriceCents: 599}},
			Selected: amazon.Option{Label: "Tomorrow", PriceCents: 0},
		}},
	}
)

const (
	address   = "111 First St Toronto ON A1A 1A1"
	newOrder  = `{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `"}`
	apiOrders = "/v1/orders"
	amazonID  = "111-1234567-1234567"
)

func sameQuote(got, want amazon.Quote) bool {
	if got.TotalCents != want.TotalCents || got.ShippingCents != want.ShippingCents || len(got.Shipments) != len(want.Shipments) {
		return false
	}
	for i := range got.Shipments {
		g, w := got.Shipments[i], want.Shipments[i]
		if !slices.Equal(g.ASINs, w.ASINs) || !slices.Equal(g.Options, w.Options) || g.Selected != w.Selected {
			return false
		}
	}
	return true
}

type shop struct {
	places    int
	quotes    int
	timing    string
	status    string
	fail      bool
	mismatch  bool
	quoteErr  bool
	slow      int
	resolved  string
	noAddress bool
	quoteHang bool
	delivery  []amazon.Choice
}

func sameChoices(got, want []amazon.Choice) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !slices.Equal(got[i].ASINs, want[i].ASINs) || got[i].Option != want[i].Option {
			return false
		}
	}
	return true
}

func (s *shop) Quote(ctx context.Context, p amazon.Pair, lines []amazon.Line, choices []amazon.Choice) (amazon.Quote, error) {
	if p != expectedPair || len(lines) != 1 || !lines[0].Item.Equal(expectedLine.Item) || lines[0].Quantity != expectedLine.Quantity || !sameChoices(choices, s.delivery) {
		panic("wrong quote")
	}
	s.quotes++
	if s.quoteHang {
		<-ctx.Done()
		return amazon.Quote{}, ctx.Err()
	}
	if s.quotes <= s.slow {
		return amazon.Quote{}, amazon.ErrPageStuck
	}
	if s.noAddress {
		return amazon.Quote{}, &amazon.AddressError{Matches: []string{"Pat 1 Main", "Lee 1 Main"}, Saved: 5}
	}
	if s.quoteErr {
		return amazon.Quote{}, errors.New("secret")
	}
	if err := expectedQuote.Match(choices); err != nil {
		return amazon.Quote{}, err
	}
	quote := expectedQuote
	quote.Address = s.resolved
	return quote, nil
}

func (s *shop) Place(_ context.Context, p amazon.Pair, lines []amazon.Line, confirmed amazon.Quote) (string, error) {
	if p != expectedPair || len(lines) != 1 || !lines[0].Item.Equal(expectedLine.Item) || lines[0].Quantity != expectedLine.Quantity || !sameQuote(confirmed, expectedQuote) {
		panic("wrong checkout")
	}
	s.places++
	if s.fail {
		return "", errors.New("secret")
	}
	return amazonID, nil
}
func (s *shop) Track(_ context.Context, p amazon.Pair, id string) (amazon.Tracking, error) {
	if s.mismatch || p != expectedPair || id != amazonID {
		return nil, errors.New("secret")
	}
	return amazon.Tracking{{Status: s.status, Timing: s.timing}}, nil
}

func start(t *testing.T, path string, members []Member, store *shop, live bool) *Server {
	t.Helper()
	srv, err := Open(path, members, store, live)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
	})
	return srv
}
func request(t *testing.T, s *Server, member Member, method, path, key, body string, want int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+member.Token)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	got := w.Body.String()
	if w.Code != want || strings.Contains(got, amazonID) || strings.Contains(got, "secret") || strings.Contains(got, "Visa") {
		t.Errorf("%s %s got %d %s want %d", method, path, w.Code, got, want)
	}
	return got
}
func parse[T any](t *testing.T, body string) T {
	t.Helper()
	var result T
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func create(t *testing.T, s *Server, key string) string {
	t.Helper()
	return parse[order](t, request(t, s, family[0], "POST", apiOrders, key, newOrder, 201)).ID
}

func (s *Server) process(ctx context.Context, poll bool) error {
	_, err := s.processOrders(ctx, poll)
	return err
}

func quoted(t *testing.T, s *Server, id string) string {
	t.Helper()
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Status != pending || o.Quote == nil || o.Quote.ID == "" {
		t.Fatalf("order %s status %q with quote %+v after quoting, want pending with a quote id", id, o.Status, o.Quote)
	}
	return o.Quote.ID
}

func confirm(t *testing.T, s *Server, member Member, id, quoteID string, want int) string {
	t.Helper()
	return request(t, s, member, "POST", apiOrders+"/"+id+"/confirm", "", `{"quote":"`+quoteID+`"}`, want)
}

func TestCardScope(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family, &shop{}, true)
	id := create(t, s, "k")
	for _, path := range []string{apiOrders, "/v1/events"} {
		body := request(t, s, family[0], "GET", path, "", "", 200)
		if !strings.Contains(body, id) || !strings.Contains(body, address) {
			t.Fatalf("owner %s response lacks order %s at %q", path, id, address)
		}
	}
	for _, m := range family[1:] {
		request(t, s, m, "GET", apiOrders+"/"+id, "", "", 404)
		request(t, s, m, "POST", apiOrders+"/"+id+"/confirm", "", `{"quote":"x"}`, 404)
		request(t, s, m, "POST", apiOrders+"/"+id+"/delivery", "", `{"delivery":[]}`, 404)
		for _, path := range []string{apiOrders, "/v1/events"} {
			body := request(t, s, m, "GET", path, "", "", 200)
			if strings.Contains(body, id) || strings.Contains(body, address) {
				t.Fatal("order leaked")
			}
		}
		if strings.Contains(request(t, s, m, "POST", apiOrders, "k", newOrder, 201), id) {
			t.Fatal("key leaked")
		}
	}
	request(t, s, Member{}, "GET", apiOrders, "", "", 401)
	for _, body := range []string{newOrder + "{}", `{"max_cents":500,` + newOrder[1:], strings.Replace(newOrder, "B012345678", "bad", 1), `{"card":"other",` + newOrder[1:]} {
		request(t, s, family[0], "POST", apiOrders, "x", body, 400)
	}
	for _, body := range []string{
		`{"asin":"B012345678","address":"` + address + `"}`,
		`{"items":[{"asin":"B012345678","quantity":0}],"address":"` + address + `"}`,
		`{"items":[{"asin":"B012345678","quantity":11}],"address":"` + address + `"}`,
		`{"items":[{"asin":"B012345678"}],"address":"` + address + `"}`,
		`{"items":[],"address":"` + address + `"}`,
		`{"items":[{"asin":"B012345678","quantity":1},{"asin":"B012345678","quantity":2}],"address":"` + address + `"}`,
	} {
		request(t, s, family[0], "POST", apiOrders, "x", body, 400)
	}
	request(t, s, family[0], "POST", apiOrders, "", newOrder, 400)
}

func TestOrderRejectsInvalidAddress(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	for _, body := range []string{
		`{"items":[{"asin":"B012345678","quantity":1}]}`,
		`{"items":[{"asin":"B012345678","quantity":1}],"address":"  \t "}`,
		`{"items":[{"asin":"B012345678","quantity":1}],"address":"` + strings.Repeat("a", maxAddressBytes+1) + `"}`,
	} {
		if got := request(t, s, family[0], "POST", apiOrders, "max", body, 400); got == "" {
			t.Fatal("missing error body")
		}
	}
	request(t, s, family[0], "POST", apiOrders, "max", `{"items":[{"asin":"B012345678","quantity":1}],"address":"`+strings.Repeat("a", maxAddressBytes)+`"}`, 201)
}

func TestOrderRejectsTooManyLines(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	items := make([]string, amazon.MaxLines+1)
	for i := range items {
		items[i] = fmt.Sprintf(`{"asin":"B0123456%02d","quantity":1}`, i)
	}
	body := `{"items":[` + strings.Join(items, ",") + `],"address":"` + address + `"}`
	request(t, s, family[0], "POST", apiOrders, "max", body, 400)
}

func TestOrderAcceptsTenLines(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	items := make([]string, 10)
	for i := range items {
		items[i] = fmt.Sprintf(`{"asin":"B0123456%02d","quantity":1}`, i)
	}
	body := `{"items":[` + strings.Join(items, ",") + `],"address":"` + address + `"}`
	request(t, s, family[0], "POST", apiOrders, "max", body, 201)
}

func TestOrderAcceptsQuantityTen(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	body := `{"items":[{"asin":"B012345678","quantity":10}],"address":"` + address + `"}`
	request(t, s, family[0], "POST", apiOrders, "max", body, 201)
}

func TestOrderKeyRejectsReorderedLines(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	twoLines := `{"items":[{"asin":"B012345678","quantity":1},{"asin":"B012345679","quantity":2}],"address":"` + address + `"}`
	id := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", twoLines, 201)).ID
	replayed := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", twoLines, 200))
	if replayed.ID != id {
		t.Fatalf("want the two-line order replayed unchanged as %s, got %s", id, replayed.ID)
	}
	swapped := `{"items":[{"asin":"B012345679","quantity":2},{"asin":"B012345678","quantity":1}],"address":"` + address + `"}`
	request(t, s, family[0], "POST", apiOrders, "k", swapped, 409)
}

func TestOrderKeyRejectsOtherLines(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	create(t, s, "k")
	for _, body := range []string{
		strings.Replace(newOrder, `"quantity":1`, `"quantity":2`, 1),
		`{"items":[{"asin":"B012345678","quantity":1},{"asin":"B012345679","quantity":1}],"address":"` + address + `"}`,
	} {
		request(t, s, family[0], "POST", apiOrders, "k", body, 409)
	}
}

func TestOrderKeyRejectsOtherAddress(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	create(t, s, "k")
	request(t, s, family[0], "POST", apiOrders, "k", strings.Replace(newOrder, address, "222 Second St Toronto ON A1A 1A1", 1), 409)
}

func TestOrderKeyReplaysWhitespaceVariant(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	id := create(t, s, "k")
	replayed := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", strings.Replace(newOrder, address, `  111 First  St Toronto ON\tA1A 1A1 `, 1), 200))
	if replayed.ID != id || replayed.Address != address {
		t.Fatalf("replayed order %s with address %q, want %s at %q", replayed.ID, replayed.Address, id, address)
	}
}

func TestConcurrentConfirmationAndTracking(t *testing.T) {
	store := &shop{status: "delayed"}
	s := start(t, filepath.Join(t.TempDir(), "db"), family, store, true)
	id := create(t, s, "k")
	path := apiOrders + "/" + id
	if got := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", newOrder, 200)); got.ID != id {
		t.Fatal("duplicate")
	}
	request(t, s, family[0], "POST", apiOrders, "k", strings.Replace(newOrder, "B012345678", "B012345679", 1), 409)
	quoteID := quoted(t, s, id)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", path+"/confirm", strings.NewReader(`{"quote":"`+quoteID+`"}`))
			r.Header.Set("Authorization", "Bearer "+family[0].Token)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != 200 && w.Code != 202 {
				t.Error(w.Code)
			}
		})
	}
	wg.Wait()
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	store.status = "shipped"
	for range 3 {
		if err := s.process(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	if store.places != 1 {
		t.Fatal(store.places)
	}
	store.timing = "tomorrow"
	store.status = "arriving"
	if err := s.process(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", path, "", "", 200)); got.Status != "shipped" || len(got.Tracking) != 1 || got.Tracking[0].Timing != "tomorrow" {
		t.Fatal(got)
	}
	events := parse[struct{ Events []event }](t, request(t, s, family[0], "GET", "/v1/events?after=3", "", "", 200)).Events
	if len(events) != 4 || events[0].Cursor != 4 || events[1].Order.Status != "delayed" || events[2].Order.Status != "shipped" || events[3].Order.Status != "shipped" || events[3].Order.Tracking[0].Status != "arriving" {
		t.Fatal(events)
	}
}

func TestConfirmAtQuoteDeadlineExpiresOrder(t *testing.T) {
	base := time.Now()
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, true)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	quoteAt := base.Add(10 * time.Minute)
	s.now = func() time.Time { return quoteAt }
	quoteID := quoted(t, s, id)
	s.now = func() time.Time { return quoteAt.Add(lifetime) }
	confirm(t, s, family[0], id, quoteID, 409)
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired {
		t.Fatalf("want the order expired after confirming at its quote deadline, got %q", got.Status)
	}
	events := parse[struct{ Events []event }](t, request(t, s, family[0], "GET", "/v1/events?after=2", "", "", 200)).Events
	if len(events) != 1 || events[0].Cursor != 3 || events[0].Order.Status != expired {
		t.Fatalf("want one expired event at cursor 3, got %+v", events)
	}
}

func TestQuotingExpiresAtUpdatePlusLifetime(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset time.Duration
		want   string
		quotes int
	}{
		{"just before the quoting deadline quotes", lifetime - time.Second, pending, 1},
		{"at the quoting deadline expires without quoting", lifetime, expired, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := time.Now()
			updated := base.Add(5 * time.Minute)
			store := &shop{}
			s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
			s.now = func() time.Time { return base }
			id := create(t, s, "k")
			key := s.accounts[sha256.Sum256([]byte(family[0].Token))].key
			if err := s.db.Update(func(tx *bolt.Tx) error {
				b := tx.Bucket(key)
				rec, err := get(b, id)
				if err != nil {
					return err
				}
				rec.Order.Updated = updated
				body, err := json.Marshal(rec)
				if err != nil {
					return err
				}
				return b.Bucket(records).Put([]byte(id), body)
			}); err != nil {
				t.Fatal(err)
			}
			s.now = func() time.Time { return updated.Add(tc.offset) }
			if err := s.process(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != tc.want {
				t.Fatalf("want the quoting order %q at update + %v, got %q", tc.want, tc.offset, got.Status)
			}
			if store.quotes != tc.quotes {
				t.Fatalf("want %d quote calls at update + %v, got %d", tc.quotes, tc.offset, store.quotes)
			}
		})
	}
}

func TestOrderStoresDeliveryAndReplaysIgnoringDelivery(t *testing.T) {
	choice := amazon.Choice{ASINs: []string{"B012345678"}, Option: amazon.Option{Label: "Monday", PriceCents: 599}}
	store := &shop{delivery: []amazon.Choice{choice}}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
	body := `{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `","delivery":[{"asins":["B012345678"],"label":"Monday","price_cents":599}]}`
	created := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", body, 201))
	if len(created.Delivery) != 1 || !sameChoices(created.Delivery, []amazon.Choice{choice}) {
		t.Fatalf("want the created order to store the delivery choice Monday for B012345678, got %+v", created.Delivery)
	}
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if store.quotes != 1 {
		t.Fatalf("want the stored delivery choice forwarded to Quote once, got %d quote calls", store.quotes)
	}
	other := `{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `","delivery":[{"asins":["B012345678"],"label":"Fastest","price_cents":0}]}`
	replayed := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", other, 200))
	if replayed.ID != created.ID || !sameChoices(replayed.Delivery, []amazon.Choice{choice}) {
		t.Fatalf("want the existing order %s replayed with its stored delivery kept, got %s with %+v", created.ID, replayed.ID, replayed.Delivery)
	}
	for _, bad := range []string{
		`{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `","delivery":[{"asins":["B012345679"],"label":"Monday","price_cents":599}]}`,
		`{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `","delivery":[{"asins":["B012345678"],"label":"Monday","price_cents":-1}]}`,
		`{"items":[{"asin":"B012345678","quantity":1}],"address":"` + address + `","delivery":[{"asins":["B012345678"],"label":"","price_cents":0}]}`,
	} {
		request(t, s, family[0], "POST", apiOrders, "bad", bad, 400)
	}
}

func delivery(t *testing.T, s *Server, member Member, id, body string, want int) string {
	t.Helper()
	return request(t, s, member, "POST", apiOrders+"/"+id+"/delivery", "", body, want)
}

const mondayDelivery = `{"delivery":[{"asins":["B012345678"],"label":"Monday","price_cents":599}]}`

func TestDeliveryRequotesAndRejectsOldQuoteID(t *testing.T) {
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	id := create(t, s, "k")
	<-s.wake
	oldQuote := quoted(t, s, id)
	store.delivery = []amazon.Choice{{ASINs: []string{"B012345678"}, Option: amazon.Option{Label: "Monday", PriceCents: 599}}}
	got := parse[order](t, delivery(t, s, family[0], id, mondayDelivery, 202))
	if got.Status != quoting || got.Quote != nil || !sameChoices(got.Delivery, store.delivery) {
		t.Fatalf("want the order quoting without a quote and holding the Monday choice, got status %q quote %+v delivery %+v", got.Status, got.Quote, got.Delivery)
	}
	<-s.wake
	newQuote := quoted(t, s, id)
	if newQuote == oldQuote {
		t.Fatalf("want a new quote id after changing delivery, got %s again", newQuote)
	}
	confirm(t, s, family[0], id, oldQuote, 409)
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != pending || store.quotes != 2 {
		t.Fatalf("want the order pending after rejecting the old quote id with %d quotes, got status %q", store.quotes, got.Status)
	}
}

func TestDeliveryRejectsQuotingOrder(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	id := create(t, s, "k")
	<-s.wake
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != quoting {
		t.Fatalf("want the order quoting before the delivery call, got %q", got.Status)
	}
	delivery(t, s, family[0], id, mondayDelivery, 409)
}

func TestDeliveryRejectsQueuedOrder(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, true)
	id := create(t, s, "k")
	confirm(t, s, family[0], id, quoted(t, s, id), 202)
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != queued {
		t.Fatalf("want the order queued before the delivery call, got %q", got.Status)
	}
	delivery(t, s, family[0], id, mondayDelivery, 409)
}

func TestDeliveryExpiresStalePendingOrder(t *testing.T) {
	base := time.Now()
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	<-s.wake
	quoted(t, s, id)
	s.now = func() time.Time { return base.Add(2 * lifetime) }
	delivery(t, s, family[0], id, mondayDelivery, 409)
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired || store.quotes != 1 {
		t.Fatalf("want a delivery call after the quote deadline to expire the order without a new quote, got status %q with %d quotes", got.Status, store.quotes)
	}
}

func TestDeliveryRejectsExpiredOrder(t *testing.T) {
	base := time.Now()
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	<-s.wake
	quoted(t, s, id)
	s.now = func() time.Time { return base.Add(2 * lifetime) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired {
		t.Fatalf("want the order expired before the delivery call, got %q", got.Status)
	}
	delivery(t, s, family[0], id, mondayDelivery, 409)
}

func TestDeliveryRejectsBadBody(t *testing.T) {
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
	id := create(t, s, "k")
	<-s.wake
	quoteID := quoted(t, s, id)
	for _, body := range []string{
		"",
		`{}`,
		`null`,
		`{"delivery":null}`,
		`{"delivery":[{"asins":["B012345678"],"label":"Monday","price_cents":599}],"extra":1}`,
		`{"delivery":[{"asins":["B012345679"],"label":"Monday","price_cents":599}]}`,
		`{"delivery":[{"asins":["B012345678"],"label":"","price_cents":0}]}`,
	} {
		delivery(t, s, family[0], id, body, 400)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != pending || got.Quote == nil || got.Quote.ID != quoteID {
		t.Fatalf("want the order still pending with quote %s after a rejected delivery body, got status %q quote %+v", quoteID, got.Status, got.Quote)
	}
}

func TestDeliveryEmptyListClearsChoicesAndRequotes(t *testing.T) {
	store := &shop{delivery: []amazon.Choice{{ASINs: []string{"B012345678"}, Option: amazon.Option{Label: "Monday", PriceCents: 599}}}}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
	id := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", `{"items":[{"asin":"B012345678","quantity":1}],"address":"`+address+`",`+mondayDelivery[1:], 201)).ID
	<-s.wake
	oldQuote := quoted(t, s, id)
	store.delivery = nil
	got := parse[order](t, delivery(t, s, family[0], id, `{"delivery":[]}`, 202))
	if got.Status != quoting || len(got.Delivery) != 0 || got.Quote != nil {
		t.Fatalf("want an explicit empty delivery list to clear the choices and start a requote, got status %q delivery %+v quote %+v", got.Status, got.Delivery, got.Quote)
	}
	<-s.wake
	newQuote := quoted(t, s, id)
	if newQuote == oldQuote {
		t.Fatalf("want a new quote id after clearing delivery choices, got %s again", newQuote)
	}
}

func TestDeliveryRejectsUnavailableChoicesWithoutLosingQuote(t *testing.T) {
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
	id := create(t, s, "k")
	quoteID := quoted(t, s, id)
	delivery(t, s, family[0], id, `{"quote":"stale",`+mondayDelivery[1:], 409)
	delivery(t, s, family[0], id, strings.Replace(mondayDelivery, "Monday", "Fastest", 1), 400)
	delivery(t, s, family[0], id, strings.Replace(mondayDelivery, "599", "0", 1), 400)
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Status != pending || o.Quote == nil || o.Quote.ID != quoteID {
		t.Fatal(o)
	}
}

func TestSelectionReplacesPendingLinesAndPreservesCreationKey(t *testing.T) {
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family, store, true)
	id := create(t, s, "edit")
	path := apiOrders + "/" + id + "/selection"
	quoteID := quoted(t, s, id)
	body := `{"quote":"` + quoteID + `","items":[{"asin":"B012345679","quantity":2,"variant":{"size":"L"},"accept_customization_terms":true,"customization":{"Name":"Pat"}}],"address":" New   Place "}`
	request(t, s, family[1], "POST", path, "", body, 404)
	request(t, s, family[0], "POST", path, "", strings.Replace(body, quoteID, "old", 1), 409)
	request(t, s, family[0], "POST", path, "", strings.Replace(body, "true", "false", 1), 400)
	o := parse[order](t, request(t, s, family[0], "POST", path, "", body, 202))
	if o.Status != quoting || o.Quote != nil || o.Address != "New Place" || len(o.Items) != 1 || o.Items[0].Quantity != 2 || o.Items[0].Variant["size"] != "L" || o.Items[0].Customization["Name"] != "Pat" {
		t.Fatal(o)
	}
	request(t, s, family[0], "POST", path, "", body, 409)
	replay := parse[order](t, request(t, s, family[0], "POST", apiOrders, "edit", newOrder, 200))
	if replay.ID != id || replay.Address != o.Address {
		t.Fatal(replay)
	}
	request(t, s, family[0], "POST", apiOrders, "edit", strings.Replace(newOrder, address, "New Place", 1), 409)
	s.shop = revisedShop{store}
	next := quoted(t, s, id)
	if next == quoteID {
		t.Fatal("quote reused")
	}
	confirm(t, s, family[0], id, quoteID, 409)
	events := parse[struct{ Events []event }](t, request(t, s, family[0], "GET", "/v1/events?after=3", "", "", 200)).Events
	if len(events) != 1 || events[0].Order.Quote.ID != next || events[0].Order.Quote.Items[0].Title != "Hat" || *events[0].Order.Quote.Breakdown[0].AmountCents != 1500 {
		t.Fatal(events)
	}
}

func TestQuoteThenConfirm(t *testing.T) {
	store := &shop{status: ordered}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	id := create(t, s, "k")
	<-s.wake
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != quoting || got.Quote != nil {
		t.Fatalf("want a new order quoting without a quote before the worker runs, got status %q quote %+v", got.Status, got.Quote)
	}
	quoteID := quoted(t, s, id)
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Quote.ID != quoteID || !sameQuote(o.Quote.Quote, expectedQuote) || o.Quote.ExpiresAt.IsZero() {
		t.Fatalf("want a stored quote with id, expiry, total and shipments, got %+v", o.Quote)
	}
	confirm(t, s, family[0], id, quoteID, 202)
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != ordered || store.places != 1 {
		t.Fatalf("want the confirmed order ordered once, got status %q with %d placements", got.Status, store.places)
	}
}

func TestQuoteResponseCarriesShippingCents(t *testing.T) {
	store := &shop{status: ordered}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	id := create(t, s, "k")
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	body := request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)
	var raw struct {
		Quote struct {
			TotalCents    int `json:"total_cents"`
			ShippingCents int `json:"shipping_cents"`
		} `json:"quote"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Quote.TotalCents != expectedQuote.TotalCents || raw.Quote.ShippingCents != expectedQuote.ShippingCents {
		t.Fatalf("want quote JSON total %d and shipping_cents %d from the browser quote, got %d and %d", expectedQuote.TotalCents, expectedQuote.ShippingCents, raw.Quote.TotalCents, raw.Quote.ShippingCents)
	}
}

func TestConfirmRequiresCurrentQuote(t *testing.T) {
	store := &shop{status: ordered}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	id := create(t, s, "k")
	quoteID := quoted(t, s, id)
	for _, body := range []string{"", `{"quote":123}`, `{"quote":"` + quoteID + `","extra":1}`} {
		request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", body, 400)
	}
	for _, body := range []string{"{}", `{"quote":""}`} {
		request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", body, 409)
	}
	confirm(t, s, family[0], id, "wrong", 409)
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != pending {
		t.Fatalf("want the order still pending after a missing or wrong quote id, got %q", got.Status)
	}
	confirm(t, s, family[0], id, quoteID, 202)
	if got := parse[order](t, confirm(t, s, family[0], id, quoteID, 200)); got.Status != queued {
		t.Fatalf("want a replay after confirmation to return the queued record, got %q", got.Status)
	}
	if got := parse[order](t, request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", `{}`, 200)); got.Status != queued {
		t.Fatalf("want a replay without a quote id to return the queued record, got %q", got.Status)
	}
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, confirm(t, s, family[0], id, quoteID, 200)); got.Status != ordered || store.places != 1 {
		t.Fatalf("want a later confirm to return the ordered record once, got %q with %d placements", got.Status, store.places)
	}
	if got := parse[order](t, request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", `{}`, 200)); got.Status != ordered || store.places != 1 {
		t.Fatalf("want a replay without a quote id on an ordered order to return the record, got %q with %d placements", got.Status, store.places)
	}
}

func TestQuoteReplacesLooseAddress(t *testing.T) {
	const full = "Pat 111 First Street Toronto ON A1A 1A1"
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{resolved: full}, false)
	id := create(t, s, "k")
	quoted(t, s, id)
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Address != full {
		t.Fatalf("quoted order kept address %q", o.Address)
	}
	if replay := parse[order](t, request(t, s, family[0], "POST", apiOrders, "k", newOrder, 200)); replay.ID != id {
		t.Fatal("retry of the original request created another order")
	}
}

func TestUnmatchedAddressIsReported(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{noAddress: true}, false)
	id := create(t, s, "k")
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Status != failed || o.Problem != "address" || !slices.Equal(o.Matches, []string{"Pat 1 Main", "Lee 1 Main"}) {
		t.Fatalf("got status %q problem %q", o.Status, o.Problem)
	}
}

func TestSlowQuoteIsTriedTwice(t *testing.T) {
	for slow, want := range map[int]string{1: pending, 2: failed} {
		store := &shop{slow: slow}
		s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
		id := create(t, s, "k")
		if err := s.process(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
		if o.Status != want || store.quotes != 2 || store.places != 0 {
			t.Fatalf("%d slow pages gave %q after %d quotes", slow, o.Status, store.quotes)
		}
	}
}

func TestFailedQuote(t *testing.T) {
	store := &shop{quoteErr: true}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	id := create(t, s, "k")
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if o.Status != failed || o.Quote != nil {
		t.Fatalf("want the order failed without a quote, got status %q quote %+v", o.Status, o.Quote)
	}
	if got := parse[order](t, confirm(t, s, family[0], id, "q", 200)); got.Status != failed || store.places != 0 {
		t.Fatalf("want a confirm on a failed order to return the record without placing, got %q with %d placements", got.Status, store.places)
	}
}

func TestQuoteTimeoutFailsOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &shop{quoteHang: true}
		s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
		id := create(t, s, "k")
		done := make(chan error, 1)
		go func() { done <- s.process(t.Context(), false) }()
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
		if o.Status != failed {
			t.Fatalf("want the order failed after the quote deadline, got %q", o.Status)
		}
	})
}

func TestPendingExpiresFromQuoteTime(t *testing.T) {
	base := time.Now()
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, true)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	quoteAt := base.Add(10 * time.Minute)
	s.now = func() time.Time { return quoteAt }
	quoteID := quoted(t, s, id)
	o := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
	if want := quoteAt.Add(lifetime); !o.Quote.ExpiresAt.Equal(want) {
		t.Fatalf("want the quote to expire at %v, %v after the quote time, got %v", want, lifetime, o.Quote.ExpiresAt)
	}
	s.now = func() time.Time { return base.Add(lifetime + time.Minute) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != pending {
		t.Fatalf("want the pending order to outlive the creation lifetime until its quote expires, got %q", got.Status)
	}
	s.now = func() time.Time { return quoteAt.Add(lifetime) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired {
		t.Fatalf("want the order expired at the quote deadline, got %q", got.Status)
	}
	confirm(t, s, family[0], id, quoteID, 409)
}

func TestQueuedExpiresAtQuoteDeadline(t *testing.T) {
	base := time.Now()
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	quoteAt := base.Add(10 * time.Minute)
	s.now = func() time.Time { return quoteAt }
	confirm(t, s, family[0], id, quoted(t, s, id), 202)
	s.now = func() time.Time { return quoteAt.Add(lifetime) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired || store.places != 0 {
		t.Fatalf("want the queued order expired at its quote deadline without a purchase, got %q with %d placements", got.Status, store.places)
	}
}

func TestQueuedOrderOutlivesCreationLifetime(t *testing.T) {
	base := time.Now()
	store := &shop{status: ordered}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
	s.now = func() time.Time { return base }
	id := create(t, s, "k")
	quoteAt := base.Add(10 * time.Minute)
	s.now = func() time.Time { return quoteAt }
	confirm(t, s, family[0], id, quoted(t, s, id), 202)
	s.now = func() time.Time { return base.Add(lifetime + time.Minute) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != ordered || store.places != 1 {
		t.Fatalf("want the queued order placed past the creation lifetime while its quote is still valid, got %q with %d placements", got.Status, store.places)
	}
}

func TestQuoteRunsWithLiveFalse(t *testing.T) {
	store := &shop{}
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, false)
	id := create(t, s, "k")
	quoteID := quoted(t, s, id)
	if store.places != 0 {
		t.Fatalf("want no purchase while live is false, got %d", store.places)
	}
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", `{"quote":"`+quoteID+`"}`, 403)
}

func TestQueuedOrderExpiresWithoutPurchaseWhenLiveIsFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	store := &shop{}
	s, err := Open(path, family[:1], store, true)
	if err != nil {
		t.Fatal(err)
	}
	id := create(t, s, "k")
	quoteID := quoted(t, s, id)
	confirm(t, s, family[0], id, quoteID, 202)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	offline := start(t, path, family[:1], store, false)
	if err := offline.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, offline, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != expired {
		t.Fatalf("want the queued order expired with live false, got %q", got.Status)
	}
	if store.places != 0 {
		t.Fatalf("want no purchase with live false, got %d", store.places)
	}
}

func TestQuotingRunsAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s, err := Open(path, family[:1], &shop{}, false)
	if err != nil {
		t.Fatal(err)
	}
	id := create(t, s, "k")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := start(t, path, family[:1], &shop{}, false)
	if quoteID := quoted(t, restarted, id); quoteID == "" {
		t.Fatal("want the quoting order to receive a quote after a restart")
	}
}

type blockingShop struct {
	*shop
	entered chan struct{}
}

func (s blockingShop) Quote(ctx context.Context, p amazon.Pair, lines []amazon.Line, choices []amazon.Choice) (amazon.Quote, error) {
	close(s.entered)
	<-ctx.Done()
	return amazon.Quote{}, ctx.Err()
}

func TestQuotingSurvivesCancelledWorkerContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	store := blockingShop{shop: &shop{}, entered: make(chan struct{})}
	s, err := Open(path, family[:1], store, false)
	if err != nil {
		t.Fatal(err)
	}
	id := create(t, s, "k")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.process(ctx, false) }()
	<-store.entered
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("want a cancelled quote to stop the pass without error, got %v", err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != quoting {
		t.Fatalf("want the order still quoting after the worker context was cancelled, got %q", got.Status)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := start(t, path, family[:1], &shop{}, false)
	if quoteID := quoted(t, restarted, id); quoteID == "" {
		t.Fatal("want the quoting order to receive a quote after a restart")
	}
}

func TestUnverifiedPurchaseRequiresReview(t *testing.T) {
	store := &shop{status: ordered, mismatch: true}
	s := start(t, filepath.Join(t.TempDir(), "db"), family, store, true)
	id := create(t, s, "first")
	path := apiOrders + "/" + id
	quoteID := quoted(t, s, id)
	for _, code := range []int{202, 200} {
		confirm(t, s, family[0], id, quoteID, code)
		if err := s.process(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if got := parse[order](t, request(t, s, family[0], "GET", path, "", "", 200)); got.Status != review || store.places != 1 {
			t.Fatal(got, store.places)
		}
	}
}

func TestExpiryAndDisabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s := start(t, path, family, &shop{}, false)
	id := create(t, s, "k")
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", `{"quote":"q"}`, 403)
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != pending {
		t.Fatalf("want the order pending while its quote is not computed, got %q", got.Status)
	}
	s.now = func() time.Time { return time.Now().Add(time.Hour) }
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != "expired" {
		t.Fatal(got)
	}
}

func TestReviewAndReconcile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	store := &shop{fail: true, status: "ordered"}
	s, err := Open(path, family, store, true)
	if err != nil {
		t.Fatal(err)
	}
	id := create(t, s, "first")
	quoteID := quoted(t, s, id)
	confirm(t, s, family[0], id, quoteID, 202)
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	second := create(t, s, "second")
	confirm(t, s, family[0], second, quoted(t, s, second), 202)
	store.fail = false
	storeCrash := s.shop
	s.shop = crash{storeCrash}
	func() {
		defer func() {
			if recover() != "crash" {
				t.Error("checkout did not start")
			}
		}()
		_ = s.process(t.Context(), false)
	}()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	rotated := append([]Member(nil), family...)
	rotated[0].Token = strings.Repeat("t", 32)
	s = start(t, path, rotated, store, true)
	if err := s.process(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if store.places != 2 {
		t.Fatal("checkout repeated")
	}
	request(t, s, family[0], "GET", apiOrders, "", "", 401)
	for _, orderID := range []string{id, second} {
		if got := parse[order](t, request(t, s, rotated[0], "GET", apiOrders+"/"+orderID, "", "", 200)); got.Status != "review" {
			t.Fatal(got)
		}
	}
	if err := s.Reconcile(t.Context(), id, "111-9999999-1234567"); err == nil {
		t.Fatal("unchecked pair")
	}
	if err := s.Reconcile(t.Context(), id, amazonID); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(t.Context(), second, amazonID); err == nil {
		t.Fatal("duplicate")
	}
	if err := s.Reconcile(t.Context(), second, "none"); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, rotated[0], "GET", apiOrders+"/"+second, "", "", 200)); got.Status != cancelled {
		t.Fatal(got)
	}
}

type cleanupFailure struct{ Shop }

func (cleanupFailure) Place(context.Context, amazon.Pair, []amazon.Line, amazon.Quote) (string, error) {
	return "", errors.New("shared cart still holds item")
}

func TestCheckoutFailureEntersReviewAndLogsCause(t *testing.T) {
	var logs strings.Builder
	previous := log.Writer()
	log.SetOutput(io.MultiWriter(previous, &logs))
	defer log.SetOutput(previous)
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, true)
	id := create(t, s, "k")
	quoteID := quoted(t, s, id)
	s.shop = cleanupFailure{&shop{}}
	confirm(t, s, family[0], id, quoteID, 202)
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != review {
		t.Fatalf("status %q, want %q", got.Status, review)
	}
	if logged := logs.String(); !strings.Contains(logged, id) || !strings.Contains(logged, "shared cart still holds") {
		t.Fatalf("want local order id %s and cleanup cause in log, got %s", id, logged)
	}
}

type crash struct{ Shop }

func (c crash) Place(ctx context.Context, p amazon.Pair, lines []amazon.Line, confirmed amazon.Quote) (string, error) {
	_, _ = c.Shop.Place(ctx, p, lines, confirmed)
	panic("crash")
}

func TestInvalidConfig(t *testing.T) {
	for i, m := range []Member{
		family[0],
		{Card: family[1].Card, Token: family[0].Token},
		{Card: family[1].Card, Token: "weak"},
		{Card: "4111111111111111", Token: family[1].Token},
		{Card: family[0].Card, Token: family[1].Token},
		{Card: strings.ToUpper(family[0].Card), Token: family[1].Token},
	} {
		if s, err := Open(filepath.Join(t.TempDir(), fmt.Sprint(i)), []Member{family[0], m}, nil, false); err == nil {
			s.Close()
			t.Errorf("accepted invalid member %d", i)
		}
	}
}

type observedShop struct {
	*shop
	tracking chan struct{}
	placed   chan struct{}
}

func (s observedShop) Track(ctx context.Context, p amazon.Pair, id string) (amazon.Tracking, error) {
	if id != amazonID {
		return amazon.Tracking{{Status: ordered}}, nil
	}
	close(s.tracking)
	return s.shop.Track(ctx, p, id)
}
func (s observedShop) Place(ctx context.Context, p amazon.Pair, lines []amazon.Line, confirmed amazon.Quote) (string, error) {
	close(s.placed)
	return "222-1234567-1234567", nil
}

type placedOrder struct {
	card string
	asin string
}

type serialShop struct {
	delay       time.Duration
	mu          sync.Mutex
	inFlight    int
	maxInFlight int
	places      []placedOrder
	placed      chan struct{}
}

func (s *serialShop) Place(_ context.Context, p amazon.Pair, lines []amazon.Line, confirmed amazon.Quote) (string, error) {
	s.mu.Lock()
	s.inFlight++
	s.maxInFlight = max(s.maxInFlight, s.inFlight)
	s.mu.Unlock()
	time.Sleep(s.delay)
	s.mu.Lock()
	s.inFlight--
	id := fmt.Sprintf("111-1234567-%07d", len(s.places)+1)
	s.places = append(s.places, placedOrder{p.Card, lines[0].ASIN})
	s.mu.Unlock()
	s.placed <- struct{}{}
	return id, nil
}

func (s *serialShop) Quote(context.Context, amazon.Pair, []amazon.Line, []amazon.Choice) (amazon.Quote, error) {
	return amazon.Quote{TotalCents: 1210}, nil
}

func (s *serialShop) Track(context.Context, amazon.Pair, string) (amazon.Tracking, error) {
	return amazon.Tracking{{Status: ordered}}, nil
}

func (s *serialShop) snapshot() (int, []placedOrder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxInFlight, append([]placedOrder(nil), s.places...)
}

func TestConcurrentConfirmsCheckOutOneAtATime(t *testing.T) {
	store := &serialShop{delay: 20 * time.Millisecond, placed: make(chan struct{}, len(family))}
	s, err := Open(filepath.Join(t.TempDir(), "db"), family, store, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	asins := []string{"B012345601", "B012345602", "B012345603"}
	ids := make([]string, len(family))
	for i, m := range family {
		body := `{"items":[{"asin":"` + asins[i] + `","quantity":1}],"address":"` + address + `"}`
		ids[i] = parse[order](t, request(t, s, m, "POST", apiOrders, "k", body, 201)).ID
	}
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	quotes := make([]string, len(family))
	for i, m := range family {
		quotes[i] = parse[order](t, request(t, s, m, "GET", apiOrders+"/"+ids[i], "", "", 200)).Quote.ID
	}
	host := httptest.NewServer(s)
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	var wg sync.WaitGroup
	for i, m := range family {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(ctx, "POST", host.URL+apiOrders+"/"+ids[i]+"/confirm", strings.NewReader(`{"quote":"`+quotes[i]+`"}`))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+m.Token)
			resp, err := host.Client().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != 202 {
				t.Errorf("confirm got %d, want 202", resp.StatusCode)
			}
		})
	}
	wg.Wait()
	for range family {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for all three checkouts")
		case <-store.placed:
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	maxInFlight, places := store.snapshot()
	if maxInFlight != 1 {
		t.Fatalf("%d checkouts in flight at once, want 1", maxInFlight)
	}
	if len(places) != len(family) {
		t.Fatalf("placed %d orders, want %d", len(places), len(family))
	}
	for i, m := range family {
		count := 0
		for _, p := range places {
			if p.card == m.Card {
				count++
				if p.asin != asins[i] {
					t.Errorf("card %q placed ASIN %s, want %s", m.Card, p.asin, asins[i])
				}
			}
		}
		if count != 1 {
			t.Errorf("card %q placed %d times, want 1", m.Card, count)
		}
	}
	for i, id := range ids {
		if got := parse[order](t, request(t, s, family[i], "GET", apiOrders+"/"+id, "", "", 200)); got.Status != ordered {
			t.Errorf("order %d status %q, want %q", i, got.Status, ordered)
		}
	}
}

func TestConfirmationWakesWorker(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{status: ordered}, true)
	first := create(t, s, "first")
	quoteID := quoted(t, s, first)
	confirm(t, s, family[0], first, quoteID, 202)
	<-s.wake
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	second := create(t, s, "second")
	secondQuote := quoted(t, s, second)
	observer := observedShop{&shop{status: ordered}, make(chan struct{}), make(chan struct{})}
	s.shop = observer
	host := httptest.NewServer(s)
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-ctx.Done():
		t.Fatal("startup tracking missing")
	case <-observer.tracking:
	}
	req, err := http.NewRequestWithContext(ctx, "POST", host.URL+apiOrders+"/"+second+"/confirm", strings.NewReader(`{"quote":"`+secondQuote+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+family[0].Token)
	resp, err := host.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	select {
	case <-ctx.Done():
		t.Fatal("worker did not start checkout")
	case <-observer.placed:
	}
}

func runWorker(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	synctest.Wait()
}

func TestWorkerExpiresEachQuoteAtItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
		runWorker(t, s)
		read := func(id string) order {
			synctest.Wait()
			return parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
		}
		<-time.After(7 * time.Second)
		first := read(create(t, s, "first"))
		<-time.After(11 * time.Second)
		second := read(create(t, s, "second"))
		if first.Status != pending || second.Status != pending {
			t.Fatal("worker did not quote both orders")
		}
		<-time.After(time.Until(first.Quote.ExpiresAt) - time.Nanosecond)
		if got := read(first.ID); got.Status != pending {
			t.Fatalf("order expired early, got %q", got.Status)
		}
		<-time.After(time.Nanosecond)
		if got := read(first.ID); got.Status != expired || !got.Updated.Equal(first.Quote.ExpiresAt) {
			t.Fatalf("want first quote expired at its deadline, got %q at %v", got.Status, got.Updated)
		}
		if got := read(second.ID); got.Status != pending {
			t.Fatalf("second order expired early, got %q", got.Status)
		}
		<-time.After(time.Until(second.Quote.ExpiresAt))
		if got := read(second.ID); got.Status != expired || !got.Updated.Equal(second.Quote.ExpiresAt) {
			t.Fatalf("want second quote expired at its deadline, got %q at %v", got.Status, got.Updated)
		}
	})
}

func TestWorkerTracksAfterPlacementDespiteOtherWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &shop{status: ordered}
		s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], store, true)
		runWorker(t, s)
		<-time.After(3 * time.Minute)
		id := create(t, s, "first")
		read := func() order {
			synctest.Wait()
			return parse[order](t, request(t, s, family[0], "GET", apiOrders+"/"+id, "", "", 200))
		}
		o := read()
		if o.Status != pending {
			t.Fatalf("want pending, got %q", o.Status)
		}
		confirm(t, s, family[0], id, o.Quote.ID, 202)
		if got := read(); got.Status != ordered {
			t.Fatalf("want ordered, got %q", got.Status)
		}
		store.status = delivered
		<-time.After(time.Minute)
		create(t, s, "second")
		synctest.Wait()
		<-time.After(pollInterval - time.Minute - time.Nanosecond)
		if got := read(); got.Status != ordered {
			t.Fatalf("tracked too early, got %q", got.Status)
		}
		<-time.After(time.Nanosecond)
		if got := read(); got.Status != delivered {
			t.Fatalf("missed tracking deadline, got %q", got.Status)
		}
	})
}

func TestWorkerDoesNotScanIdleAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, filepath.Join(t.TempDir(), "db"), family, &shop{}, true)
		runWorker(t, s)
		before := s.db.Stats().TxN
		<-time.After(2 * pollInterval)
		synctest.Wait()
		if scans := s.db.Stats().TxN - before; scans != 0 {
			t.Fatalf("got %d read transactions while idle", scans)
		}
	})
}

func TestDiscoverChoices(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family, &shop{}, false)
	const path = "/v1/products/options"
	const body = `{"asin":"B012345678","variant":{"size":"L"},"accept_customization_terms":true,"customization":{"Name":"Pat"}}`
	request(t, s, Member{}, "GET", "/v1/capabilities", "", "", 401)
	request(t, s, Member{}, "POST", path, "", body, 401)
	request(t, s, family[0], "POST", path, "", body, 503)
	s.Catalog = func(_ context.Context, item amazon.Item) (amazon.Product, error) {
		if item.ASIN != "B012345678" || item.Variant["size"] != "L" || !item.AcceptTerms || item.Customization["Name"] != "Pat" {
			t.Fatal(item)
		}
		price := 1089
		return amazon.Product{ASIN: item.ASIN, Ready: true, PriceCents: &price, Quantities: []int{1, 2}, Fields: []amazon.Field{{Label: "Name", Type: "text", Selected: "Pat"}}}, nil
	}
	limits := parse[map[string]any](t, request(t, s, family[0], "GET", "/v1/capabilities", "", "", 200))
	if limits["live"] != false || limits["product_options"] != true || limits["max_quantity"] != float64(10) || limits["currency"] != "CAD" || limits["quote_lifetime_seconds"] != float64(900) {
		t.Fatal(limits)
	}
	got := parse[map[string]any](t, request(t, s, family[0], "POST", path, "", body, 200))
	if got["ready"] != true || got["price_cents"] != float64(1089) || got["quantities"] == nil || got["fields"] == nil {
		t.Fatal(got)
	}
	request(t, s, family[0], "POST", path, "", strings.Replace(body, "true", "false", 1), 400)
}

type revisedShop struct{ *shop }

func (s revisedShop) Quote(_ context.Context, pair amazon.Pair, lines []amazon.Line, choices []amazon.Choice) (amazon.Quote, error) {
	if pair.Address != "New Place" || pair.Card != family[0].Card || len(lines) != 1 || lines[0].ASIN != "B012345679" || lines[0].Quantity != 2 || lines[0].Customization["Name"] != "Pat" || len(choices) > 0 {
		return amazon.Quote{}, errors.New("wrong selection")
	}
	amount := 1500
	return amazon.Quote{TotalCents: amount, Items: []amazon.CheckoutItem{{ASIN: lines[0].ASIN, Quantity: 2, Title: "Hat"}}, Breakdown: []amazon.Charge{{Label: "Items:", AmountCents: &amount}}}, nil
}

func TestCancelPendingQuote(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family, &shop{}, true)
	id := create(t, s, "cancel")
	path := apiOrders + "/" + id + "/cancel"
	request(t, s, family[0], "POST", path, "", "{}", 400)
	q := quoted(t, s, id)
	body := `{"quote":"` + q + `"}`
	request(t, s, family[1], "POST", path, "", body, 404)
	request(t, s, family[0], "POST", path, "", `{"quote":"old"}`, 409)
	got := parse[order](t, request(t, s, family[0], "POST", path, "", body, 200))
	if got.Status != cancelled || parse[order](t, confirm(t, s, family[0], id, q, 200)).Status != cancelled {
		t.Fatal("cancelled order could be confirmed")
	}
	id = create(t, s, "confirmed")
	q = quoted(t, s, id)
	confirm(t, s, family[0], id, q, 202)
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/cancel", "", `{"quote":"`+q+`"}`, 409)
	for i, m := range family {
		caps := parse[map[string]any](t, request(t, s, m, "GET", "/v1/capabilities", "", "", 200))
		if caps["card_last_four"] != []string{"1234", "5678", "9012"}[i] {
			t.Fatal("wrong card hint")
		}
	}
}
