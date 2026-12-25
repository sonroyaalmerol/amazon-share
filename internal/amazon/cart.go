package amazon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type cartRow struct {
	ID       string `json:"id"`
	ASIN     string `json:"asin"`
	Quantity int    `json:"quantity"`
	Ticked   bool   `json:"ticked"`
}

type savedRow struct {
	ID       string `json:"id"`
	ASIN     string `json:"asin"`
	Quantity int    `json:"quantity"`
}

type savedCartRow struct {
	ASIN     string
	Quantity int
	Ticked   bool
	SavedID  string
}

type cartTickTarget struct {
	RowID  string `json:"row_id"`
	Ticked bool   `json:"ticked"`
}

func (s *session) lineASINs() map[string]bool {
	asins := make(map[string]bool, len(s.lines))
	for _, line := range s.lines {
		asins[line.ASIN] = true
	}
	return asins
}

func (s *session) cartSnapshot(ctx context.Context) ([]cartRow, error) {
	s.page = s.page.Context(ctx)
	value, err := s.step("cartSnapshot")
	if err != nil {
		return nil, err
	}
	var rows []cartRow
	if err := json.Unmarshal([]byte(value), &rows); err != nil {
		return nil, fmt.Errorf("failed cartSnapshot %w", errVerification)
	}
	return rows, nil
}

func (s *session) cartSavedSnapshot(ctx context.Context) ([]savedRow, error) {
	s.page = s.page.Context(ctx)
	value, err := s.step("cartSaved")
	if err != nil {
		return nil, err
	}
	var rows []savedRow
	if err := json.Unmarshal([]byte(value), &rows); err != nil {
		return nil, fmt.Errorf("failed cartSaved %w", errVerification)
	}
	return rows, nil
}

func (s *session) cartSave(ctx context.Context) (savedCart, error) {
	s.page = s.page.Context(ctx)
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return savedCart{}, err
	}
	asins := s.lineASINs()
	var result savedCart
	for _, row := range rows {
		if asins[row.ASIN] {
			result.original = append(result.original, row.ID)
		}
	}
	attempted := make(map[string]bool, len(rows))
	for {
		next := ""
		var row cartRow
		for _, candidate := range rows {
			if asins[candidate.ASIN] && !attempted[candidate.ID] {
				next = candidate.ID
				row = candidate
				break
			}
		}
		if next == "" {
			break
		}
		attempted[next] = true
		before, err := s.cartSavedSnapshot(ctx)
		if err != nil {
			return result, err
		}
		_, saveErr := s.stepArg("cartSave", next)
		updated, resolved, resolveErr := s.resolveSavedRow(ctx, before, row)
		if resolved.SavedID != "" {
			result.rows = append(result.rows, resolved)
		}
		if saveErr != nil {
			if resolved.SavedID == "" {
				return result, errors.Join(saveErr, &unidentifiedSavedRow{ASIN: row.ASIN, Err: resolveErr})
			}
			return result, saveErr
		}
		if resolveErr != nil {
			return result, &unidentifiedSavedRow{ASIN: row.ASIN, Err: resolveErr}
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		rows = updated
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return result, err
	}
	return result, s.cartLineGone(ctx)
}

func (s *session) resolveSavedRow(ctx context.Context, before []savedRow, row cartRow) ([]cartRow, savedCartRow, error) {
	resolveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeoutLimit(s.browser.limits.order, len(s.lines)))
	defer cancel()
	previous := s.page
	s.page = s.page.Context(resolveCtx)
	defer func() { s.page = previous }()
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return nil, savedCartRow{}, fmt.Errorf("%w: saved item %s could not reload the cart: %w", errVerification, row.ASIN, err)
	}
	rows, err := s.cartSnapshot(resolveCtx)
	if err != nil {
		return nil, savedCartRow{}, fmt.Errorf("%w: saved item %s could not read the cart: %w", errVerification, row.ASIN, err)
	}
	after, err := s.cartSavedSnapshot(resolveCtx)
	if err != nil {
		return nil, savedCartRow{}, fmt.Errorf("%w: saved item %s could not read saved rows: %w", errVerification, row.ASIN, err)
	}
	added := addedRowIDs(before, after, savedRowKey, row.ASIN)
	if len(added) != 1 {
		return nil, savedCartRow{}, fmt.Errorf("%w: saving %s added %d saved rows", errVerification, row.ASIN, len(added))
	}
	return rows, savedCartRow{ASIN: row.ASIN, Quantity: row.Quantity, Ticked: row.Ticked, SavedID: added[0]}, nil
}

func addedRowIDs[T any](before, after []T, key func(T) (id, asin string), asin string) []string {
	known := make(map[string]bool, len(before))
	for _, row := range before {
		id, _ := key(row)
		known[id] = true
	}
	var added []string
	for _, row := range after {
		id, rowASIN := key(row)
		if !known[id] && rowASIN == asin {
			added = append(added, id)
		}
	}
	return added
}

func savedRowKey(row savedRow) (string, string) { return row.ID, row.ASIN }

func activeRowKey(row cartRow) (string, string) { return row.ID, row.ASIN }

func (s *session) cartLineGone(ctx context.Context) error {
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	asins := s.lineASINs()
	for _, row := range rows {
		if asins[row.ASIN] {
			return fmt.Errorf("%w: item %s is still in the active cart", errVerification, row.ASIN)
		}
	}
	return nil
}

func (s *session) cartSelected() error {
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	_, err := s.step("cartSelected")
	return err
}

