package amazon

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

type Pair struct {
	Address string `json:"address"`
	Card    string `json:"card"`
}

type Config struct {
	Profile                 string            `json:"profile"`
	Binary                  string            `json:"binary,omitempty"`
	Selectors               map[string]string `json:"selectors,omitempty"`
	AllowCanadianDollarSign bool              `json:"allow_canadian_dollar_sign,omitempty"`
}

type Browser struct {
	client                  *rod.Browser
	pid                     int
	origin                  string
	selectors               map[string]string
	allowCanadianDollarSign bool
}

func hexiumBinary(path string) (string, error) {
	if path == "" {
		path = os.Getenv("HEXIUM_BINARY_PATH")
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, ".hexium", "hexium-v151.0.7922.174.1", "chrome")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("set browser.binary to an absolute Hexium engine path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("check Hexium engine (set HEXIUM_BINARY_PATH): %w", err)
	}
	if !strings.HasPrefix(string(version), "Hexium ") {
		return "", errors.New("configured binary is not Hexium")
	}
	return path, nil
}

func Open(cfg Config, headed bool) (*Browser, error) {
	if cfg.Profile == "" {
		return nil, errors.New("dedicated Hexium profile required")
	}
	dir, err := filepath.Abs(cfg.Profile)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	binary, err := hexiumBinary(cfg.Binary)
	if err != nil {
		return nil, err
	}
	l := launcher.New().Bin(binary).UserDataDir(dir).Headless(!headed).
		Set("hexium-fingerprint", "off").
		NoSandbox(false).Delete("disable-site-isolation-trials").Delete("disable-features").
		Delete("use-mock-keychain").Set("window-size", "1440,1000")
	url, err := l.Launch()
	if err != nil {
		return nil, err
	}
	client := rod.New().ControlURL(url).NoDefaultDevice()
	if err := client.Connect(); err != nil {
		l.Kill()
		return nil, err
	}
	return &Browser{client: client, pid: l.PID(), origin: "https://www.amazon.ca", selectors: cfg.Selectors, allowCanadianDollarSign: cfg.AllowCanadianDollarSign}, nil
}

func (b *Browser) Close() {
	shutdown := b.client.Timeout(5 * time.Second)
	pages, err := shutdown.Pages()
	if err != nil {
		log.Print("Could not list Hexium tabs during shutdown")
	}
	for _, page := range pages {
		if err := page.Context(shutdown.GetContext()).Close(); err != nil {
			log.Print("Unable to close a Hexium tab")
		}
	}
	if err := b.client.Timeout(5 * time.Second).Close(); err != nil {
		log.Print("Hexium did not acknowledge shutdown")
	}
	deadline := time.Now().Add(10 * time.Second)
	for b.pid > 0 && syscall.Kill(b.pid, 0) == nil {
		if time.Now().After(deadline) {
			log.Print("Hexium did not exit cleanly. Check the saved session.")
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (b *Browser) Login(ctx context.Context) error {
	_, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/gp/your-account/order-history"})
	return err
}

func (b *Browser) Cart(ctx context.Context) error {
	_, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + cartPath})
	return err
}

func (b *Browser) Check(ctx context.Context) error {
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + cartPath})
	if err != nil {
		return errors.New("could not load Amazon.ca cart")
	}
	s := session{page: p, browser: b}
	defer s.close()
	_, cartErr := s.step(emptyStep)
	if err = p.Navigate(b.origin + "/gp/your-account/order-history"); err != nil {
		return errors.New("could not open order history")
	}
	state, err := s.step("session")
	if err != nil {
		return fmt.Errorf("could not verify session: %w", err)
	}
	if state != "signed_in" {
		return errors.New("sign in using amazon-share login")
	}
	if cartErr != nil {
		return fmt.Errorf("verified signed-in session, could not verify an empty cart: %w", cartErr)
	}
	return nil
}

//go:embed checkout.js
var script string

type session struct {
	page          *rod.Page
	browser       *Browser
	pair          Pair
	asin          string
	maxCents      int
	order         string
	customization map[string]string
}

func (s session) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.page.Context(ctx).Close(); err != nil {
		log.Print("Unable to close the Amazon tab")
	}
}

