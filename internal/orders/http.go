package orders

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"

	bolt "go.etcd.io/bbolt"
)

var (
	keyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	s.routes.ServeHTTP(w, r)
}

func (s *Server) router() *http.ServeMux {
	mux := http.NewServeMux()
	register := func(pattern string, fn func(http.ResponseWriter, *http.Request, account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			a, exists := s.accounts[sha256.Sum256([]byte(token))]
			if !ok || !exists || len(r.Header.Values("Authorization")) != 1 {
				reject(w, 401)
				return
			}
			fn(w, r, a)
		})
	}
	register("GET /v1/capabilities", s.capabilities)
	register("POST /v1/orders", s.create)
	register("POST /v1/products/options", s.options)
	register("POST /v1/orders/{id}/confirm", s.confirm)
	register("POST /v1/orders/{id}/cancel", s.cancel)
	register("POST /v1/orders/{id}/selection", s.selection)
	register("POST /v1/orders/{id}/delivery", s.delivery)
	register("GET /v1/orders", s.list)
	register("GET /v1/orders/{id}", s.read)
	register("GET /v1/events", s.feed)
	return mux
}

func reject(w http.ResponseWriter, code int) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(code)})
}

func respond(w http.ResponseWriter, code int, data any, err error) {
	switch {
	case errors.Is(err, missing):
		reject(w, 404)
	case errors.Is(err, conflict):
		reject(w, 409)
	case err != nil:
		reject(w, 500)
	default:
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(data)
	}
}

func decode(w http.ResponseWriter, r *http.Request, body any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	return dec.Decode(body) == nil && dec.Decode(new(any)) == io.EOF
}

func (s *Server) capabilities(w http.ResponseWriter, _ *http.Request, a account) {
	respond(w, http.StatusOK, map[string]any{
		"live":                   s.live,
		"card_last_four":         a.card[len(a.card)-4:],
		"product_options":        s.Catalog != nil,
		"currency":               "CAD",
		"max_lines":              amazon.MaxLines,
		"max_quantity":           amazon.MaxQuantity,
		"max_address_bytes":      maxAddressBytes,
		"quote_lifetime_seconds": int(lifetime / time.Second),
	}, nil)
}

func (s *Server) options(w http.ResponseWriter, r *http.Request, _ account) {
	var item amazon.Item
	if !decode(w, r, &item) || !item.Valid() {
		reject(w, 400)
		return
	}
	if s.Catalog == nil || !s.catalogLock.TryLock() {
		reject(w, 503)
		return
	}
	defer s.catalogLock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	product, err := s.Catalog(ctx, item)
	if err != nil {
		reject(w, 422)
		return
	}
	respond(w, 200, product, nil)
}

func (s *Server) create(w http.ResponseWriter, r *http.Request, a account) {
	key := r.Header.Get("Idempotency-Key")
	var req requestBody
	valid := keyPattern.MatchString(key) && len(r.Header.Values("Idempotency-Key")) == 1 && decode(w, r, &req) &&
		amazon.ValidLines(req.Items) && amazon.ValidChoices(req.Items, req.Delivery)
	address, err := NormalizeAddress(req.Address)
	if !valid || err != nil {
		reject(w, 400)
		return
	}
	req.Address = address
	var rec record
	code := 201
	created := false
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		index := b.Bucket(keys)
		if id := index.Get([]byte(key)); id != nil {
			var err error
			rec, err = get(b, string(id))
			if err != nil {
				return err
			}
			original := rec.Original
			if original == nil {
				original = &rec.Order.requestBody
			}
			if !original.matches(req) {
				return conflict
			}
			code = 200
			return nil
		}
		rec.Order = order{ID: rand.Text(), requestBody: req, Created: s.now().UTC()}
		if err := index.Put([]byte(key), []byte(rec.Order.ID)); err != nil {
			return err
		}
		created = true
		return s.save(b, &rec, quoting)
	})
	if err == nil && created {
		s.signal()
	}
	respond(w, code, rec.Order, err)
}

func (s *Server) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request, a account) {
	var body struct {
		Quote string `json:"quote"`
	}
	if !decode(w, r, &body) || body.Quote == "" {
		reject(w, 400)
		return
	}
	var rec record
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		var err error
		rec, err = get(b, r.PathValue("id"))
		if err != nil {
			return err
		}
		o := rec.Order
		if o.Status != pending || o.Quote == nil || o.Quote.ID != body.Quote || s.stale(o) {
			return conflict
		}
		return s.save(b, &rec, cancelled)
	})
	respond(w, 200, rec.Order, err)
}

