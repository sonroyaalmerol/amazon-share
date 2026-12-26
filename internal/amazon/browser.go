package amazon

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/cdp"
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
	disableComponentUpdate  bool
}

type hexiumProcess struct {
	pid    int
	exited <-chan struct{}
}

type Browser struct {
	hexiumProcess
	client                  *rod.Browser
	lock                    *os.File
	origin                  string
	selectors               map[string]string
	allowCanadianDollarSign bool
	limits                  limits
	attach                  func(ctx context.Context, id proto.TargetTargetID) (*rod.Page, error)
	create                  func(ctx context.Context) (*proto.TargetCreateTargetResult, error)
}

type limits struct {
	closeWait    time.Duration
	shutdownWait time.Duration
	tabOpenWait  time.Duration
	step         time.Duration
	restore      time.Duration
	moveBack     time.Duration
	clear        time.Duration
	order        time.Duration
	quoteSettle  time.Duration
	cardChange   time.Duration
}

const (
	closeWait       = 10 * time.Second
	shutdownWait    = 5 * time.Second
	killWait        = 5 * time.Second
	cleanupTimeout  = 5 * time.Second
	tabOpenTimeout  = 10 * time.Second
	launchTimeout   = 30 * time.Second
	stepTimeout     = 15 * time.Second
	checkoutTimeout = 45 * time.Second
	clearRereads    = 4
	clearRereadWait = time.Second
	quoteSettle     = time.Second
	cardChange      = 2 * time.Second
)

func valueOr(set, production time.Duration) time.Duration {
	if set > 0 {
		return set
	}
	return production
}

func (l limits) quoteSettleMs() int64 {
	return valueOr(l.quoteSettle, quoteSettle).Milliseconds()
}

func (l limits) cardChangeMs() int64 {
	return valueOr(l.cardChange, cardChange).Milliseconds()
}

func releaseProfile(lock *os.File) {
	syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	lock.Close()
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
	lock, err := os.OpenFile(filepath.Join(dir, profileLock), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errProfileLocked
		}
		return nil, err
	}
	binary, err := hexiumBinary(cfg.Binary)
	if err != nil {
		releaseProfile(lock)
		return nil, err
	}
	l := launcher.New().Bin(binary).UserDataDir(dir).Headless(!headed).
		Set("hexium-fingerprint", "off").
		NoSandbox(false).Delete("disable-site-isolation-trials").Delete("disable-features").
		Delete("use-mock-keychain").Set("window-size", "1440,1000")
	if headed {
		l.Set("window-position", "0,0")
	}
	if cfg.disableComponentUpdate {
		l.Set("disable-component-update")
	}
	process, url, err := launchHexium(binary, l.FormatArgs())
	if err != nil {
		releaseProfile(lock)
		return nil, err
	}
	client := rod.New().ControlURL(url).NoDefaultDevice()
	if err := client.Connect(); err != nil {
		process.kill()
		releaseProfile(lock)
		return nil, err
	}
	return &Browser{client: client, hexiumProcess: process, lock: lock, origin: defaultOrigin, selectors: cfg.Selectors, allowCanadianDollarSign: cfg.AllowCanadianDollarSign}, nil
}

func launchHexium(binary string, args []string) (hexiumProcess, string, error) {
	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	stderr, writer, err := os.Pipe()
	if err != nil {
		return hexiumProcess{}, "", err
	}
	cmd.Stderr = writer
	started := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer stderr.Close()
		defer close(exited)
		err := cmd.Start()
		writer.Close()
		started <- err
		if err == nil {
			cmd.Wait()
		}
	}()
	if err := <-started; err != nil {
		return hexiumProcess{}, "", err
	}
	process := hexiumProcess{pid: cmd.Process.Pid, exited: exited}
	found := make(chan string, 1)
	go func() {
		defer close(found)
		reader := bufio.NewReader(stderr)
		for {
			line, err := reader.ReadString('\n')
			if index := strings.Index(line, "ws://"); index >= 0 {
				found <- strings.TrimSpace(line[index:])
				io.Copy(io.Discard, reader)
				return
			}
			if err != nil {
				return
			}
		}
	}()
	timer := time.NewTimer(launchTimeout)
	defer timer.Stop()
	select {
	case url := <-found:
		if url != "" {
			return process, url, nil
		}
		process.kill()
		return hexiumProcess{}, "", errors.New("Hexium exited before it reported its DevTools address")
	case <-timer.C:
		process.kill()
		return hexiumProcess{}, "", errors.New("Hexium did not report its DevTools address in time")
	}
}

func (p hexiumProcess) kill() {
	if p.pid <= 0 {
		return
	}
	select {
	case <-p.exited:
		return
	default:
	}
	syscall.Kill(-p.pid, syscall.SIGKILL)
	syscall.Kill(p.pid, syscall.SIGKILL)
	if !p.waitForExit(killWait) {
		log.Print("Hexium survived SIGKILL. Check the process list before the next run.")
	}
}

