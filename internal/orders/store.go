package orders

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
	bolt "go.etcd.io/bbolt"
)

type Shop interface {
	Quote(context.Context, amazon.Pair, []amazon.Line, []amazon.Choice) (amazon.Quote, error)
	Place(context.Context, amazon.Pair, []amazon.Line, amazon.Quote) (string, error)
	Track(context.Context, amazon.Pair, string) (amazon.Tracking, error)
}

type Member struct {
	Card  string `json:"card"`
	Token string `json:"token"`
}

type account struct {
	key  []byte
	card string
}

func (a account) pair(o order) amazon.Pair {
	return amazon.Pair{Address: o.Address, Card: a.card}
}

type Server struct {
	Catalog     func(context.Context, amazon.Item) (amazon.Product, error)
	catalogLock sync.Mutex
	db          *bolt.DB
	shop        Shop
	live        bool
	accounts    map[[32]byte]account
	wake        chan struct{}
	worker      sync.Mutex
	now         func() time.Time
	routes      *http.ServeMux
}

type requestBody struct {
	Items    []amazon.Line   `json:"items"`
	Address  string          `json:"address"`
	Delivery []amazon.Choice `json:"delivery,omitempty"`
}

func (r requestBody) matches(other requestBody) bool {
	if r.Address != other.Address || len(r.Items) != len(other.Items) {
		return false
	}
	for i, line := range r.Items {
		if !line.Item.Equal(other.Items[i].Item) || line.Quantity != other.Items[i].Quantity {
			return false
		}
	}
	return true
}

type quote struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	amazon.Quote
}

type order struct {
	ID string `json:"id"`
	requestBody
	Tracking amazon.Tracking `json:"tracking,omitempty"`
	Quote    *quote          `json:"quote,omitempty"`
	Status   string          `json:"status"`
	Problem  string          `json:"problem,omitempty"`
	Matches  []string        `json:"address_matches,omitempty"`
	Created  time.Time       `json:"created_at"`
	Updated  time.Time       `json:"updated_at"`
}
type record struct {
	Original *requestBody `json:",omitempty"`
	Order    order
	AmazonID string
}
type event struct {
	Cursor uint64 `json:"cursor"`
	Order  order  `json:"order"`
}

const (
	quoting           = "quoting"
	pending           = "pending"
	queued            = "queued"
	placing           = "placing"
	review            = "review"
	failed            = "failed"
	expired           = "expired"
	ordered           = "ordered"
	cancelled         = "cancelled"
	delivered         = "delivered"
	lifetime          = 15 * time.Minute
	maxAddressBytes   = 512
	maxAddressMatches = 8
)

var (
	records      = []byte("orders")
	keys         = []byte("keys")
	events       = []byte("events")
	purchases    = []byte("purchases")
	missing      = errors.New("order not found")
	conflict     = errors.New("order conflict")
	ErrAddress   = fmt.Errorf("address requires saved label text of at most %d bytes", maxAddressBytes)
	cardPattern  = regexp.MustCompile(`^[^0-9]*[A-Za-z][^0-9]*[0-9]{4}$`)
	tokenPattern = regexp.MustCompile(`^[!-~]{32,256}$`)
)

func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func NormalizeAddress(address string) (string, error) {
	normalized := normalizeSpaces(address)
	if normalized == "" || len(normalized) > maxAddressBytes {
		return "", ErrAddress
	}
	return normalized, nil
}

func (m Member) Validated() (Member, error) {
	m.Card = normalizeSpaces(m.Card)
	if !cardPattern.MatchString(m.Card) || !tokenPattern.MatchString(m.Token) {
		return Member{}, errors.New("member requires a masked card with issuer and last four digits and 32-256 character token")
	}
	return m, nil
}

func validate(members []Member) (map[[32]byte]account, error) {
	if len(members) == 0 {
		return nil, errors.New("configure at least one member")
	}
	accounts := make(map[[32]byte]account)
	seen := make(map[string]bool)
	for _, m := range members {
		m, err := m.Validated()
		if err != nil {
			return nil, err
		}
		token := sha256.Sum256([]byte(m.Token))
		card := strings.ToLower(m.Card)
		if _, ok := accounts[token]; ok || seen[card] {
			return nil, errors.New("duplicate member token or card")
		}
		seen[card] = true
		key := sha256.Sum256([]byte(m.Card))
		accounts[token] = account{key[:], m.Card}
	}
	return accounts, nil
}

func Open(path string, members []Member, shop Shop, live bool) (*Server, error) {
	accounts, err := validate(members)
	if err != nil {
		return nil, err
	}
	if live && shop == nil {
		return nil, errors.New("live checkout needs a browser")
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	s := &Server{db: db, shop: shop, live: live, accounts: accounts, wake: make(chan struct{}, 1), now: time.Now}
	if err = db.Update(s.initialize); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	s.routes = s.router()
	return s, nil
}

func (s *Server) Close() error { return s.db.Close() }

func (s *Server) initialize(tx *bolt.Tx) error {
	if _, err := tx.CreateBucketIfNotExists(purchases); err != nil {
		return err
	}
	for _, a := range s.accounts {
		b, err := tx.CreateBucketIfNotExists(a.key)
		if err != nil {
			return err
		}
		for _, name := range [][]byte{records, keys, events} {
			if _, err := b.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		list, err := all(b)
		if err != nil {
			return err
		}
		for _, r := range list {
			if r.Order.Status == placing {
				if err := s.save(b, &r, review); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func get(b *bolt.Bucket, id string) (record, error) {
	var r record
	v := b.Bucket(records).Get([]byte(id))
	if v == nil {
		return r, missing
	}
	err := json.Unmarshal(v, &r)
	return r, err
}

func all(b *bolt.Bucket) ([]record, error) {
	var list []record
	err := b.Bucket(records).ForEach(func(_, v []byte) error {
		var r record
		if err := json.Unmarshal(v, &r); err != nil {
			return err
		}
		list = append(list, r)
		return nil
	})
	return list, err
}

func (s *Server) save(b *bolt.Bucket, r *record, status string) error {
	r.Order.Status = status
	r.Order.Updated = s.now().UTC()
	v, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err = b.Bucket(records).Put([]byte(r.Order.ID), v); err != nil {
		return err
	}
	stream := b.Bucket(events)
	seq, err := stream.NextSequence()
	if err != nil {
		return err
	}
	body, err := json.Marshal(event{seq, r.Order})
	if err != nil {
		return err
	}
	return stream.Put(binary.BigEndian.AppendUint64(nil, seq), body)
}

func (o order) deadline() time.Time {
	deadline := o.Created.Add(lifetime)
	switch o.Status {
	case pending, queued:
		if o.Quote != nil {
			deadline = o.Quote.ExpiresAt
		}
	case quoting:
		deadline = o.Updated.Add(lifetime)
	}
	return deadline
}

func (s *Server) stale(o order) bool {
	return !s.now().Before(o.deadline())
}
