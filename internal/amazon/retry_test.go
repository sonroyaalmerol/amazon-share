package amazon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryable(t *testing.T) {
	stuck := &stepNotRun{step: "preview", message: "waiting for preview", cause: context.DeadlineExceeded}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"slow page", stuck, true},
		{"failed check", &stepFailure{step: "preview"}, false},
		{"unknown address", &AddressError{Saved: 2}, false},
		{"units left in cart", errors.Join(stuck, &cartNotCleared{ASINs: []string{"B012345678"}, Err: stuck}), false},
		{"units maybe in cart", errors.Join(stuck, &cartMayHold{ASIN: "B012345678"}), false},
		{"other items not restored", errors.Join(stuck, errCartNotRestored), false},
		{"saved items not restored", errors.Join(stuck, &keptSavedRows{ASINs: []string{"B012345678"}}), false},
	} {
		if got := Retryable(tc.err); got != tc.want {
			t.Errorf("%s: retryable %t", tc.name, got)
		}
	}
	if timeoutFor("cartSave") != 15*time.Second || timeoutFor("preview") != 45*time.Second || timeoutFor("addressApply") != 45*time.Second {
		t.Error("wrong page timeouts")
	}
}
