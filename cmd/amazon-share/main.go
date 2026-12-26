package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
	"github.com/sonroyaalmerol/amazon-share/internal/orders"
)

const (
	cmdCart       = "cart"
	cmdProduct    = "product"
	cmdPreview    = "preview"
	cmdVerify     = "verify"
	previewArgs   = 4
	verifyArgs    = 3
	reconcileArgs = 3
)

var (
	errUsage           = errors.New("usage: amazon-share [-config file] token | login | cart | check | serve | product ASIN [options.json] | preview MEMBER_NUMBER ADDRESS ORDER.json | verify MEMBER_NUMBER AMAZON_ID | reconcile LOCAL_ID AMAZON_ID_OR_none")
	errOrderFile       = errors.New("invalid order file")
	errOrderLines      = errors.New("invalid order lines")
	errDeliveryChoices = errors.New("invalid delivery choices")
)

type config struct {
	Listen  string          `json:"listen"`
	Live    bool            `json:"live"`
	Browser amazon.Config   `json:"browser"`
	Members []orders.Member `json:"members"`
	dbPath  string
}

func readConfig(path string) (config, error) {
	var cfg config
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return cfg, err
	}
	if !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 {
		return cfg, errors.New("config must be a private regular file (chmod 600)")
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("decode config: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return cfg, errors.New("unexpected content after config")
	}
	addr, err := netip.ParseAddrPort(cfg.Listen)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return cfg, errors.New("listen requires a loopback IP and port")
	}
	dir := filepath.Dir(path)
	cfg.dbPath = filepath.Join(dir, "state", "orders.db")
	if cfg.Browser.Profile != "" && !filepath.IsAbs(cfg.Browser.Profile) {
		cfg.Browser.Profile = filepath.Join(dir, cfg.Browser.Profile)
	}
	return cfg, nil
}

func main() {
	path := flag.String("config", "config.json", "private JSON configuration")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, path string, args []string) error {
	if len(args) == 1 && args[0] == "token" {
		var token [32]byte
		rand.Read(token[:])
		_, err := fmt.Printf("%x\n", token)
		return err
	}
	arity := map[string]int{"serve": 1, "login": 1, "check": 1, "reconcile": reconcileArgs, cmdCart: 1, cmdPreview: previewArgs, cmdVerify: verifyArgs}
	if len(args) > 0 && args[0] == cmdProduct {
		arity[cmdProduct] = 2
	}
	if len(args) == 0 || (len(args) != arity[args[0]] && !(args[0] == cmdProduct && len(args) == arity[args[0]]+1)) {
		return errUsage
	}
	cfg, err := readConfig(path)
	if err != nil {
		return err
	}
	var item amazon.Item
	if args[0] == cmdProduct {
		n := arity[args[0]]
		if len(args) > n {
			file, err := os.Open(args[n])
			if err != nil {
				return err
			}
			defer file.Close()
			dec := json.NewDecoder(file)
			dec.DisallowUnknownFields()
			if dec.Decode(&item) != nil || dec.Decode(new(any)) != io.EOF {
				return errors.New("invalid product options file")
			}
		}
		if item.ASIN != "" && item.ASIN != args[n-1] {
			return errors.New("options ASIN mismatch")
		}
		item.ASIN = args[n-1]
		if !item.Valid() {
			return errors.New("invalid item or missing customization consent")
		}
	}
	var lines []amazon.Line
	var choices []amazon.Choice
	if args[0] == cmdPreview {
		file, err := os.Open(args[previewArgs-1])
		if err != nil {
			return err
		}
		defer file.Close()
		var body struct {
			Items    []amazon.Line   `json:"items"`
			Delivery []amazon.Choice `json:"delivery"`
		}
		dec := json.NewDecoder(file)
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
			return errOrderFile
		}
		if !amazon.ValidLines(body.Items) {
			return errOrderLines
		}
		if !amazon.ValidChoices(body.Items, body.Delivery) {
			return errDeliveryChoices
		}
		lines = body.Items
		choices = body.Delivery
	}
	switch args[0] {
	case cmdProduct:
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		product, err := amazon.Discover(ctx, cfg.Browser.Binary, item)
		if err != nil {
			return err
		}
		out := json.NewEncoder(os.Stdout)
		out.SetIndent("", "  ")
		return out.Encode(product)
	case "check":
		browser, err := amazon.Open(cfg.Browser, false)
		if err != nil {
			return err
		}
		defer browser.Close()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		items, err := browser.Check(ctx)
		if err != nil {
			return err
		}
		log.Printf("Hexium verified the Amazon.ca cart and signed-in session. The cart holds %d items.", items)
		return nil
	case cmdPreview, cmdVerify:
		index, err := strconv.Atoi(args[1])
		if err != nil || index < 1 || index > len(cfg.Members) {
			return errors.New("member number is the position in members, starting at 1")
		}
		member, err := cfg.Members[index-1].Validated()
		if err != nil {
			return err
		}
		var address string
		if args[0] == cmdPreview {
			if address, err = orders.NormalizeAddress(args[2]); err != nil {
				return err
			}
		}
		browser, err := amazon.Open(cfg.Browser, false)
		if err != nil {
			return err
		}
		defer browser.Close()
		ctx, cancel := context.WithTimeout(ctx, amazon.OrderTimeout(len(lines)))
		defer cancel()
		if args[0] == cmdVerify {
			status, err := browser.Status(ctx, amazon.Pair{Card: member.Card}, args[2])
			if err != nil {
				return err
			}
			log.Printf("Verified order details for member %d, status %s", index, status)
			return nil
		}
		log.Print("Preview can change checkout preferences. It removes its own items, restores the ticks of other cart items and moves rows it saved for later back to the cart. A saved row stays saved and is reported when its ASIN is still in the active cart. Check the cart if an error says it still holds an ASIN.")
		quote, err := browser.Quote(ctx, amazon.Pair{Address: address, Card: member.Card}, lines, choices)
		if err != nil {
			return err
		}
		out := json.NewEncoder(os.Stdout)
		out.SetIndent("", "  ")
		return out.Encode(quote)
	case "login", cmdCart:
		browser, err := amazon.Open(cfg.Browser, true)
		if err != nil {
			return err
		}
		defer browser.Close()
		openPage := browser.Login
		if args[0] == cmdCart {
			openPage = browser.Cart
		}
		if err := openPage(ctx); err != nil {
			return err
		}
		log.Print("Finish in Hexium, then press Enter here to save the session and exit.")
		input := make(chan error, 1)
		go func() { _, err := bufio.NewReader(os.Stdin).ReadString('\n'); input <- err }()
		select {
		case err := <-input:
			return err
		case <-ctx.Done():
			return nil
		}
	case "reconcile":
		cfg.Live = args[2] != "none"
		server, closeServer, err := open(cfg)
		if err != nil {
			return err
		}
		defer closeServer()
		ctx, cancel := context.WithTimeout(ctx, amazon.BaseTimeout)
		defer cancel()
		return server.Reconcile(ctx, args[1], args[2])
	default:
		ln, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return err
		}
		return serve(ctx, cfg, ln)
	}
}