func (b *Browser) Close() {
	defer releaseProfile(b.lock)
	wait := valueOr(b.limits.shutdownWait, shutdownWait)
	shutdown := b.client.Timeout(wait)
	pages, err := shutdown.Pages()
	if err != nil {
		log.Print("Could not list Hexium tabs during shutdown")
	}
	for _, page := range pages {
		if err := page.Context(shutdown.GetContext()).Close(); err != nil {
			log.Print("Unable to close a Hexium tab")
		}
	}
	if err := b.client.Timeout(wait).Close(); err != nil {
		log.Print("Hexium did not acknowledge shutdown")
	}
	if b.waitForExit(valueOr(b.limits.closeWait, closeWait)) {
		return
	}
	log.Print("Hexium did not exit cleanly. Killing it. Check the saved session.")
	b.kill()
}

func (p hexiumProcess) waitForExit(limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.exited:
		return true
	case <-timer.C:
		return false
	}
}

func (b *Browser) openTab(ctx context.Context, url string) (*rod.Page, error) {
	limit := valueOr(b.limits.tabOpenWait, tabOpenTimeout)
	deadline, expire := context.WithCancel(context.WithoutCancel(ctx))
	timer := time.AfterFunc(limit, expire)
	stop := context.AfterFunc(ctx, expire)
	created := make(chan blankTab, 1)
	go func() {
		target, err := b.createBlankTab(context.WithoutCancel(ctx))
		created <- blankTab{target: target, err: err}
	}()
	var tab blankTab
	select {
	case tab = <-created:
	case <-deadline.Done():
		go b.closeLateTab(created)
		timer.Stop()
		stop()
		return nil, tabLimitError(ctx, errTabCreateLimit)
	}
	if tab.err != nil {
		timer.Stop()
		stop()
		return nil, tab.err
	}
	page, err := b.attachPage(deadline, tab.target.TargetID)
	timed := timer.Stop()
	hooked := stop()
	if !timed || !hooked {
		go b.closeTarget(tab.target.TargetID)
		return nil, tabLimitError(ctx, errTabAttachLimit)
	}
	if err != nil {
		b.closeTarget(tab.target.TargetID)
		return nil, err
	}
	page = page.Context(ctx)
	if err := page.Navigate(url); err != nil {
		(&session{page: page}).close()
		return nil, err
	}
	return page, nil
}

var (
	errTabCreateLimit = errors.New("creating a Hexium tab ran out of time")
	errTabAttachLimit = errors.New("attaching to a Hexium tab ran out of time")
)

type blankTab struct {
	target *proto.TargetCreateTargetResult
	err    error
}

func tabLimitError(ctx context.Context, limit error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return limit
}

func (b *Browser) createBlankTab(ctx context.Context) (*proto.TargetCreateTargetResult, error) {
	if b.create != nil {
		return b.create(ctx)
	}
	return proto.TargetCreateTarget{URL: "about:blank", BrowserContextID: b.client.BrowserContextID}.Call(b.client.Context(ctx))
}

func (b *Browser) attachPage(ctx context.Context, id proto.TargetTargetID) (*rod.Page, error) {
	if b.attach != nil {
		return b.attach(ctx, id)
	}
	return b.client.Context(ctx).PageFromTarget(id)
}

func (b *Browser) closeLateTab(created <-chan blankTab) {
	tab := <-created
	if tab.err == nil {
		b.closeTarget(tab.target.TargetID)
	}
}

func (b *Browser) closeTarget(id proto.TargetTargetID) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if _, err := (proto.TargetCloseTarget{TargetID: id}).Call(b.client.Context(ctx)); err != nil {
		log.Print("Unable to close a Hexium tab")
	}
}

func (b *Browser) Login(ctx context.Context) error {
	_, err := b.openTab(ctx, b.origin+"/gp/your-account/order-history")
	return err
}

func (b *Browser) Cart(ctx context.Context) error {
	_, err := b.openTab(ctx, b.origin+cartPath)
	return err
}

func (b *Browser) Check(ctx context.Context) (int, error) {
	p, err := b.openTab(ctx, b.origin+cartPath)
	if err != nil {
		return 0, errors.New("could not load Amazon.ca cart")
	}
	s := session{page: p, browser: b}
	defer s.close()
	rows, cartErr := s.cartSnapshot(ctx)
	if err = p.Navigate(b.origin + "/gp/your-account/order-history"); err != nil {
		return 0, errors.New("could not open order history")
	}
	state, err := s.step("session")
	if err != nil {
		return 0, fmt.Errorf("could not verify session: %w", err)
	}
	if state != "signed_in" {
		return 0, errors.New("sign in using amazon-share login")
	}
	if cartErr != nil {
		return 0, fmt.Errorf("verified signed-in session, could not read the cart: %w", cartErr)
	}
	items := 0
	for _, row := range rows {
		items += row.Quantity
	}
	return items, nil
}

