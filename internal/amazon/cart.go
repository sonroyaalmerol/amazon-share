package amazon

import (
	"context"
	"encoding/json"
	"fmt"
)

type cartRow struct {
	ID       string `json:"id"`
	ASIN     string `json:"asin"`
	Quantity int    `json:"quantity"`
	Ticked   bool   `json:"ticked"`
}

func (s session) cartSnapshot(ctx context.Context) ([]cartRow, error) {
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

func (s session) cartSave(ctx context.Context) error {
	s.page = s.page.Context(ctx)
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	attempted := make(map[string]bool, len(rows))
	for {
		next := ""
		for _, row := range rows {
			if row.ASIN == s.asin && !attempted[row.ID] {
				next = row.ID
				break
			}
		}
		if next == "" {
			break
		}
		attempted[next] = true
		if _, err := s.stepArg("cartSave", next); err != nil {
			return err
		}
		if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
			return err
		}
		if rows, err = s.cartSnapshot(ctx); err != nil {
			return err
		}
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	return s.cartLineGone(ctx)
}

func (s session) cartLineGone(ctx context.Context) error {
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ASIN == s.asin {
			return fmt.Errorf("%w: item %s is still in the active cart", errVerification, s.asin)
		}
	}
	return nil
}

func (s session) cartSelect(ctx context.Context, id string) ([]string, error) {
	s.page = s.page.Context(ctx)
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	var remembered []string
	for _, row := range rows {
		if row.Ticked && row.ID != id {
			remembered = append(remembered, row.ID)
		}
	}
	if _, err := s.stepArg("cartSelect", id); err != nil {
		return remembered, err
	}
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return remembered, err
	}
	if _, err := s.stepArg("cartSelected", id); err != nil {
		return remembered, err
	}
	return remembered, nil
}

func (s session) cartRestore(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	s.page = s.page.Context(ctx)
	if err := s.page.Navigate(s.browser.origin + cartPath); err != nil {
		return err
	}
	if _, err := s.step("cartReset"); err != nil {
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
