package orders

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"regexp"
	"slices"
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
	var trackAt time.Time
	for ctx.Err() == nil {
		poll := trackAt.IsZero() || !s.now().Before(trackAt)
		next, err := s.processOrders(ctx, poll)
		if err != nil {
			return err
		}
		if !next.tracking {
			trackAt = time.Time{}
		} else if poll {
			trackAt = s.now().Add(pollInterval)
		}
		next.schedule(trackAt)
		var alarm <-chan time.Time
		if !next.at.IsZero() {
			alarm = time.After(next.at.Sub(s.now()))
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-alarm:
		}
	}
	return nil
}

type workerSchedule struct {
	at       time.Time
	tracking bool
}

func (w *workerSchedule) schedule(at time.Time) {
	if !at.IsZero() && (w.at.IsZero() || at.Before(w.at)) {
		w.at = at
	}
}

func trackable(status string) bool {
	switch status {
	case ordered, "arriving", "shipped", "out_for_delivery", "delayed":
		return true
	}
	return false
}

func (s *Server) processOrders(ctx context.Context, poll bool) (workerSchedule, error) {
	var next workerSchedule
	for _, a := range s.accounts {
		var list []record
		if err := s.db.View(func(tx *bolt.Tx) error {
			var err error
			list, err = all(tx.Bucket(a.key))
			return err
		}); err != nil {
			return next, err
		}
		for _, r := range list {
			if ctx.Err() != nil {
				return next, nil
			}
			o := r.Order
			switch o.Status {
			case quoting:
				if err := s.quote(ctx, a, &r); err != nil && !errors.Is(err, conflict) {
					return next, err
				}
			case pending:
				if s.stale(o) {
					if err := s.update(a, &r, expired); err != nil && !errors.Is(err, conflict) {
						return next, err
					}
				}
			case queued:
				if err := s.place(ctx, a, &r); err != nil {
					return next, err
				}
			default:
				if s.live && poll && trackable(o.Status) {
					if err := s.track(ctx, a, &r); err != nil {
						return next, err
					}
				}
			}
			if r.Order.Status == pending {
				next.schedule(r.Order.deadline())
			}
			if s.live && trackable(r.Order.Status) {
				next.tracking = true
			}
		}
	}
	return next, nil
}

func (s *Server) track(ctx context.Context, a account, r *record) error {
	o := r.Order
	tracking, err := s.tracking(ctx, a.pair(o), r.AmazonID)
	if err != nil {
		log.Printf("tracking verification unavailable for order %s", o.ID)
		return nil
	}
	keepOrdered(tracking, o.Items)
	status := tracking.Status()
	if status == "" || status == "arriving" && (o.Status == "shipped" || o.Status == "out_for_delivery") {
		status = o.Status
	}
	if status == o.Status && slices.EqualFunc(tracking, o.Tracking, sameShipment) {
		return nil
	}
	r.Order.Tracking = tracking
	return s.update(a, r, status)
}

// sameShipment ignores products that are missing from the latest page, so a
// partly loaded page does not count as news.
func sameShipment(latest, known amazon.ShipmentStatus) bool {
	return latest.Status == known.Status && latest.Timing == known.Timing &&
		(len(latest.ASINs) == 0 || slices.Equal(latest.ASINs, known.ASINs))
}

// keepOrdered drops products that are not part of the order.
func keepOrdered(tracking amazon.Tracking, lines []amazon.Line) {
	for i := range tracking {
		var asins []string
		for _, line := range lines {
			if slices.Contains(tracking[i].ASINs, line.Item.ASIN) {
				asins = append(asins, line.Item.ASIN)
			}
		}
		tracking[i].ASINs = asins
	}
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
	quoted, err := s.requestQuote(ctx, a, r)
	// A quote never buys anything, so one more try is safe when Amazon was slow.
	if err != nil && ctx.Err() == nil && amazon.Retryable(err) && !s.stale(r.Order) {
		log.Printf("retrying quote for order %s: %v", r.Order.ID, err)
		quoted, err = s.requestQuote(ctx, a, r)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		log.Printf("quote failed for order %s: %v", r.Order.ID, err)
		if errors.Is(err, amazon.ErrAddressUnmatched) {
			r.Order.Problem = "address"
			var unmatched *amazon.AddressError
			if errors.As(err, &unmatched) {
				r.Order.Matches = unmatched.Matches[:min(maxAddressMatches, len(unmatched.Matches))]
			}
		}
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
		if quoted.Address != "" && quoted.Address != r.Order.Address {
			if r.Original == nil {
				original := r.Order.requestBody
				r.Original = &original
			}
			r.Order.Address = quoted.Address
		}
		r.Order.Quote = &quote{ID: rand.Text(), ExpiresAt: s.now().UTC().Add(lifetime), Quote: quoted}
		return s.save(b, r, pending)
	})
}

func (s *Server) requestQuote(ctx context.Context, a account, r *record) (amazon.Quote, error) {
	ctx, cancel := context.WithTimeout(ctx, amazon.OrderTimeout(len(r.Order.Items)))
	defer cancel()
	return s.shop.Quote(ctx, a.pair(r.Order), r.Order.Items, r.Order.Delivery)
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
	tracking, err := s.tracking(ctx, a.pair(r.Order), id)
	if err != nil {
		return s.update(a, r, review)
	}
	if err = s.attach(a, r, id, tracking); errors.Is(err, conflict) {
		return s.update(a, r, review)
	}
	return err
}

func (s *Server) attach(a account, r *record, id string, tracking amazon.Tracking) error {
	keepOrdered(tracking, r.Order.Items)
	status := tracking.Status()
	if status == "" {
		status = ordered
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		index := tx.Bucket(purchases)
		if index.Get([]byte(id)) != nil {
			return conflict
		}
		if err := index.Put([]byte(id), []byte(r.Order.ID)); err != nil {
			return err
		}
		r.AmazonID = id
		r.Order.Tracking = tracking
		return s.save(tx.Bucket(a.key), r, status)
	})
}

func (s *Server) tracking(ctx context.Context, p amazon.Pair, id string) (amazon.Tracking, error) {
	if s.shop == nil || !purchaseID.MatchString(id) {
		return nil, errors.New("browser and valid Amazon order ID required")
	}
	ctx, cancel := context.WithTimeout(ctx, amazon.BaseTimeout)
	defer cancel()
	tracking, err := s.shop.Track(ctx, p, id)
	if err == nil && len(tracking) > 0 {
		for _, shipment := range tracking {
			if !trackable(shipment.Status) && shipment.Status != delivered && shipment.Status != cancelled {
				return nil, errors.New("unrecognized shipment status")
			}
		}
		return tracking, nil
	}
	return nil, errors.New("cannot verify purchase, assigned card and order address")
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
		tracking, err := s.tracking(ctx, a.pair(r.Order), amazonID)
		if err != nil {
			return err
		}
		return s.attach(a, &r, amazonID, tracking)
	}
	return missing
}