//go:embed checkout.js
var checkoutScript string

//go:embed wait.js
var waitScript string

var script = "(state,timeout)=>(" + waitScript + ")(state,timeout," + checkoutScript + ")"

type cartRowRef struct {
	RowID string `json:"row_id"`
}

type ownedRow struct {
	cartRowRef
	ASIN    string `json:"asin"`
	Units   int    `json:"units"`
	Base    int    `json:"base"`
	Pending int    `json:"pending"`
}

type checkoutState struct {
	Step                    string            `json:"step"`
	Origin                  string            `json:"origin"`
	Overrides               map[string]string `json:"overrides"`
	Pair                    Pair              `json:"pair"`
	FindAddress             bool              `json:"findAddress"`
	Order                   string            `json:"order"`
	AllowCanadianDollarSign bool              `json:"allowCanadianDollarSign"`
	Lines                   []Line            `json:"lines"`
	Owned                   []ownedRow        `json:"owned"`
	Choices                 []Choice          `json:"choices"`
	Quoted                  []Shipment        `json:"quoted"`
	MaxTotalCents           int               `json:"maxTotalCents"`
	Arg                     string            `json:"arg"`
	QuoteSettleMs           int64             `json:"quoteSettleMs"`
	CardChangeMs            int64             `json:"cardChangeMs"`
}

type session struct {
	page          *rod.Page
	browser       *Browser
	pair          Pair
	lines         []Line
	owned         []ownedRow
	order         string
	choices       []Choice
	quoted        []Shipment
	maxTotalCents int
	findAddress   bool
}

func (s *session) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.page.Context(ctx).Close(); err != nil {
		log.Print("Unable to close the Amazon tab")
	}
}

func (s *session) step(name string) (string, error) {
	return s.stepArg(name, "")
}

type stepFailure struct {
	step   string
	reason string
	thrown bool
}

var checkReason = regexp.MustCompile(`unverified checkout: ([^\n]+)`)

func newStepFailure(step string, err error) *stepFailure {
	failure := &stepFailure{step: step}
	var thrown *rod.EvalError
	if errors.As(err, &thrown) {
		failure.thrown = true
		if match := checkReason.FindStringSubmatch(thrown.Error()); match != nil {
			failure.reason = match[1]
		}
	}
	return failure
}

func (e *stepFailure) Error() string {
	message := fmt.Sprintf("failed %s %v", e.step, errVerification)
	if e.reason != "" {
		message += ": " + e.reason
	}
	return message
}

func (e *stepFailure) Unwrap() error {
	return errVerification
}

func (e *stepFailure) Is(target error) bool {
	return e.thrown && target == errStepNotRun
}

type stepNotRun struct {
	step     string
	message  string
	cause    error
	maybeRan bool
}

func (e *stepNotRun) Error() string {
	return e.message
}

func (e *stepNotRun) Unwrap() error {
	return e.cause
}

func (e *stepNotRun) Is(target error) bool {
	return target == ErrPageStuck || target == errStepNotRun && !e.maybeRan
}

// timeoutFor gives checkout pages longer because Amazon builds them slowly,
// above all with several items.
func timeoutFor(step string) time.Duration {
	for _, prefix := range []string{"checkout", addressStep, cardStep, "preview", "submit", "confirmation"} {
		if strings.HasPrefix(step, prefix) {
			return checkoutTimeout
		}
	}
	return stepTimeout
}

// pageState describes a stuck page for the log, with digits masked and without
// addresses, names or cards.
func (s *session) pageState() string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.page.GetContext()), 2*time.Second)
	defer cancel()
	result, err := s.page.Context(ctx).Eval(`() => JSON.stringify({
		waiting: window.amazonShareWaiting ?? '',
		path: location.pathname.replace(/\d/g, '#').slice(0, 120),
		ready: document.readyState,
	})`)
	if err != nil {
		return "page not readable"
	}
	return result.Value.Str()
}

// Retryable reports whether a quote ran into a slow or unexpected page and left
// the shared cart as it was, so it is safe to try again.
func Retryable(err error) bool {
	if !errors.Is(err, ErrPageStuck) {
		return false
	}
	for _, dirty := range []error{errCartNotCleared, errCartMayHold, errSavedNotRestored, errSavedUnidentified, errCartNotRestored} {
		if errors.Is(err, dirty) {
			return false
		}
	}
	return true
}

