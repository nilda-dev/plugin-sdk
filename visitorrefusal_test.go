package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// A visitor tool's refusal reaches Core as the plugin's answer — its words, as before — and with its code beside them,
// wrapped or not; a code of another shape is dropped and the words still go; an error that is no refusal carries none.
func TestAVisitorToolsRefusalReachesCoreWithItsCode(t *testing.T) {
	answer := func(err error) error {
		tool := searchTool
		tool.Run = func(context.Context, VisitorCall) (any, error) { return nil, err }
		s := &pluginServer{handler: &recordingHandler{}, visitorRun: visitorRunners([]VisitorTool{tool})}
		payload, _ := json.Marshal(VisitorCall{Args: json.RawMessage(`{"query":"linen"}`), Path: "/shop"})
		_, got := s.HandleHook(context.Background(), &contract.HookRequest{Hook: VisitorToolHook("search_products"), Payload: payload})
		return got
	}
	for what, c := range map[string]struct {
		err        error
		code, said string
	}{
		"a refusal":           {RefuseVisitor("out_of_stock", "that size is sold out"), "out_of_stock", "that size is sold out"},
		"a wrapped refusal":   {fmt.Errorf("checking the size: %w", RefuseVisitor("out_of_stock", "sold out")), "out_of_stock", "checking the size: sold out"},
		"a code with a space": {RefuseVisitor("out of stock", "sold out"), "", "sold out"},
		"a capital code":      {RefuseVisitor("OutOfStock", "sold out"), "", "sold out"},
		"no code":             {RefuseVisitor("", "sold out"), "", "sold out"},
		"no refusal":          {errors.New("the catalogue did not answer"), "", "the catalogue did not answer"},
		"a pointer refusal":   {&VisitorRefusal{Code: "cart_expired", Message: "make a new basket"}, "cart_expired", "make a new basket"},
	} {
		err := answer(c.err)
		if status.Code(err) != codes.Unknown || status.Convert(err).Message() != c.said {
			t.Errorf("%s: sent as %v %q, want the plugin's answer %q", what, status.Code(err), status.Convert(err).Message(), c.said)
		}
		if got := VisitorRefusalCode(err); got != c.code {
			t.Errorf("%s: Core reads code %q, want %q", what, got, c.code)
		}
	}
	if VisitorRefusalCode(RefuseVisitor("cart_expired", "make a new basket")) != "cart_expired" || VisitorRefusalCode(nil) != "" {
		t.Error("the code read from the refusal itself")
	}
	// Another reason a status carries is not a visitor refusal's code.
	other, _ := status.New(codes.Unknown, "deferred").WithDetails(&errdetails.ErrorInfo{Reason: "deferred", Domain: "nilda.dev"})
	if VisitorRefusalCode(other.Err()) != "" {
		t.Error("a status with no refusal read as one")
	}
}