func (s session) step(name string) (string, error) {
	ctx, cancel := context.WithTimeout(s.page.GetContext(), stepTimeout)
	defer cancel()
	p := s.page.Context(ctx)
	for {
		doc, err := p.Evaluate(rod.Eval("() => document").ByObject())
		if err != nil {
			return "", fmt.Errorf("cannot access %s page", name)
		}
		result, err := p.Evaluate(rod.Eval(script, name, s.browser.origin, s.browser.selectors, s.pair, s.asin, s.maxCents, s.order, s.browser.allowCanadianDollarSign, s.customization).This(doc))
		_ = p.Release(doc)
		if err != nil {
			return "", fmt.Errorf("failed %s %w", name, errVerification)
		}
		if value := result.Value.Str(); value != "" {
			if value == "occupied" {
				return "", errCartOccupied
			}
			return value, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for %s: %w", name, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

const (
	stepTimeout    = 15 * time.Second
	cleanupTimeout = 3 * stepTimeout
	cartPath       = "/gp/cart/view.html"
	emptyStep      = "empty"
	addressStep    = "address"
	cardStep       = "card"
	editAction     = "edit"
)

func (s session) clearCart(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	s.page = s.page.Context(ctx)
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	if _, err := s.step("remove"); err == nil {
		if _, err = s.step(emptyStep); err == nil {
			return nil
		}
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	_, err := s.step(emptyStep)
	return err
}

func (s session) releaseCart(ctx context.Context, err error) error {
	if cleanupErr := s.clearCart(ctx); cleanupErr != nil {
		return errors.Join(err, fmt.Errorf("%w %s: %w", errCartNotCleared, s.asin, cleanupErr))
	}
	return err
}

var (
	orderID           = regexp.MustCompile(`^[0-9]{3}-[0-9]{7}-[0-9]{7}$`)
	productID         = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	errCartOccupied   = errors.New("shared cart contains items")
	errCartNotCleared = errors.New("shared cart still holds item")
	errVerification   = errors.New("verification")
)

func (b *Browser) Place(ctx context.Context, pair Pair, item Item, maxCents int) (string, error) {
	return b.checkout(ctx, pair, item, maxCents, true)
}

func (b *Browser) Preview(ctx context.Context, pair Pair, item Item, maxCents int) error {
	_, err := b.checkout(ctx, pair, item, maxCents, false)
	return err
}

func (b *Browser) checkout(ctx context.Context, pair Pair, item Item, maxCents int, purchase bool) (string, error) {
	if !item.Valid() || maxCents < 1 || pair.Address == "" || pair.Card == "" {
		return "", errors.New("invalid order parameters")
	}
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + cartPath})
	if err != nil {
		return "", err
	}
	s := session{page: p, browser: b, pair: pair, asin: item.ASIN, maxCents: maxCents, customization: item.Customization}
	defer s.close()
	if _, err = s.step(emptyStep); err != nil {
		return "", err
	}
	if err = s.page.Navigate(b.origin + "/dp/" + item.ASIN); err != nil {
		return "", err
	}
	if err = s.place(item); err != nil {
		return "", s.releaseCart(ctx, err)
	}
	if purchase {
		return s.submit()
	}
	return "", s.releaseCart(ctx, nil)
}

func (s session) place(item Item) error {
	if item.AcceptTerms || len(item.Variant) > 0 {
		if _, err := s.configure(item, true); err != nil {
			return err
		}
	}
	if item.AcceptTerms {
		if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
			return err
		}
	} else if _, err := s.step("add"); err != nil {
		return err
	}
	for _, step := range []string{"checkout", addressStep, cardStep} {
		action, err := s.step(step)
		if err != nil {
			return err
		}
		if action == editAction {
			for _, suffix := range []string{"Choose", "Apply", "Verify"} {
				if _, err := s.step(step + suffix); err != nil {
					return err
				}
			}
		}
	}
	_, err := s.step("preview")
	return err
}

func (s session) submit() (string, error) {
	if _, err := s.step("submit"); err != nil {
		return "", err
	}
	id, err := s.step("confirmation")
	if err != nil || !orderID.MatchString(id) {
		return "", errors.New("cannot confirm purchase")
	}
	return id, nil
}

func (b *Browser) Status(ctx context.Context, pair Pair, amazonID string) (string, error) {
	if !orderID.MatchString(amazonID) || pair.Address == "" || pair.Card == "" {
		return "", errors.New("invalid tracking parameters")
	}
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/gp/your-account/order-details?orderID=" + amazonID})
	if err != nil {
		return "", err
	}
	s := session{page: p, browser: b, pair: pair, order: amazonID}
	defer s.close()
	status, err := s.step("status")
	if err != nil {
		return "", err
	}
	switch status {
	case "ordered", "arriving", "shipped", "out_for_delivery", "delivered", "cancelled", "delayed":
		return status, nil
	}
	return "", errors.New("unrecognized order status")
}