func (s *session) stepArg(name, arg string) (string, error) {
	ctx, cancel := context.WithTimeout(s.page.GetContext(), valueOr(s.browser.limits.step, timeoutFor(name)))
	defer cancel()
	p := s.page.Context(ctx)
	state := checkoutState{
		Step:                    name,
		Origin:                  s.browser.origin,
		Overrides:               s.browser.selectors,
		Pair:                    s.pair,
		FindAddress:             s.findAddress,
		Order:                   s.order,
		AllowCanadianDollarSign: s.browser.allowCanadianDollarSign,
		Lines:                   s.lines,
		Owned:                   s.owned,
		Choices:                 s.choices,
		Quoted:                  s.quoted,
		MaxTotalCents:           s.maxTotalCents,
		Arg:                     arg,
		QuoteSettleMs:           s.browser.limits.quoteSettleMs(),
		CardChangeMs:            s.browser.limits.cardChangeMs(),
	}
	deadline, _ := ctx.Deadline()
	timedOut := func(cause error, maybeRan bool) error {
		if errors.Is(cause, context.DeadlineExceeded) {
			log.Printf("Amazon page stuck at %s: %s", name, s.pageState())
		}
		return &stepNotRun{step: name, message: fmt.Sprintf("waiting for %s: %v", name, cause), cause: cause, maybeRan: maybeRan}
	}
	for {
		doc, err := p.Evaluate(rod.Eval("() => document").ByObject())
		if err != nil {
			if ctx.Err() != nil {
				return "", timedOut(ctx.Err(), false)
			}
			return "", &stepNotRun{step: name, message: fmt.Sprintf("cannot access %s page", name), cause: err}
		}
		remaining := time.Until(deadline)
		if ctx.Err() != nil {
			_ = p.Release(doc)
			return "", timedOut(ctx.Err(), false)
		}
		result, err := p.Evaluate(rod.Eval(script, state, remaining.Milliseconds()).This(doc).ByObject())
		_ = p.Release(doc)
		if err != nil {
			if ctx.Err() != nil {
				return "", timedOut(ctx.Err(), true)
			}
			if errors.As(err, new(*rod.ObjectNotFoundError)) || errors.Is(err, cdp.ErrObjNotFound) {
				continue
			}
			return "", newStepFailure(name, err)
		}
		if result.Subtype != proto.RuntimeRemoteObjectSubtypePromise {
			return result.Value.Str(), nil
		}
		event, err := (proto.RuntimeAwaitPromise{PromiseObjectID: result.ObjectID, ReturnByValue: true}).Call(p)
		_ = p.Release(result)
		if ctx.Err() != nil {
			return "", timedOut(ctx.Err(), false)
		}
		if err != nil {
			if errors.Is(err, cdp.ErrCtxDestroyed) || errors.Is(err, cdp.ErrCtxNotFound) || errors.Is(err, cdp.ErrObjNotFound) {
				continue
			}
			return "", &stepNotRun{step: name, message: fmt.Sprintf("cannot observe %s page", name), cause: err}
		}
		if event.ExceptionDetails != nil {
			return "", &stepFailure{step: name, thrown: true}
		}
		if !event.Result.Value.Bool() {
			return "", timedOut(context.DeadlineExceeded, false)
		}
	}
}

const (
	defaultOrigin  = "https://www.amazon.ca"
	profileLock    = ".browser.lock"
	BaseTimeout    = 2 * time.Minute
	PerLineTimeout = time.Minute
	cartPath       = "/gp/cart/view.html"
	addressStep    = "address"
	cardStep       = "card"
	editAction     = "edit"
)

func OrderTimeout(lines int) time.Duration {
	if lines < 0 {
		lines = 0
	}
	return BaseTimeout + time.Duration(lines)*PerLineTimeout
}

func timeoutLimit(set time.Duration, lines int) time.Duration {
	return valueOr(set, OrderTimeout(lines))
}

type cartIncrementTarget struct {
	cartRowRef
	Want int `json:"want"`
}

func claimedUnits(own ownedRow, quantity int) int {
	if own.Pending == 0 {
		return own.Units
	}
	switch quantity {
	case own.Units + own.Base + own.Pending:
		return own.Units + own.Pending
	case own.Units + own.Base:
		return own.Units
	default:
		return 0
	}
}

type cartDecrementTarget struct {
	cartRowRef
	Remaining int `json:"remaining"`
}

func (s *session) clearCart(ctx context.Context) error {
	if len(s.owned) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.clear, len(s.lines)))
	defer cancel()
	previous := s.page
	s.page = s.page.Context(ctx)
	defer func() { s.page = previous }()
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	before, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	byID := make(map[string]cartRow, len(before))
	for _, row := range before {
		byID[row.ID] = row
	}
	var failures []error
	for index, own := range s.owned {
		row, ok := byID[own.RowID]
		if !ok {
			continue
		}
		if index > 0 {
			if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if err := s.removeOwnedUnits(own, row); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		rereadCtx, rereadCancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.clear, len(s.lines)))
		defer rereadCancel()
		s.page = s.page.Context(rereadCtx)
		if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
			failures = append(failures, err)
			return errors.Join(failures...)
		}
		after, err := s.cartSnapshot(rereadCtx)
		if err != nil {
			failures = append(failures, err)
			return errors.Join(failures...)
		}
		if still := leftoverASINs(before, after, s.owned); len(still) > 0 {
			return &cartLeftover{ASINs: still, Err: errors.Join(failures...)}
		}
		return nil
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	after, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	// Amazon hides a deleted row before it saves the change, so a quick reload can still show it.
	for range clearRereads {
		if len(leftoverASINs(before, after, s.owned)) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(clearRereadWait):
		}
		if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
			return err
		}
		if after, err = s.cartSnapshot(ctx); err != nil {
			return err
		}
	}
	return verifyCleared(before, after, s.owned)
}

