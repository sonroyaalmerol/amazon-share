package orders

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"regexp"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"

	bolt "go.etcd.io/bbolt"
)

const (
	pollInterval = 15 * time.Minute
)

var (
	purchaseID = regexp.MustCompile(`^[0-9]{3}-[0-9]{7}-[0-9]{7}$`)
	busy       = errors.New("order worker is running")
)

func (s *Server) Run(ctx context.Context) error {
	if !s.worker.TryLock() {
		return busy
	}
	defer s.worker.Unlock()
	check := time.NewTicker(time.Minute)
	defer check.Stop()
	track := time.NewTicker(pollInterval)
	defer track.Stop()
	poll := true
	for ctx.Err() == nil {
		if err := s.process(ctx, poll); err != nil {
			return err
		}
		poll = false
		select {
		case <-ctx.Done():
		case <-check.C:
		case <-s.wake:
		case <-track.C:
			poll = true
		}
	}
	return nil
}

func (s *Server) process(ctx context.Context, poll bool) error {
	for _, a := range s.accounts {
		var list []record
		if err := s.db.View(func(tx *bolt.Tx) error {
			var err error
			list, err = all(tx.Bucket(a.key))
			return err
		}); err != nil {
			return err
		}
		for _, r := range list {
			if ctx.Err() != nil {
				return nil
			}
			o := r.Order
			switch o.Status {
			case quoting:
				if err := s.quote(ctx, a, &r); err != nil && !errors.Is(err, conflict) {
					return err
				}
			case pending:
				if s.stale(o) {
					if err := s.update(a, &r, expired); err != nil && !errors.Is(err, conflict) {
						return err
					}
				}
			case queued:
				if err := s.place(ctx, a, &r); err != nil {
					return err
				}
			case ordered, "arriving", "shipped", "out_for_delivery", "delayed":
				if !poll || !s.live {
					continue
				}
				status, err := s.status(ctx, a.pair(o), r.AmazonID)
				if err != nil {
					log.Printf("tracking verification unavailable for order %s", o.ID)
					continue
				}
				if status == "arriving" && (o.Status == "shipped" || o.Status == "out_for_delivery") {
					continue
				}
				if status != o.Status {
					if err := s.update(a, &r, status); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (s *Server) update(a account, r *record, status string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		current, err := get(b, r.Order.ID)
		if err != nil {
			return err
		}
		if current.Order.Status != r.Order.Status {
			return conflict
		}
		return s.save(b, r, status)
	})
}

func (s *Server) quote(ctx context.Context, a account, r *record) error {
	if s.stale(r.Order) {
		return s.update(a, r, expired)
	}
	if s.shop == nil {
		return s.update(a, r, failed)
	}
	quoteCtx, cancel := context.WithTimeout(ctx, amazon.OrderTimeout(len(r.Order.Items)))
	defer cancel()
	quoted, err := s.shop.Quote(quoteCtx, a.pair(r.Order), r.Order.Items, r.Order.Delivery)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		log.Printf("quote failed for order %s: %v", r.Order.ID, err)
		return s.update(a, r, failed)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(a.key)
		current, err := get(b, r.Order.ID)
		if err != nil {
			return err
		}
		if current.Order.Status != quoting {
			return conflict
		}
		r.Order.Quote = &quote{ID: rand.Text(), ExpiresAt: s.now().UTC().Add(lifetime), Quote: quoted}
		return s.save(b, r, pending)
	})
}

func (s *Server) place(ctx context.Context, a account, r *record) error {
	if !s.live || s.stale(r.Order) || r.Order.Quote == nil {
		return s.update(a, r, expired)
	}
	if err := s.update(a, r, placing); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, amazon.OrderTimeout(len(r.Order.Items)))
	defer cancel()
	id, err := s.shop.Place(ctx, a.pair(r.Order), r.Order.Items, r.Order.Quote.Quote)
	if err != nil {
		log.Printf("checkout failed for order %s: %v", r.Order.ID, err)
		return s.update(a, r, review)
	}
	status, err := s.status(ctx, a.pair(r.Order), id)
	if err != nil {
		return s.update(a, r, review)
	}
	if err = s.attach(a, r, id, status); errors.Is(err, conflict) {
		return s.update(a, r, review)
	}
	return err
}

func (s *Server) attach(a account, r *record, id, status string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		index := tx.Bucket(purchases)
		if index.Get([]byte(id)) != nil {
			return conflict
		}
		if err := index.Put([]byte(id), []byte(r.Order.ID)); err != nil {
			return err
		}
		r.AmazonID = id
		return s.save(tx.Bucket(a.key), r, status)
	})
}

func (s *Server) status(ctx context.Context, p amazon.Pair, id string) (string, error) {
	if s.shop == nil || !purchaseID.MatchString(id) {
		return "", errors.New("browser and valid Amazon order ID required")
	}
	ctx, cancel := context.WithTimeout(ctx, amazon.BaseTimeout)
	defer cancel()
	status, err := s.shop.Status(ctx, p, id)
	if err == nil {
		switch status {
		case ordered, "arriving", "shipped", "out_for_delivery", "delayed", delivered, cancelled:
			return status, nil
		}
	}
	return "", errors.New("cannot verify purchase, assigned card and order address")
}

func (s *Server) Reconcile(ctx context.Context, id, amazonID string) error {
	if !s.worker.TryLock() {
		return busy
	}
	defer s.worker.Unlock()
	for _, a := range s.accounts {
		var r record
		err := s.db.View(func(tx *bolt.Tx) error {
			var err error
			r, err = get(tx.Bucket(a.key), id)
			return err
		})
		if errors.Is(err, missing) {
			continue
		}
		if err != nil {
			return err
		}
		if r.Order.Status != review {
			return errors.New("only orders in review can be reconciled")
		}
		if amazonID == "none" {
			return s.update(a, &r, cancelled)
		}
		status, err := s.status(ctx, a.pair(r.Order), amazonID)
		if err != nil {
			return err
		}
		return s.attach(a, &r, amazonID, status)
	}
	return missing
}