func (s *session) cartSelect(ctx context.Context) ([]string, error) {
	s.page = s.page.Context(ctx)
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	ours := make(map[string]bool, len(s.owned))
	for _, own := range s.owned {
		ours[own.RowID] = true
	}
	var remembered []string
	for _, row := range rows {
		if row.Ticked && !ours[row.ID] {
			remembered = append(remembered, row.ID)
		}
	}
	if _, err := s.step("cartSelect"); err != nil {
		return remembered, err
	}
	if err := s.cartSelected(); err != nil {
		return remembered, err
	}
	return remembered, nil
}

func (s *session) resetTicks() error {
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	_, err := s.step("cartReset")
	return err
}

func (s *session) cartRestore(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	s.page = s.page.Context(ctx)
	if err := s.resetTicks(); err != nil {
		return err
	}
	value, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if _, err := s.stepArg("cartRestore", string(value)); err != nil {
		return err
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	after, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	ticked := make(map[string]bool, len(after))
	for _, row := range after {
		ticked[row.ID] = row.Ticked
	}
	for _, id := range ids {
		if state, ok := ticked[id]; ok && !state {
			return fmt.Errorf("%w: cart selection was not restored", errVerification)
		}
	}
	return nil
}

func (s *session) cartMoveBack(ctx context.Context, saved savedCart) ([]string, error) {
	s.page = s.page.Context(ctx)
	if len(saved.rows) == 0 {
		return nil, nil
	}
	var kept []string
	var failed []string
	var errs []error
	if err := s.resetTicks(); err != nil {
		errs = append(errs, fmt.Errorf("cart tick reset: %w", err))
	}
	restored := make(map[string]bool, len(saved.original))
	for _, row := range saved.rows {
		if err := s.moveSavedRow(ctx, row, saved.original, restored, &kept); err != nil {
			failed = append(failed, row.ASIN)
			errs = append(errs, err)
		}
	}
	if len(failed) > 0 {
		errs = append(errs, &unrestoredRows{ASINs: failed})
	}
	return kept, errors.Join(errs...)
}

type keptSavedRows struct {
	ASINs []string
}

func (e *keptSavedRows) Error() string {
	return fmt.Sprintf("%v: kept in Save for later while in the active cart: %s", errSavedNotRestored, strings.Join(e.ASINs, ", "))
}

func (e *keptSavedRows) Unwrap() error {
	return errSavedNotRestored
}

type unrestoredRows struct {
	ASINs []string
}

func (e *unrestoredRows) Error() string {
	return fmt.Sprintf("%v: %s", errSavedNotRestored, strings.Join(e.ASINs, ", "))
}

func (e *unrestoredRows) Unwrap() error {
	return errSavedNotRestored
}

type unidentifiedSavedRow struct {
	ASIN string
	Err  error
}

func (e *unidentifiedSavedRow) Error() string {
	return fmt.Sprintf("%v: saved item %s: %v", errSavedUnidentified, e.ASIN, e.Err)
}

func (e *unidentifiedSavedRow) Unwrap() []error {
	return []error{errSavedUnidentified, errVerification, e.Err}
}

func (s *session) moveSavedRow(ctx context.Context, row savedCartRow, original []string, restored map[string]bool, kept *[]string) error {
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return fmt.Errorf("saved item %s: %w", row.ASIN, err)
	}
	active, err := s.cartSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("saved item %s: %w", row.ASIN, err)
	}
	if activeASINOutside(active, row.ASIN, original, restored) {
		*kept = append(*kept, row.ASIN)
		return nil
	}
	_, moveErr := s.stepArg("cartMoveBack", row.SavedID)
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return errors.Join(moveErr, fmt.Errorf("saved item %s: %w", row.ASIN, err))
	}
	after, err := s.cartSnapshot(ctx)
	if err != nil {
		return errors.Join(moveErr, fmt.Errorf("saved item %s: %w", row.ASIN, err))
	}
	added := addedRowIDs(active, after, activeRowKey, row.ASIN)
	if len(added) != 1 {
		return errors.Join(moveErr, fmt.Errorf("%w: moving saved item %s back added %d active rows", errVerification, row.ASIN, len(added)))
	}
	id := added[0]
	restored[id] = true
	value, err := json.Marshal(cartTickTarget{RowID: id, Ticked: row.Ticked})
	if err != nil {
		return errors.Join(moveErr, err)
	}
	if _, err := s.stepArg("cartTickRow", string(value)); err != nil {
		return errors.Join(moveErr, fmt.Errorf("saved item %s: %w", row.ASIN, err))
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return errors.Join(moveErr, fmt.Errorf("saved item %s: %w", row.ASIN, err))
	}
	final, err := s.cartSnapshot(ctx)
	if err != nil {
		return errors.Join(moveErr, fmt.Errorf("saved item %s: %w", row.ASIN, err))
	}
	found := false
	for _, activeRow := range final {
		if activeRow.ID != id {
			continue
		}
		found = true
		if activeRow.ASIN != row.ASIN || activeRow.Quantity != row.Quantity || activeRow.Ticked != row.Ticked {
			return errors.Join(moveErr, fmt.Errorf("%w: moved back row %s did not keep its original state", errVerification, row.ASIN))
		}
	}
	if !found {
		return errors.Join(moveErr, fmt.Errorf("%w: moved back row %s is missing from the active cart", errVerification, row.ASIN))
	}
	return nil
}

func activeASINOutside(rows []cartRow, asin string, original []string, restored map[string]bool) bool {
	known := make(map[string]bool, len(original))
	for _, id := range original {
		known[id] = true
	}
	for _, row := range rows {
		if row.ASIN == asin && !known[row.ID] && !restored[row.ID] {
			return true
		}
	}
	return false
}