func (s *session) removeOwnedUnits(own ownedRow, row cartRow) error {
	claimed := claimedUnits(own, row.Quantity)
	if claimed == 0 {
		return nil
	}
	if row.Quantity <= claimed {
		value, err := json.Marshal(cartRowRef{own.RowID})
		if err != nil {
			return err
		}
		_, err = s.stepArg("cartRemoveRow", string(value))
		return err
	}
	value, err := json.Marshal(cartDecrementTarget{cartRowRef{own.RowID}, row.Quantity - claimed})
	if err != nil {
		return err
	}
	_, err = s.stepArg("cartDecrement", string(value))
	return err
}

type cartLeftover struct {
	ASINs []string
	Err   error
}

func (e *cartLeftover) Error() string {
	return e.Err.Error()
}

func (e *cartLeftover) Unwrap() error {
	return e.Err
}

func leftoverASINs(before, after []cartRow, owned []ownedRow) []string {
	beforeByID := make(map[string]cartRow, len(before))
	for _, row := range before {
		beforeByID[row.ID] = row
	}
	afterByID := make(map[string]cartRow, len(after))
	for _, row := range after {
		afterByID[row.ID] = row
	}
	seen := make(map[string]bool, len(owned))
	var still []string
	record := func(asin string) {
		if !seen[asin] {
			seen[asin] = true
			still = append(still, asin)
		}
	}
	for _, own := range owned {
		original, existed := beforeByID[own.RowID]
		got, present := afterByID[own.RowID]
		if !present {
			continue
		}
		claimed := claimedUnits(own, original.Quantity)
		if !existed || claimed == 0 || original.Quantity <= claimed || got.Quantity != original.Quantity-claimed {
			record(own.ASIN)
		}
	}
	return still
}

func verifyCleared(before, after []cartRow, owned []ownedRow) error {
	still := leftoverASINs(before, after, owned)
	if len(still) > 0 {
		return &cartLeftover{
			ASINs: still,
			Err:   fmt.Errorf("%w: item %s is still in the active cart", errVerification, strings.Join(still, ", ")),
		}
	}
	return nil
}

func (s *session) ownedASINs() []string {
	seen := make(map[string]bool, len(s.owned))
	var asins []string
	for _, own := range s.owned {
		if !seen[own.ASIN] {
			seen[own.ASIN] = true
			asins = append(asins, own.ASIN)
		}
	}
	return asins
}

type cartNotCleared struct {
	ASINs []string
	Err   error
}

func (e *cartNotCleared) Error() string {
	return fmt.Sprintf("%v %s: %v", errCartNotCleared, strings.Join(e.ASINs, ", "), e.Err)
}

func (e *cartNotCleared) Unwrap() []error {
	return []error{errCartNotCleared, e.Err}
}

type savedCart struct {
	rows     []savedCartRow
	original []string
}

func (s *session) releaseCart(ctx context.Context, remembered []string, saved savedCart, err error) error {
	if cleanupErr := s.clearCart(ctx); cleanupErr != nil {
		asins := s.ownedASINs()
		var leftover *cartLeftover
		if errors.As(cleanupErr, &leftover) && len(leftover.ASINs) > 0 {
			asins = leftover.ASINs
		}
		err = errors.Join(err, &cartNotCleared{ASINs: asins, Err: cleanupErr})
	}
	return s.restoreCart(ctx, remembered, saved, err)
}

func (s *session) restoreCart(ctx context.Context, remembered []string, saved savedCart, err error) error {
	restoreCtx, restoreCancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.restore, len(s.lines)))
	defer restoreCancel()
	if restoreErr := s.cartRestore(restoreCtx, remembered); restoreErr != nil {
		err = errors.Join(err, fmt.Errorf("%w: %w", errCartNotRestored, restoreErr))
	}
	moveCtx, moveCancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.moveBack, len(s.lines)))
	defer moveCancel()
	kept, moveErr := s.cartMoveBack(moveCtx, saved)
	if len(kept) > 0 {
		err = errors.Join(err, &keptSavedRows{ASINs: kept})
	}
	if moveErr != nil {
		err = errors.Join(err, moveErr)
	}
	return err
}

