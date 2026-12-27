package amazon

import (
	"context"
	"errors"
	"log"
)

type checkoutReview struct {
	quote    Quote
	snapshot string
}

type approvedReview string

func (r checkoutReview) approve(lines []Line, choices []Choice, confirmed *Quote) (approvedReview, error) {
	if err := verifyReview(r.quote, lines, choices, confirmed); err != nil {
		return "", err
	}
	if err := verifyCharges(r.quote); err != nil {
		return "", err
	}
	if confirmed == nil {
		return "", nil
	}
	if r.snapshot == "" {
		return "", errVerification
	}
	return approvedReview(r.snapshot), nil
}

type checkoutSession interface {
	cartSave(context.Context) (savedCart, error)
	addLine(context.Context, Line) error
	cartSelect(context.Context) ([]string, error)
	review() (checkoutReview, error)
	cartTicksOwned(context.Context) error
	submit(approvedReview) (string, error)
	releaseCart(context.Context, []string, savedCart, error) error
	restoreCart(context.Context, []string, savedCart, error) error
}

type checkoutResult struct {
	quote Quote
	id    string
}

func runCheckout(ctx context.Context, s checkoutSession, lines []Line, choices []Choice, confirmed *Quote) (checkoutResult, error) {
	saved, err := s.cartSave(ctx)
	if err != nil {
		return checkoutResult{}, s.restoreCart(ctx, nil, saved, err)
	}
	for _, line := range lines {
		if err = s.addLine(ctx, line); err != nil {
			return checkoutResult{}, s.releaseCart(ctx, nil, saved, err)
		}
	}
	remembered, err := s.cartSelect(ctx)
	if err != nil {
		return checkoutResult{}, s.releaseCart(ctx, remembered, saved, err)
	}
	review, err := s.review()
	if err != nil {
		return checkoutResult{}, s.releaseCart(ctx, remembered, saved, err)
	}
	approved, err := review.approve(lines, choices, confirmed)
	if err != nil {
		return checkoutResult{}, s.releaseCart(ctx, remembered, saved, err)
	}
	if err := s.cartTicksOwned(ctx); err != nil {
		return checkoutResult{}, s.releaseCart(ctx, remembered, saved, errors.Join(errNotSubmitted, err))
	}
	if confirmed == nil {
		if err := s.releaseCart(ctx, remembered, saved, nil); err != nil {
			return checkoutResult{}, err
		}
		return checkoutResult{quote: review.quote}, nil
	}
	id, err := s.submit(approved)
	if errors.Is(err, errNotSubmitted) {
		return checkoutResult{}, s.releaseCart(ctx, remembered, saved, err)
	}
	if err != nil {
		return checkoutResult{}, s.restoreCart(ctx, remembered, saved, err)
	}
	if restoreErr := s.restoreCart(ctx, remembered, saved, nil); restoreErr != nil {
		log.Printf("Order placed, but %v", restoreErr)
	}
	return checkoutResult{id: id}, nil
}
