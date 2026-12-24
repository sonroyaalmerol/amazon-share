package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
)

var family = []Member{
	{Card: "Visa ending in 1234", Token: strings.Repeat("a", 32)},
	{Card: "Visa ending in 5678", Token: strings.Repeat("b", 32)},
	{Card: "Visa ending in 9012", Token: strings.Repeat("c", 32)},
}

const (
	address   = "111 First St Toronto ON A1A 1A1"
	newOrder  = `{"asin":"B012345678","address":"` + address + `"}`
	apiOrders = "/v1/orders"
	amazonID  = "111-1234567-1234567"
)

type shop struct {
	places   int
	status   string
	fail     bool
	mismatch bool
}

func (s *shop) Place(_ context.Context, p amazon.Pair, item amazon.Item) (string, error) {
	if p != (amazon.Pair{Address: address, Card: family[0].Card}) || item.ASIN != "B012345678" {
		panic("wrong checkout")
	}
	s.places++
	if s.fail {
		return "", errors.New("secret")
	}
	return amazonID, nil
}
func (s *shop) Status(_ context.Context, p amazon.Pair, id string) (string, error) {
	if s.mismatch || p != (amazon.Pair{Address: address, Card: family[0].Card}) || id != amazonID {
		return "", errors.New("secret")
	}
	return s.status, nil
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
		request(t, s, m, "POST", apiOrders+"/"+id+"/confirm", "", "", 404)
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
	request(t, s, family[0], "POST", apiOrders, "", newOrder, 400)
}

func TestOrderRejectsInvalidAddress(t *testing.T) {
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, false)
	for _, body := range []string{
		`{"asin":"B012345678"}`,
		`{"asin":"B012345678","address":"  \t "}`,
		`{"asin":"B012345678","address":"` + strings.Repeat("a", maxAddressBytes+1) + `"}`,
	} {
		if got := request(t, s, family[0], "POST", apiOrders, "max", body, 400); got == "" {
			t.Fatal("missing error body")
		}
	}
	request(t, s, family[0], "POST", apiOrders, "max", `{"asin":"B012345678","address":"`+strings.Repeat("a", maxAddressBytes)+`"}`, 201)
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
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", path+"/confirm", nil)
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
	store.status = "arriving"
	if err := s.process(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := parse[order](t, request(t, s, family[0], "GET", path, "", "", 200)); got.Status != "shipped" {
		t.Fatal(got)
	}
	events := parse[struct{ Events []event }](t, request(t, s, family[0], "GET", "/v1/events?after=2", "", "", 200)).Events
	if len(events) != 3 || events[0].Cursor != 3 || events[1].Order.Status != "delayed" || events[2].Order.Status != "shipped" {
		t.Fatal(events)
	}
}

func TestUnverifiedPurchaseRequiresReview(t *testing.T) {
	store := &shop{status: ordered, mismatch: true}
	s := start(t, filepath.Join(t.TempDir(), "db"), family, store, true)
	path := apiOrders + "/" + create(t, s, "first")
	for _, code := range []int{202, 200} {
		request(t, s, family[0], "POST", path+"/confirm", "", "", code)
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
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", "", 403)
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
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", "", 202)
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	second := create(t, s, "second")
	request(t, s, family[0], "POST", apiOrders+"/"+second+"/confirm", "", "", 202)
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

func (cleanupFailure) Place(context.Context, amazon.Pair, amazon.Item) (string, error) {
	return "", errors.New("shared cart still holds item")
}

func TestCheckoutFailureEntersReviewAndLogsCause(t *testing.T) {
	var logs strings.Builder
	previous := log.Writer()
	log.SetOutput(io.MultiWriter(previous, &logs))
	defer log.SetOutput(previous)
	s := start(t, filepath.Join(t.TempDir(), "db"), family[:1], &shop{}, true)
	s.shop = cleanupFailure{&shop{}}
	id := create(t, s, "k")
	request(t, s, family[0], "POST", apiOrders+"/"+id+"/confirm", "", "", 202)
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

func (c crash) Place(ctx context.Context, p amazon.Pair, item amazon.Item) (string, error) {
	_, _ = c.Shop.Place(ctx, p, item)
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

func (s observedShop) Status(ctx context.Context, p amazon.Pair, id string) (string, error) {
	if id != amazonID {
		return ordered, nil
	}
	close(s.tracking)
	return s.shop.Status(ctx, p, id)
}
func (s observedShop) Place(ctx context.Context, p amazon.Pair, item amazon.Item) (string, error) {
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

func (s *serialShop) Place(_ context.Context, p amazon.Pair, item amazon.Item) (string, error) {
	s.mu.Lock()
	s.inFlight++
	s.maxInFlight = max(s.maxInFlight, s.inFlight)
	s.mu.Unlock()
	time.Sleep(s.delay)
	s.mu.Lock()
	s.inFlight--
	id := fmt.Sprintf("111-1234567-%07d", len(s.places)+1)
	s.places = append(s.places, placedOrder{p.Card, item.ASIN})
	s.mu.Unlock()
	s.placed <- struct{}{}
	return id, nil
}

func (s *serialShop) Status(context.Context, amazon.Pair, string) (string, error) {
	return ordered, nil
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
		body := `{"asin":"` + asins[i] + `","address":"` + address + `"}`
		ids[i] = parse[order](t, request(t, s, m, "POST", apiOrders, "k", body, 201)).ID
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
			req, err := http.NewRequestWithContext(ctx, "POST", host.URL+apiOrders+"/"+ids[i]+"/confirm", nil)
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
	request(t, s, family[0], "POST", apiOrders+"/"+first+"/confirm", "", "", 202)
	<-s.wake
	if err := s.process(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	second := create(t, s, "second")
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
	req, err := http.NewRequestWithContext(ctx, "POST", host.URL+apiOrders+"/"+second+"/confirm", nil)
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