var (
	orderID   = regexp.MustCompile(`^[0-9]{3}-[0-9]{7}-[0-9]{7}$`)
	productID = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	// ErrAddressUnmatched means the requested address fits no saved address, or several.
	ErrAddressUnmatched = errors.New("no single saved address matches")
	// ErrPageStuck means an Amazon page did not get ready in time.
	ErrPageStuck         = errors.New("Amazon page did not get ready")
	errProfileLocked     = errors.New("Hexium profile is in use by another amazon-share process")
	errCartNotCleared    = errors.New("shared cart still holds item")
	errCartNotRestored   = errors.New("cart selection not restored")
	errSavedNotRestored  = errors.New("saved cart rows not restored")
	errSavedUnidentified = errors.New("saved cart row not identified")
	errVerification      = errors.New("verification")
	errCartMayHold       = errors.New("cart may still hold item")
	errQuoteRequired     = errors.New("confirmed quote required")
	errNotSubmitted      = errors.New("purchase not submitted")
	errStepNotRun        = errors.New("step action not run")
	errOutsideRowTicked  = fmt.Errorf("%w: a cart row outside the order is ticked before submit", errVerification)
	errOrderRowQuantity  = fmt.Errorf("%w: an order row has another quantity before submit", errVerification)
	errOrderRowUnticked  = fmt.Errorf("%w: an order row is not ticked before submit", errVerification)
)

type checkoutAction bool

const (
	quoteOnly     checkoutAction = false
	purchaseOrder checkoutAction = true
)

func (b *Browser) Place(ctx context.Context, pair Pair, lines []Line, confirmed Quote) (string, error) {
	if confirmed.TotalCents <= 0 || len(confirmed.Shipments) == 0 {
		return "", errQuoteRequired
	}
	choices := make([]Choice, 0, len(confirmed.Shipments))
	for _, shipment := range confirmed.Shipments {
		if len(shipment.Options) == 0 && shipment.Selected.Label == "" {
			continue
		}
		choices = append(choices, Choice{ASINs: shipment.ASINs, Option: shipment.Selected})
	}
	if !ValidChoices(lines, choices) {
		return "", errors.New("invalid order parameters")
	}
	if err := confirmed.Match(choices); err != nil {
		return "", fmt.Errorf("%w: %w", errVerification, err)
	}
	return b.checkout(ctx, &pair, lines, choices, confirmed.Shipments, confirmed.TotalCents, purchaseOrder)
}

func (b *Browser) Quote(ctx context.Context, pair Pair, lines []Line, choices []Choice) (Quote, error) {
	value, err := b.checkout(ctx, &pair, lines, choices, nil, 0, quoteOnly)
	if err != nil {
		return Quote{}, err
	}
	var quote Quote
	if err := json.Unmarshal([]byte(value), &quote); err != nil {
		return Quote{}, fmt.Errorf("%w: quote payload", errVerification)
	}
	quote.Address = pair.Address
	if err := quote.Match(choices); err != nil {
		return Quote{}, fmt.Errorf("%w: %w", errVerification, err)
	}
	return quote, nil
}

func (b *Browser) checkout(ctx context.Context, pair *Pair, lines []Line, choices []Choice, quoted []Shipment, maxTotalCents int, action checkoutAction) (string, error) {
	if !ValidLines(lines) || pair.Address == "" || pair.Card == "" || !ValidChoices(lines, choices) {
		return "", errors.New("invalid order parameters")
	}
	p, err := b.openTab(ctx, b.origin+cartPath)
	if err != nil {
		return "", err
	}
	s := session{page: p, browser: b, pair: *pair, lines: lines, choices: choices, quoted: quoted, maxTotalCents: maxTotalCents, findAddress: action == quoteOnly}
	defer s.close()
	saved, err := s.cartSave(ctx)
	if err != nil {
		return "", s.restoreCart(ctx, nil, saved, err)
	}
	for _, line := range lines {
		if err = s.addLine(ctx, line); err != nil {
			return "", s.releaseCart(ctx, nil, saved, err)
		}
	}
	remembered, err := s.cartSelect(ctx)
	if err != nil {
		return "", s.releaseCart(ctx, remembered, saved, err)
	}
	quote, err := s.review()
	pair.Address = s.pair.Address
	if err != nil {
		return "", s.releaseCart(ctx, remembered, saved, err)
	}
	if err := s.cartTicksOwned(ctx); err != nil {
		return "", s.releaseCart(ctx, remembered, saved, errors.Join(errNotSubmitted, err))
	}
	if action == quoteOnly {
		if err := s.releaseCart(ctx, remembered, saved, nil); err != nil {
			return "", err
		}
		return quote, nil
	}
	id, err := s.submit()
	if errors.Is(err, errNotSubmitted) {
		return "", s.releaseCart(ctx, remembered, saved, err)
	}
	if err != nil {
		return "", s.restoreCart(ctx, remembered, saved, err)
	}
	if restoreErr := s.restoreCart(ctx, remembered, saved, nil); restoreErr != nil {
		log.Printf("Order placed, but %v", restoreErr)
	}
	return id, nil
}

