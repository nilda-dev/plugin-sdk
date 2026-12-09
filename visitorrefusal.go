package nilda

import (
	"errors"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A VISITOR TOOL'S "NO", WITH A CODE A STRANGER'S AGENT CAN ACT ON.
//
// A visitor tool that refuses ("that size is sold out", "this basket has expired — make a new one") reached Core only
// as words: Core passed them on, and an agent that wanted to branch on WHY had to read English. The shop's own agentic
// checkout answers the same refusals with a code beside the words; this lets a visitor tool do the same, through Core,
// on the public MCP and in the page alike.
//
//	if soldOut {
//	    return nil, nilda.RefuseVisitor("out_of_stock", "that size is sold out; pick another variant")
//	}
//
// The words are the answer, as before: an older Core reads them and nothing else. A Core that knows the code passes it
// on beside them. Only a refusal is an answer — any other error from Run is the site failing, and a stranger is told
// only that it could not answer just now.

// VisitorRefusal is a visitor tool's refusal: Code, a short lowercase word an agent can branch on, and Message, what
// it reads. Return it (or one wrapping it) from VisitorTool.Run; build it with RefuseVisitor.
type VisitorRefusal struct {
	Code    string
	Message string
}

// Error is the refusal's words, what a Core that does not read the code passes on.
func (r VisitorRefusal) Error() string { return r.Message }

// RefuseVisitor is the refusal a visitor tool returns: code in visitorRefusalCode's shape ("out_of_stock",
// "cart_expired"), message in words the agent can act on. A code of another shape is sent as no code; the words go
// regardless.
func RefuseVisitor(code, message string) error {
	return VisitorRefusal{Code: code, Message: message}
}

// VisitorRefusalDomain is the ErrorInfo domain a visitor refusal's code travels under, so Core tells it from any
// other reason a status may carry.
const VisitorRefusalDomain = "visitor_tool.nilda.dev"

// visitorRefusalCode is the shape a refusal's code must have: what an agent switches on, never a sentence.
func visitorRefusalCode(code string) bool {
	if len(code) < 2 || len(code) > 48 || code[0] < 'a' || code[0] > 'z' {
		return false
	}
	return strings.Trim(code, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

// visitorRefusalAnswer is the status a refusal is sent back as: the plugin's answer (codes.Unknown, as every handler
// error is) with its words, and its code in an ErrorInfo. ok is false for an error that is no refusal.
func visitorRefusalAnswer(err error) (error, bool) {
	r, ok := visitorRefusalOf(err)
	if !ok {
		return nil, false
	}
	st := status.New(codes.Unknown, err.Error())
	if visitorRefusalCode(r.Code) {
		if with, werr := st.WithDetails(&errdetails.ErrorInfo{Reason: r.Code, Domain: VisitorRefusalDomain}); werr == nil {
			st = with
		}
	}
	return st.Err(), true
}

// VisitorRefusalCode is the code a visitor tool's refusal carried — Core's side of RefuseVisitor, and a test's.
// "" when err is no refusal, or one sent with no code.
func VisitorRefusalCode(err error) string {
	if r, ok := visitorRefusalOf(err); ok {
		if visitorRefusalCode(r.Code) {
			return r.Code
		}
		return ""
	}
	var g interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &g) {
		return ""
	}
	for _, d := range g.GRPCStatus().Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.GetDomain() == VisitorRefusalDomain && visitorRefusalCode(info.GetReason()) {
			return info.GetReason()
		}
	}
	return ""
}

// visitorRefusalOf is the refusal inside err, returned as a value or as a pointer: a tool that returned
// &VisitorRefusal{…} would otherwise keep its words and lose its code.
func visitorRefusalOf(err error) (VisitorRefusal, bool) {
	var r VisitorRefusal
	if errors.As(err, &r) {
		return r, true
	}
	var p *VisitorRefusal
	if errors.As(err, &p) && p != nil {
		return *p, true
	}
	return VisitorRefusal{}, false
}
