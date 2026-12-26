package amazon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestCheckoutWait(t *testing.T) {
	for _, tt := range []struct{ name, change string }{
		{"idle document", ""},
		{"synchronous mutation", `document.body.insertAdjacentHTML("beforeend", '<div id="order-number">123-1234567-7654321</div>')`},
		{"navigation", `location.href="/done"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := testBrowser(t)
			useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/done" {
					io.WriteString(w, `<div id="order-number">123-1234567-7654321</div>`)
					return
				}
				io.WriteString(w, `<!doctype html><body><script>
                    window.reads=0
                    const query=document.querySelectorAll.bind(document)
                    document.querySelectorAll=selector=>{
                        const found=query(selector)
                        if (selector.startsWith('#order-number') && ++window.reads===1) {
                            `+tt.change+`
                        }
                        return found
                    }
                </script>`)
			}))
			page := b.client.MustPage(b.origin)
			defer page.MustClose()
			page.MustWaitLoad()
			if tt.change == "" {
				b.limits.step = 750 * time.Millisecond
			}
			s := session{browser: b, page: page}
			got, err := s.step("confirmation")
			if tt.change != "" {
				if err != nil || got != "123-1234567-7654321" {
					t.Fatalf("got %q, %v", got, err)
				}
				return
			}
			if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errStepNotRun) {
				t.Fatalf("want timeout before action, got %v", err)
			}
			if reads := page.MustEval("()=>window.reads").Int(); reads != 1 {
				t.Fatalf("idle document read %d times", reads)
			}
		})
	}
}