type browserShop struct {
	cfg     amazon.Config
	browser *amazon.Browser
}

func (s *browserShop) open() (*amazon.Browser, error) {
	if s.browser == nil {
		browser, err := amazon.Open(s.cfg, false)
		if err != nil {
			return nil, err
		}
		s.browser = browser
	}
	return s.browser, nil
}

func (s *browserShop) Close() {
	if s.browser != nil {
		s.browser.Close()
	}
}

func (s *browserShop) Quote(ctx context.Context, pair amazon.Pair, lines []amazon.Line, choices []amazon.Choice) (amazon.Quote, error) {
	browser, err := s.open()
	if err != nil {
		return amazon.Quote{}, err
	}
	return browser.Quote(ctx, pair, lines, choices)
}

func (s *browserShop) Place(ctx context.Context, pair amazon.Pair, lines []amazon.Line, confirmed amazon.Quote) (string, error) {
	browser, err := s.open()
	if err != nil {
		return "", err
	}
	return browser.Place(ctx, pair, lines, confirmed)
}

func (s *browserShop) Track(ctx context.Context, pair amazon.Pair, id string) (amazon.Tracking, error) {
	browser, err := s.open()
	if err != nil {
		return nil, err
	}
	return browser.Track(ctx, pair, id)
}

func open(cfg config) (*orders.Server, func(), error) {
	if err := os.MkdirAll(filepath.Dir(cfg.dbPath), 0700); err != nil {
		return nil, nil, err
	}
	shop := &browserShop{cfg: cfg.Browser}
	server, err := orders.Open(cfg.dbPath, cfg.Members, shop, cfg.Live)
	if err != nil {
		return nil, nil, err
	}
	server.Catalog = func(ctx context.Context, item amazon.Item) (amazon.Product, error) {
		return amazon.Discover(ctx, cfg.Browser.Binary, item)
	}
	return server, func() {
		if err := server.Close(); err != nil {
			log.Printf("closing order store: %v", err)
		}
		shop.Close()
	}, nil
}

func serve(ctx context.Context, cfg config, ln net.Listener) error {
	defer ln.Close()
	server, cleanup, err := open(cfg)
	if err != nil {
		return err
	}
	defer cleanup()
	api := http.Server{
		Handler:           server,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      70 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16384,
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	log.Printf("listening on %s, live=%t", ln.Addr(), cfg.Live)
	go func() { done <- server.Run(ctx); cancel() }()
	go func() { done <- api.Serve(ln); cancel() }()
	<-ctx.Done()
	stop, release := context.WithTimeout(context.Background(), 10*time.Second)
	defer release()
	err = api.Shutdown(stop)
	if err != nil {
		err = errors.Join(err, api.Close())
	}
	for range 2 {
		result := <-done
		if !errors.Is(result, http.ErrServerClosed) && !errors.Is(result, context.Canceled) {
			err = errors.Join(err, result)
		}
	}
	return err
}