func (s *session) addLine(ctx context.Context, line Line) error {
	before, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]int, len(before))
	for _, row := range before {
		known[row.ID] = row.Quantity
	}
	if err := s.page.Navigate(s.browser.origin + "/dp/" + line.ASIN); err != nil {
		return err
	}
	if err := s.addItem(line.Item); err != nil {
		return errors.Join(err, s.recordAdded(ctx, line.ASIN, known))
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return errors.Join(err, s.recordAdded(ctx, line.ASIN, known))
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return errors.Join(err, s.recordAdded(ctx, line.ASIN, known))
	}
	if err := s.claimAdded(rows, line.ASIN, known); err != nil {
		return err
	}
	return s.raiseQuantity(ctx, line, len(s.owned)-1)
}

func (s *session) claimAdded(rows []cartRow, asin string, known map[string]int) error {
	own, added, err := identifyAdded(rows, asin, known)
	if added {
		s.owned = append(s.owned, own)
	}
	if err != nil && !added {
		return errors.Join(err, &cartMayHold{ASIN: asin})
	}
	return err
}

func identifyAdded(rows []cartRow, asin string, known map[string]int) (ownedRow, bool, error) {
	var fresh, merged []cartRow
	for _, row := range rows {
		if row.ASIN != asin {
			continue
		}
		if known[row.ID] == 0 {
			fresh = append(fresh, row)
		} else if row.Quantity == known[row.ID]+1 {
			merged = append(merged, row)
		}
	}
	if len(fresh) == 1 {
		return ownedRow{cartRowRef: cartRowRef{fresh[0].ID}, ASIN: asin, Units: 1}, true, nil
	}
	if len(fresh) == 0 && len(merged) == 1 {
		return ownedRow{cartRowRef: cartRowRef{merged[0].ID}, ASIN: asin, Units: 1}, true, &cartMerged{ASIN: asin}
	}
	return ownedRow{}, false, fmt.Errorf("%w: want one new cart line of %s, got %d", errVerification, asin, len(fresh))
}

func (s *session) recordAdded(ctx context.Context, asin string, known map[string]int) error {
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.order, len(s.lines)))
	defer cancel()
	previous := s.page
	s.page = s.page.Context(loadCtx)
	defer func() { s.page = previous }()
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return errors.Join(err, &cartMayHold{ASIN: asin})
	}
	rows, err := s.cartSnapshot(loadCtx)
	if err != nil {
		return errors.Join(err, &cartMayHold{ASIN: asin})
	}
	return s.claimAdded(rows, asin, known)
}

type cartMayHold struct {
	ASIN string
}

func (e *cartMayHold) Error() string {
	return fmt.Sprintf("%v: %s", errCartMayHold, e.ASIN)
}

func (e *cartMayHold) Unwrap() error {
	return errCartMayHold
}

type cartMerged struct {
	ASIN string
}

func (e *cartMerged) Error() string {
	return fmt.Sprintf("%v: adding %s merged into an existing cart line", errVerification, e.ASIN)
}

func (e *cartMerged) Unwrap() error {
	return errVerification
}

