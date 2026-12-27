package amazon

import (
	"context"
	"errors"
	"testing"
)

type checkoutFixture struct {
	quote       Quote
	submitErr   error
	cartErr     error
	submissions int
	released    int
	restored    int
}

func (f *checkoutFixture) cartSave(context.Context) (savedCart, error)  { return savedCart{}, nil }
func (f *checkoutFixture) addLine(context.Context, Line) error          { return nil }
func (f *checkoutFixture) cartSelect(context.Context) ([]string, error) { return nil, nil }
func (f *checkoutFixture) review() (checkoutReview, error) {
	return checkoutReview{quote: f.quote, snapshot: "review"}, nil
}
func (f *checkoutFixture) cartTicksOwned(context.Context) error { return f.cartErr }
func (f *checkoutFixture) submit(approvedReview) (string, error) {
	f.submissions++
	if f.submitErr != nil {
		return "", f.submitErr
	}
	return "123-1234567-7654321", nil
}
func (f *checkoutFixture) releaseCart(_ context.Context, _ []string, _ savedCart, err error) error {
	f.released++
	return err
}
func (f *checkoutFixture) restoreCart(_ context.Context, _ []string, _ savedCart, err error) error {
	f.restored++
	return err
}

func TestCheckoutFlow(t *testing.T) {
	lines := singleLine("B000ABC123")
	confirmed := confirmedQuote(lines, 1210)
	unknown := errors.New("response lost")
	for _, tc := range []struct {
		name                         string
		confirmed                    *Quote
		total                        int
		cartErr, submitErr, wantErr  error
		attempts, released, restored int
	}{
		{"preview", nil, 1210, nil, nil, nil, 0, 1, 0},
		{"price increased", &confirmed, 1211, nil, nil, errVerification, 0, 1, 0},
		{"cart changed", &confirmed, 1210, errOutsideRowTicked, nil, errNotSubmitted, 0, 1, 0},
		{"confirmed", &confirmed, 1210, nil, nil, nil, 1, 0, 1},
		{"no click", &confirmed, 1210, nil, errNotSubmitted, errNotSubmitted, 1, 1, 0},
		{"unknown outcome", &confirmed, 1210, nil, unknown, unknown, 1, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := confirmedQuote(lines, tc.total)
			q.Items = []CheckoutItem{{ASIN: "B000ABC123", Quantity: 1}}
			f := checkoutFixture{quote: q, cartErr: tc.cartErr, submitErr: tc.submitErr}
			got, err := runCheckout(t.Context(), &f, lines, nil, tc.confirmed)
			if !errors.Is(err, tc.wantErr) || f.submissions != tc.attempts || f.released != tc.released || f.restored != tc.restored {
				t.Fatalf("got %v, submissions %d, released %d, restored %d", err, f.submissions, f.released, f.restored)
			}
			if (got.id != "") != (tc.confirmed != nil && err == nil) || (got.quote.TotalCents != 0) != (tc.confirmed == nil && err == nil) {
				t.Fatalf("unexpected checkout result %+v", got)
			}
		})
	}
}