func (s *Server) confirm(w http.ResponseWriter, r *http.Request, a account) {
	if !s.live {
		reject(w, 403)
		return
	}
	var body struct {
		Quote string `json:"quote"`
	}
	if !decode(w, r, &body) {
		reject(w, http.StatusBadRequest)
		return
	}
	var o order
	code := http.StatusOK
	stale := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		rec, err := get(b, r.PathValue("id"))
		if err != nil {
			return err
		}
		o = rec.Order
		if o.Status == expired {
			return conflict
		}
		if o.Status != pending {
			return nil
		}
		if o.Quote == nil || o.Quote.ID != body.Quote {
			return conflict
		}
		if s.stale(o) {
			if err := s.save(b, &rec, expired); err != nil {
				return err
			}
			stale = true
			return nil
		}
		if err = s.save(b, &rec, queued); err != nil {
			return err
		}
		o = rec.Order
		code = http.StatusAccepted
		return nil
	})
	if err != nil {
		respond(w, code, o, err)
		return
	}
	if stale {
		reject(w, http.StatusConflict)
		return
	}
	if code == http.StatusAccepted {
		s.signal()
	}
	respond(w, code, o, err)
}

func (s *Server) selection(w http.ResponseWriter, r *http.Request, a account) {
	var body struct {
		Quote   string        `json:"quote"`
		Items   []amazon.Line `json:"items"`
		Address string        `json:"address"`
	}
	if !decode(w, r, &body) || body.Quote == "" || !amazon.ValidLines(body.Items) {
		reject(w, http.StatusBadRequest)
		return
	}
	address, err := NormalizeAddress(body.Address)
	if err != nil {
		reject(w, http.StatusBadRequest)
		return
	}
	s.requote(w, r, a, body.Quote, func(rec *record) error {
		if rec.Original == nil {
			original := rec.Order.requestBody
			rec.Original = &original
		}
		rec.Order.requestBody = requestBody{Items: body.Items, Address: address}
		return nil
	})
}

func (s *Server) delivery(w http.ResponseWriter, r *http.Request, a account) {
	var body struct {
		Quote    string          `json:"quote"`
		Delivery []amazon.Choice `json:"delivery"`
	}
	if !decode(w, r, &body) || body.Delivery == nil {
		reject(w, http.StatusBadRequest)
		return
	}
	s.requote(w, r, a, body.Quote, func(rec *record) error {
		if !amazon.ValidChoices(rec.Order.Items, body.Delivery) || rec.Order.Quote.Match(body.Delivery) != nil {
			return invalidChoice
		}
		rec.Order.Delivery = body.Delivery
		return nil
	})
}

var invalidChoice = errors.New("invalid delivery choice")

func (s *Server) requote(w http.ResponseWriter, r *http.Request, a account, quoteID string, change func(*record) error) {
	var rec record
	stale := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		var err error
		rec, err = get(b, r.PathValue("id"))
		if err != nil {
			return err
		}
		o := rec.Order
		if o.Status != pending || o.Quote == nil || quoteID != "" && o.Quote.ID != quoteID {
			return conflict
		}
		if s.stale(o) {
			stale = true
			return s.save(b, &rec, expired)
		}
		if err := change(&rec); err != nil {
			return err
		}
		rec.Order.Quote = nil
		return s.save(b, &rec, quoting)
	})
	if errors.Is(err, invalidChoice) {
		reject(w, http.StatusBadRequest)
		return
	}
	if err == nil {
		if stale {
			reject(w, http.StatusConflict)
			return
		}
		s.signal()
	}
	respond(w, http.StatusAccepted, rec.Order, err)
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, a account) {
	var rec record
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		rec, err = get(tx.Bucket(a.key), r.PathValue("id"))
		return err
	})
	respond(w, 200, rec.Order, err)
}

func (s *Server) list(w http.ResponseWriter, _ *http.Request, a account) {
	var list []record
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		list, err = all(tx.Bucket(a.key))
		return err
	})
	orders := make([]order, len(list))
	for i, rec := range list {
		orders[i] = rec.Order
	}
	slices.SortFunc(orders, func(x, y order) int { return y.Created.Compare(x.Created) })
	respond(w, 200, map[string][]order{"orders": orders}, err)
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request, a account) {
	var after uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || n == ^uint64(0) {
			reject(w, 400)
			return
		}
		after = n
	}
	batch := []json.RawMessage{}
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(a.key).Bucket(events).Cursor()
		for k, v := c.Seek(binary.BigEndian.AppendUint64(nil, after+1)); k != nil && len(batch) < 100; k, v = c.Next() {
			batch = append(batch, slices.Clone(v))
		}
		return nil
	})
	respond(w, 200, map[string][]json.RawMessage{"events": batch}, err)
}
