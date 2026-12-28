package nilda

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A Core without the read answers 405 (it has the create at that path): the same "I do not know of one" as a key nothing
// was made under, so a plugin that asks before it gives up on a payment does what it did before.
func TestAnOlderCoreAnswersSessionByKeyAsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer srv.Close()
	_, err := newAPI(srv.URL, "t", nil).Payments().SessionByKey(context.Background(), "k")
	var api *APIError
	if !errors.As(err, &api) || !api.NotFound() {
		t.Fatalf("an older Core answered %v", err)
	}
}