func (s *session) raiseQuantity(ctx context.Context, line Line, index int) error {
	own := &s.owned[index]
	if own.Units >= line.Quantity {
		return nil
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	base := -1
	for _, row := range rows {
		if row.ID == own.RowID && row.ASIN == line.ASIN && row.Quantity >= own.Units {
			base = row.Quantity - own.Units
		}
	}
	if base < 0 {
		return fmt.Errorf("%w: cart line of %s does not hold the added units", errVerification, line.ASIN)
	}
	for own.Units < line.Quantity {
		own.Base = base
		own.Pending++
		value, err := json.Marshal(cartIncrementTarget{cartRowRef{own.RowID}, own.Units + own.Base + own.Pending})
		if err != nil {
			return err
		}
		if _, err := s.stepArg("cartIncrement", string(value)); err != nil {
			return err
		}
		own.Units++
		own.Pending = 0
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	rows, err = s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	var matching []cartRow
	for _, row := range rows {
		if row.ASIN == line.ASIN {
			matching = append(matching, row)
		}
	}
	if len(matching) != 1 || matching[0].ID != s.owned[index].RowID || matching[0].Quantity != line.Quantity {
		return fmt.Errorf("%w: cart line of %s did not reach quantity %d", errVerification, line.ASIN, line.Quantity)
	}
	return nil
}

func (s *session) addItem(item Item) error {
	if item.AcceptTerms || len(item.Variant) > 0 {
		if _, err := s.configure(item, true); err != nil {
			return err
		}
	}
	if item.AcceptTerms {
		return s.page.Navigate(s.browser.origin + cartPath)
	}
	_, err := s.stepArg("add", item.ASIN)
	return err
}

// AddressError reports a requested address that fits no saved address, or several.
type AddressError struct {
	Matches []string
	Saved   int
}

// Error leaves out the addresses because errors are logged.
func (e *AddressError) Error() string {
	return fmt.Sprintf("%v: %d of %d fit", ErrAddressUnmatched, len(e.Matches), e.Saved)
}

func (e *AddressError) Unwrap() error { return ErrAddressUnmatched }

func (s *session) resolveAddress() error {
	value, err := s.step("addressFind")
	if err != nil {
		return err
	}
	var found struct {
		Address string
		Matches []string
		Saved   int
	}
	if err := json.Unmarshal([]byte(value), &found); err != nil {
		return fmt.Errorf("%w: saved address list", errVerification)
	}
	if found.Address == "" {
		return &AddressError{Matches: found.Matches, Saved: found.Saved}
	}
	s.pair.Address = found.Address
	return nil
}

func (s *session) review() (string, error) {
	for _, step := range []string{"checkout", addressStep, cardStep} {
		action, err := s.step(step)
		if err != nil {
			return "", err
		}
		if action == editAction {
			find := step == addressStep && s.findAddress
			if find {
				if err := s.resolveAddress(); err != nil {
					return "", err
				}
			}
			for _, suffix := range []string{"Choose", "Apply", "Verify"} {
				result, err := s.step(step + suffix)
				if err != nil {
					return "", err
				}
				if find && suffix == "Verify" && result != "ok" {
					s.pair.Address = result
				}
			}
		}
	}
	return s.step("preview")
}

func (s *session) cartTicksOwned(ctx context.Context) error {
	p, err := s.browser.openTab(ctx, s.browser.origin+cartPath)
	if err != nil {
		return fmt.Errorf("%w: cart unreadable before submit: %w", errVerification, err)
	}
	tab := *s
	tab.page = p
	defer tab.close()
	rows, err := tab.cartSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("%w: cart unreadable before submit: %w", errVerification, err)
	}
	return checkTicksOwned(rows, s.owned)
}

func checkTicksOwned(rows []cartRow, owned []ownedRow) error {
	want := make(map[string]int, len(owned))
	for _, own := range owned {
		want[own.RowID] = own.Units
	}
	for _, row := range rows {
		if !row.Ticked {
			continue
		}
		units, ok := want[row.ID]
		if !ok {
			return errOutsideRowTicked
		}
		if units != row.Quantity {
			return errOrderRowQuantity
		}
		delete(want, row.ID)
	}
	if len(want) > 0 {
		return errOrderRowUnticked
	}
	return nil
}

func (s *session) submit() (string, error) {
	if _, err := s.step("submit"); err != nil {
		if errors.Is(err, errStepNotRun) {
			return "", errors.Join(errNotSubmitted, err)
		}
		return "", err
	}
	id, err := s.step("confirmation")
	if err != nil || !orderID.MatchString(id) {
		return "", errors.New("cannot confirm purchase")
	}
	return id, nil
}

type ShipmentStatus struct {
	Status string `json:"status"`
	Timing string `json:"timing,omitempty"`
}

type Tracking []ShipmentStatus

func (t Tracking) Status() string {
	if len(t) == 0 {
		return ""
	}
	mixed, terminal := false, true
	for _, shipment := range t {
		mixed = mixed || shipment.Status != t[0].Status
		terminal = terminal && (shipment.Status == "delivered" || shipment.Status == "cancelled")
	}
	if !mixed {
		return t[0].Status
	}
	if terminal {
		return "partially_delivered"
	}
	return ""
}

func (b *Browser) Status(ctx context.Context, pair Pair, amazonID string) (string, error) {
	tracking, err := b.Track(ctx, pair, amazonID)
	if err == nil && tracking.Status() == "" {
		return "", errors.New("mixed shipment states")
	}
	return tracking.Status(), err
}

func (b *Browser) Track(ctx context.Context, pair Pair, amazonID string) (Tracking, error) {
	if !orderID.MatchString(amazonID) || pair.Card == "" {
		return nil, errors.New("invalid tracking parameters")
	}
	p, err := b.openTab(ctx, b.origin+"/gp/your-account/order-details?orderID="+amazonID)
	if err != nil {
		return nil, err
	}
	s := session{page: p, browser: b, pair: pair, order: amazonID}
	defer s.close()
	value, err := s.step("status")
	if err != nil {
		return nil, err
	}
	var tracking Tracking
	if json.Unmarshal([]byte(value), &tracking) != nil || len(tracking) == 0 {
		return nil, errors.New("missing shipment status")
	}
	for _, shipment := range tracking {
		switch shipment.Status {
		case "ordered", "arriving", "shipped", "out_for_delivery", "delivered", "cancelled", "delayed":
		default:
			return nil, errors.New("unrecognized order status")
		}
	}
	return tracking, nil
}
