package nildatest

import (
	"context"
	"net/http"
	"testing"

	"github.com/nilda-dev/plugin-sdk"
)

// A consumer reads its own session by the key it asked under, asking for no payment; another's key and an unknown one
// are both "no such session".
func TestAConsumerReadsItsSessionByItsKey(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	const key = "order 7/try=1&x"
	s, err := w.shopAPI.CreateSession(ctx, key, params())
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.shopAPI.SessionByKey(ctx, key)
	if err != nil || got.ID != s.ID || got.Status != s.Status {
		t.Fatalf("by its key: %+v, %v", got, err)
	}
	other, _, srv := w.pay.Core("blog", "payment_session")
	defer srv.Close()
	for name, ask := range map[string]func() (nilda.PaymentSession, error){
		"an unknown key": func() (nilda.PaymentSession, error) { return w.shopAPI.SessionByKey(ctx, "order-8") },
		"another's key":  func() (nilda.PaymentSession, error) { return other.API().Payments().SessionByKey(ctx, key) },
	} {
		if _, err := ask(); httpStatus(t, err) != http.StatusNotFound {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(w.pay.Sessions()); n != 1 {
		t.Fatalf("reading made %d sessions", n)
	}
}
