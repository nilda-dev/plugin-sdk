package nilda

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// Handler is what a plugin implements — plain Go, no gRPC. Light plugins implement the hooks/events
// they care about; app plugins additionally start their resident HTTP server in Init and return its
// address (Core reverse-proxies the declared route prefix to it).
type Handler interface {
	// Init receives the runtime context (granted capabilities, scoped datastore DSN, the typed Core
	// client) exactly once. Return what to wire: hook names, event subscriptions, route address.
	Init(ctx context.Context, core *Core) (InitResult, error)
	// HandleHook handles one hook invocation (filter-style: return the possibly-modified payload;
	// echo it back unchanged if not filtering).
	HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error)
	// HandleEvent handles one subscribed event.
	HandleEvent(ctx context.Context, eventType string, data []byte) error
}

// InitResult is what a plugin asks Core to wire after Init.
type InitResult struct {
	RouteAddr string // "host:port" of the resident HTTP server; empty unless the `route` capability
	// Hooks are the hook names to receive. The content-lifecycle hooks require `hooks`; a provider's own hooks
	// are admitted by that provider's grant instead — commerce.* by `commerce`, search.* by
	// `search_provider`, admin.action/admin.bulk_action/admin.report/admin.calendar/admin.list.rows/admin.form.load/admin.form.save/setup.status by
	// `admin_page`, field.* by
	// `field`, auth.* by `auth_provider`, widget.* by `widget`, render.assets by `render.assets`, link.targets by `route`,
	// payment.describe/payment.start/payment.refund/payment.sync/payment.saved.forget/payment.capture/payment.void/payment.reprice
	// by `payment_gateway` (payment.reprice from the Core of plan 10.2's X2b), and
	// payment.session.confirm/payment.session.updated/payment.refund.updated/payment.dispute.updated/payment.saved.updated by
	// `payment_session`, privacy.export/privacy.erase by `personal_data`, trash.restore/trash.purge by `trash`,
	// obligations.list/obligations.wind_down by `datastore`, page.access by `page_access`, media.usage by `media.read` — and
	// `hooks` does not admit them. account.*
	// are by the manifest's `account` block alone:
	// Core subscribes a plugin that declares it, and keeps none listed here.
	Hooks  []string
	Events []string // event types to receive (requires `events`)
	// Schedules is recurring work Core runs on the plugin's behalf (requires `schedule`). The plugin is a
	// resident process and could run its own ticker, but Core-owned scheduling is visible to the site
	// owner, survives a restart, and does not double-fire when the plugin is relaunched. Core calls back
	// through HandleHook with hook = "schedule:<name>".
	Schedules []Schedule
	// Abilities is what this plugin can DO, offered to the site's AI agent (requires `abilities`). Each
	// becomes an agent tool named "<plugin-key>.<name>". An ability with a Run function is dispatched for
	// you; one without arrives at HandleHook under AbilityHook(name). See abilities.go.
	Abilities []Ability
	// VisitorTools are what a VISITOR's own AI agent may do on the public site through this plugin (requires
	// `visitor_tools`): read what the pages show, or submit what a form on them submits. See visitortools.go.
	VisitorTools []VisitorTool
	// AdminPages are the admin pages your plugin.json declares, as typed values (v0.85.0). Core reads the pages from
	// the manifest FILE and nothing here goes to it. Serve reads two things from them. Their ways back —
	// RowAction.Undo, BulkAction.Undo, PageForm.Undo — it refuses at Init when Core could not take one (naming
	// Abilities as the inverses, checks and compensations), and holds each press's, batch's and save's answer to its
	// declaration (actionundo.go). Each row button's Effect it holds at Init to RowAction.Validate, Core's rules for a
	// button.
	// Leave it nil and every admin answer's `undo` is taken off: nothing was declared to Serve.
	// nildatest.ManifestAdminUndo holds these declarations equal to plugin.json's.
	AdminPages []AdminPage
}

// Schedule is one recurring callback.
type Schedule struct {
	Name string // stable identifier, e.g. "reminders"
	Cron string // standard cron spec, e.g. "0 9 * * *"
}

// ScheduleHook is the hook name Core uses when a schedule fires.
func ScheduleHook(name string) string { return "schedule:" + name }

// Serve is the plugin's main() entrypoint: handshake + gRPC serving, fully managed. It never returns.
//
// IMPLEMENTING A PROVIDER INTERFACE SUBSCRIBES YOU — AND FOR FOUR OF THE EIGHT, THAT IS ALL. Core only
// delivers a hook a plugin SUBSCRIBED to, so WidgetProvider, AuthProvider, FieldProvider, SearchProvider,
// Commerce, AssetProvider, PaymentGateway and PaymentConsumer each need their hooks listed in InitResult — and
// Serve adds them for you, from the interfaces your Handler satisfies (withProvidedHooks). Listing them
// yourself as well is harmless; they are not subscribed twice.
//
// ANSWERING them is automatic for WidgetProvider, AssetProvider, PaymentGateway and PaymentConsumer, whose
// hooks are handled before your HandleHook sees them. The other four arrive AT your HandleHook, so a plugin
// that only implements the interface is subscribed and then fails every call: route them with
// DispatchAuthHook, DispatchFieldHook, DispatchSearchHook or DispatchCommerceHook, or use the single-purpose
// ServeAuthProvider / ServeField / ServeSearchProvider / ServeCommerce if that is all your plugin does.
//
// VersionedPlugins rather than Plugins: the plugin announces every protocol version it can speak and the
// handshake settles on the highest the host also understands. With a single fixed version, the day Core
// bumps the protocol is the day every published plugin stops loading at once — see SupportedProtocols.
func Serve(h Handler) {
	plugin.Serve(&plugin.ServeConfig{
		HandshakeConfig:  Handshake,
		VersionedPlugins: versionedPluginMap(&pluginServer{handler: h}),
		GRPCServer:       plugin.DefaultGRPCServer,
	})
}

// StartHTTP starts the plugin's resident HTTP server on an ephemeral localhost port and returns its
// address for InitResult.RouteAddr, with the defaults HTTPOptions documents. It is StartHTTPWith(h, HTTPOptions{}).
//
// # The timeouts, and why they are not yours to forget
//
// `http.Serve` applies NONE by default, and this server sits behind a proxy carrying PUBLIC traffic. A
// client that opens a connection and dribbles a request header holds a goroutine and a file descriptor for
// as long as it likes; enough of them and the plugin stops answering while looking perfectly healthy —
// Core's circuit breaker then trips on a plugin that has no bug in it.
//
// Every author writing `http.Serve` by hand makes the same omission, which is the argument for this helper
// existing at all. ReadHeaderTimeout is the one that closes the slowloris; the others bound a body that
// never ends and a client that never reads its answer. WriteTimeout starts at the request, so a handler that
// streams something long — a paid download to a buyer on a slow line — lifts it for its own response:
//
//	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{}) // this response only
//
// Work that takes minutes otherwise belongs on a queue, not on a proxied HTTP connection held open.
//
// # Only Core's proxy gets in
//
// The server listens on loopback, and loopback is not private: every process on the machine can dial it,
// another plugin included — it runs as the same operating-system user. Such a caller skips the proxy, so it
// can send X-Nilda-User naming anybody, and CurrentUser would believe it. So the handler is wrapped in
// GuardRoute: from a Core that sends a route key at Init, a request without that exact key is answered 403
// before your handler runs. See GuardRoute.
//
// # Bodies are bounded
//
// A request body is cut at HTTPOptions.MaxBodyBytes (DefaultMaxRequestBody): a read past it fails with
// *http.MaxBytesError, and the connection is closed. A plugin's memory is capped and the supervisor kills it
// on breach, so one unbounded upload must not be able to take every route of the plugin down with it.
//
// A serve error is LOGGED rather than dropped. It was `_ = http.Serve(...)`, so a listener that died took
// the plugin's whole route surface with it in silence: every request 502'd through Core and the plugin's
// own log said nothing at all.
func StartHTTP(h http.Handler) (string, error) { return StartHTTPWith(h, HTTPOptions{}) }

// DefaultMaxRequestBody is the request body StartHTTP takes when HTTPOptions.MaxBodyBytes is zero: 32 MiB.
const DefaultMaxRequestBody = 32 << 20

// DefaultHTTPWriteTimeout is how long StartHTTP lets one response take when HTTPOptions.WriteTimeout is zero.
const DefaultHTTPWriteTimeout = 60 * time.Second

// HTTPOptions tune StartHTTPWith. The zero value is StartHTTP's defaults.
type HTTPOptions struct {
	// MaxBodyBytes bounds every request body: zero is DefaultMaxRequestBody, a negative number no bound at all.
	// Raise it for a route that takes uploads; a handler can also bound one route lower with http.MaxBytesReader.
	MaxBodyBytes int64
	// WriteTimeout bounds one response: zero is DefaultHTTPWriteTimeout, a negative number none. One handler can
	// lift it for its own response instead (see StartHTTP).
	WriteTimeout time.Duration
}

// StartHTTPWith is StartHTTP with the body bound and the write timeout chosen. The read timeouts, the guard
// (GuardRoute) and the loopback listener are the same.
func StartHTTPWith(h http.Handler, o HTTPOptions) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("plugin http listen: %w", err)
	}
	limit := o.MaxBodyBytes
	if limit == 0 {
		limit = DefaultMaxRequestBody
	}
	if limit > 0 {
		h = http.MaxBytesHandler(h, limit)
	}
	write := o.WriteTimeout
	if write == 0 {
		write = DefaultHTTPWriteTimeout
	}
	if write < 0 {
		write = 0 // http.Server: zero is none
	}
	srv := &http.Server{
		Handler:           GuardRoute(h),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      write,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			newLogger(os.Stderr, os.Getenv("NILDA_PLUGIN_KEY")).Error(
				"this plugin's HTTP server stopped; every proxied request will now fail", "error", err)
		}
	}()
	return ln.Addr().String(), nil
}

// RouteKeyHeader is the header on which Core's proxy proves a request came through it: the route key Core sent this
// launch at Init (InitRequest.route_key). GuardRoute checks it and removes it, so no handler, log or echo sees it.
const RouteKeyHeader = "X-Nilda-Route-Key"

// routeKey is this launch's route key, set at Init before the plugin's own Init runs (so a StartHTTP inside it
// already enforces it). One plugin per process: the key is the process's.
var routeKey atomic.Value // string

func currentRouteKey() string {
	k, _ := routeKey.Load().(string)
	return k
}

// GuardRoute lets through only requests that came through Core's proxy. StartHTTP wraps your handler in it; wrap
// your own server's handler in it if you do not use StartHTTP.
//
// From a Core that sends a route key at Init, a request whose RouteKeyHeader is not that key — compared in constant
// time — is answered 403 and your handler never runs: it did not come through Core, so every X-Nilda-* header on it
// (CurrentUser, AgentOf, VisitorConsent, …) is whatever the caller chose to write. The header is removed before your
// handler sees the request. From a Core that sends none, every request passes, as before this existed — such a Core
// is the one place left where the loopback port must be kept from other processes by the deployment.
//
// Wrapping twice is harmless — StartHTTP(GuardRoute(mux)) — the inner guard passes a request the outer one let in. And
// the key is the one Core sends at Init, so StartHTTP belongs inside your Init: started earlier, in main, the server
// answers everything until Init arrives.
func GuardRoute(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(routeGuardedKey{}) == nil {
			got := r.Header.Get(RouteKeyHeader)
			if key := currentRouteKey(); key != "" && subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
				http.Error(w, "this address answers only requests from the site", http.StatusForbidden)
				return
			}
			r.Header.Del(RouteKeyHeader)
			r = r.WithContext(context.WithValue(r.Context(), routeGuardedKey{}, true))
		}
		h.ServeHTTP(w, r)
	})
}

// routeGuardedKey marks a request a GuardRoute let in, so a second guard around the same handler does not look for the
// header the first one removed (the separate review of 2026-11-11).
type routeGuardedKey struct{}

// pluginServer adapts the author's Handler onto the gRPC contract (runs inside the plugin process).
type pluginServer struct {
	contract.UnimplementedPluginServiceServer
	handler Handler
	// abilityRun holds the Run functions from Init, keyed by ability name. Written once in Init and read
	// by HandleHook; go-plugin serialises Init before any hook arrives.
	abilityRun map[string]func(context.Context, json.RawMessage) (any, error)
	// visitorRun holds the visitor tools' Run functions, keyed by name, written once in Init like abilityRun.
	visitorRun map[string]func(context.Context, VisitorCall) (any, error)
	// args are the abilities' and visitor tools' compiled input schemas, written once in Init (argschema.go).
	args argSchemas
	// wayBacks are the declared inverses, by ability hook, that a call's `undo` is held to (abilityundo.go).
	wayBacks wayBacks
	// adminWayBacks are the admin pages' declared ways back an admin answer's `undo` is held to (actionundo.go).
	adminWayBacks adminWayBacks
	broker        *plugin.GRPCBroker // injected by GRPCPlugin.GRPCServer
	conn          *grpc.ClientConn   // the dialed HostService broker stream
}

func (s *pluginServer) Init(ctx context.Context, req *contract.InitRequest) (resp *contract.InitResponse, err error) {
	// Init too: a panic here is a plugin that cannot start, and Core saying "init failed: <the panic>" is a
	// diagnosis. A process that dies during the handshake is a puzzle.
	defer s.recoverCall("Init", &err)
	conn, err := s.broker.Dial(req.HostBrokerId)
	if err != nil {
		return nil, fmt.Errorf("dial host service: %w", err)
	}
	s.conn = conn
	// Before the plugin's own Init: a StartHTTP inside it must already refuse what did not come through Core.
	routeKey.Store(req.GetRouteKey())
	core := &Core{
		PluginKey:       req.PluginKey,
		NildaVersion:    req.NildaVersion,
		Granted:         req.GrantedCapabilities,
		DatastoreDSN:    req.DatastoreDsn,
		logger:          newLogger(os.Stderr, req.PluginKey),
		settings:        decodeSettings(req.GetSettingsJson(), req.PluginKey),
		reads:           &settingReads{},
		PreviousVersion: req.GetPreviousVersion(),
		KVNamespace:     req.KvNamespace,
		RoutePrefix:     req.GetRoutePrefix(),
		SiteURL:         strings.TrimRight(req.GetSiteUrl(), "/"),
		host:            contract.NewHostServiceClient(conn),
		api:             newAPI(req.ApiBaseUrl, req.ApiToken, req.ApiScopes),
	}
	res, err := s.handler.Init(ctx, core)
	core.warnMisreadSettings()
	if err != nil {
		return nil, err
	}
	return s.wire(res)
}

// wire turns what the plugin's Init returned into Core's answer, and keeps the runners Serve dispatches for the
// author. Apart from Init so it can be tested without a Core to dial.
func (s *pluginServer) wire(res InitResult) (*contract.InitResponse, error) {
	if err := duplicateAbility(res.Abilities); err != nil {
		return nil, err
	}
	if err := checkAbilityCallers(res.Abilities); err != nil {
		return nil, err
	}
	if err := checkAbilityEffects(res.Abilities); err != nil {
		return nil, err
	}
	if err := checkAbilityUndo(res.Abilities); err != nil {
		return nil, err
	}
	if err := checkRowActions(res.AdminPages); err != nil {
		return nil, err
	}
	if err := checkAdminUndo(res.AdminPages, res.Abilities); err != nil {
		return nil, err
	}
	if err := checkVisitorTools(res.VisitorTools); err != nil {
		return nil, err
	}
	if err := checkWidgetLimits(s.handler); err != nil {
		return nil, err
	}
	out := &contract.InitResponse{
		RouteAddr: res.RouteAddr,
		// Subscriptions the optional interfaces imply are added here rather than left to the author, because
		// implementing AssetProvider and forgetting to list the hook yields a plugin that runs and does
		// nothing. See withProvidedHooks.
		Hooks:  withProvidedHooks(s.handler, res.Hooks),
		Events: res.Events,
	}
	for _, sc := range res.Schedules {
		out.Schedules = append(out.Schedules, &contract.Schedule{Name: sc.Name, Cron: sc.Cron})
	}
	out.Abilities = abilitiesToContract(res.Abilities)
	// Remember the ones that brought their own Run so HandleHook can dispatch them without the author
	// wiring anything: declaring an ability and then forgetting to route its hook is a plugin that
	// advertises an action and fails every time an agent tries it.
	s.abilityRun = abilityRunners(res.Abilities)
	for _, t := range res.VisitorTools {
		out.VisitorTools = append(out.VisitorTools, &contract.VisitorTool{
			Name: t.Name, Description: t.Description, Effect: string(t.Effect), InputSchema: string(t.InputSchema),
			Paths: t.Paths,
		})
	}
	s.visitorRun = visitorRunners(res.VisitorTools)
	s.args = compileArgSchemas(res.Abilities, res.VisitorTools)
	s.wayBacks = declaredWayBacks(res.Abilities)
	s.adminWayBacks = declaredAdminWayBacks(res.AdminPages)
	// What changes something and declares no way back is said once, never refused: Core says "undo it in the plugin"
	// of it, as it always has (UndoWarnings).
	if warn := UndoWarnings(res.Abilities, res.AdminPages); len(warn) > 0 {
		defaultLogger().Warn("changes the assistant can make with no declared way back; Core's AI changes ledger "+
			"says \"undo it in the plugin\" of each", "count", len(warn), "changes", strings.Join(warn, "; "))
	}
	return out, nil
}

// recoverCall turns a panic in the author's own code into an error for THAT call.
//
// Without it, one nil-map access in a widget render kills the plugin PROCESS. Core supervises and restarts,
// so the plugin comes back — but every other capability it serves goes down with it: its sign-in button,
// its search engine, its field validation, its admin pages. And Core counts a crash toward the failure
// budget, so a widget that panics on one malformed config eventually gets the whole plugin disabled. A bug
// in the least important thing a plugin does takes out the most important one.
//
// This is the boundary that recovers, for the same reason `net/http` recovers per connection rather than
// letting one handler end the server: the code on the other side is not ours, and the blast radius of its
// mistakes should be the one call it made them in.
//
// It is NOT swallowed. The panic and its stack go to the plugin's own log — the operator's log, named after
// the plugin — and the call returns an error, so Core fails it exactly as it fails any other bad answer.
// An author sees a loud message about their bug instead of a process that vanished.
//
// And it is a FAILURE, not an answer: gRPC code Internal, which Core counts toward switching the plugin off. A
// panic is the plugin's code breaking, not deciding — sent as a plain error it reached Core as Unknown, which Core
// reads as a handler's refusal (asAnswer), so a row action that panicked on every press was shown to the owner as
// the plugin's words and never counted (the 2026-09-24 review of the SDK).
func (s *pluginServer) recoverCall(what string, err *error) {
	r := recover()
	if r == nil {
		return
	}
	stack := string(debug.Stack())
	newLogger(os.Stderr, os.Getenv("NILDA_PLUGIN_KEY")).Error(
		"this plugin panicked; the call failed and the process kept running", "in", what, "panic", r, "stack", stack)
	*err = status.Errorf(codes.Internal, "plugin panicked in %s: %v", what, r)
}

// asAnswer is an error the plugin's own handler returned, sent to Core as the plugin's ANSWER: gRPC code
// Unknown, the one code Core reads as "the plugin's code said no" — a row action's or an ability's refusal, shown
// to the person who asked; a payment consumer's "tell me again" — rather than as the plugin failing, which counts
// toward switching it off. The words are kept.
//
// grpc-go sends the code of any gRPC status an error WRAPS. So a handler that refused with
// `fmt.Errorf("saving the refund: %w", err)` around a Core call's error (kv's ResourceExhausted, emit's
// PermissionDenied) or any gRPC client's error reached Core as THAT code, and counted as a failure: a few such
// refusals, and the plugin was switched off (the 2026-09-24 review of the SDK).
func asAnswer(err error) error {
	if err == nil {
		return nil
	}
	if refused, ok := visitorRefusalAnswer(err); ok { // a visitor tool's refusal keeps its code (visitorrefusal.go)
		return refused
	}
	return status.Error(codes.Unknown, err.Error())
}

func (s *pluginServer) HandleHook(ctx context.Context, req *contract.HookRequest) (resp *contract.HookResponse, err error) {
	defer s.recoverCall("hook "+req.Hook, &err)
	ctx = withCall(ctx, req)
	// Abilities first, for the ones that brought a Run. An `ability:` hook whose name has NO runner falls
	// through to the author's HandleHook on purpose — that is the documented way to handle an ability
	// yourself, it is the only reason AbilityHook is exported, and it is what makes Ability.Run optional.
	//
	// This comment used to say the namespace "must never reach the author's HandleHook whether or not they
	// declared a runner", which is the rule that was tried and removed on 2026-08-06: it made the
	// documented pattern fail at runtime with an error naming the author's own ability. The worry behind
	// it cannot happen — Core dispatches `ability:<name>` only for abilities this plugin declared at Init,
	// so the only names that arrive are the author's own.
	// A visitor tool's arguments, and an ability's a model wrote, are held to its InputSchema first, Run or not
	// (argschema.go).
	if err := s.args.check(req.Hook, req.GetCallerKind(), req.Payload); err != nil {
		return nil, asAnswer(err)
	}
	if out, handled, err := dispatchAbility(ctx, s.abilityRun, req.Hook, req.Payload); handled {
		if err != nil {
			return nil, asAnswer(err)
		}
		// A call's way back is held to its ability's declared inverse before Core reads it (abilityundo.go).
		return &contract.HookResponse{Payload: s.wayBacks.keep(req.Hook, s.args, out)}, nil
	}
	// A visitor tool with a Run, the same way; one without falls through to HandleHook.
	if out, handled, err := dispatchVisitorTool(ctx, s.visitorRun, req.Hook, req.Payload); handled {
		if err != nil {
			return nil, asAnswer(err)
		}
		return &contract.HookResponse{Payload: out}, nil
	}
	// A service-desk call goes to a ServiceProvider's method, checked against the contract both ways (services.go).
	// One for a method it does not answer falls through to HandleHook, for an author who routes them by hand.
	if sp := serviceProviderOf(s.handler); sp != nil {
		if out, handled, err := DispatchServiceHook(ctx, sp, req.Hook, req.Payload); handled {
			if err != nil {
				return nil, asAnswer(err)
			}
			return &contract.HookResponse{Payload: out}, nil
		}
	}
	// The optional interfaces get first refusal, so a WidgetProvider never sees a hook name or a byte
	// slice. Falls through when the handler implements neither, which is every plugin that does not
	// contribute markup.
	if out, ok, err := dispatchProvided(ctx, s.handler, req.Hook, req.Payload); ok {
		if err != nil {
			return nil, asAnswer(err)
		}
		return &contract.HookResponse{Payload: out}, nil
	}
	out, err := s.handler.HandleHook(ctx, req.Hook, req.Payload)
	if err != nil {
		return nil, asAnswer(err)
	}
	// An ability handled here, without a Run, has its way back held the same way; so has a row press's, a bulk
	// batch's and a form save's, to its admin page's declaration (actionundo.go).
	out = s.adminWayBacks.keep(req.Hook, req.Payload, s.args, out)
	return &contract.HookResponse{Payload: s.wayBacks.keep(req.Hook, s.args, out)}, nil
}

func (s *pluginServer) HandleEvent(ctx context.Context, req *contract.EventRequest) (resp *contract.EventResponse, err error) {
	defer s.recoverCall("event "+req.Type, &err)
	if err := s.handler.HandleEvent(withEvent(ctx, req), req.Type, req.DataJson); err != nil {
		return nil, err
	}
	return &contract.EventResponse{}, nil
}

func (s *pluginServer) Health(ctx context.Context, _ *contract.HealthRequest) (*contract.HealthResponse, error) {
	return &contract.HealthResponse{Ok: true}, nil
}

// decodeSettings turns Core's settings blob into the map the Setting* accessors read.
//
// Unparseable settings are a WARNING and an empty map, not a failed Init. A plugin that cannot start
// because one stored value is malformed is a plugin the owner cannot get back to the screen to FIX it on —
// the section in the sidebar is served by Core, but a plugin stuck in a restart loop is disabled by the
// supervisor and its pages go with it.
func decodeSettings(raw []byte, key string) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		newLogger(os.Stderr, key).Warn("this plugin's settings did not parse; starting with none", "error", err)
		return map[string]any{}
	}
	return out
}

// abilitiesToContract is the abilities as the Init answer carries them to Core.
func abilitiesToContract(list []Ability) []*contract.Ability {
	out := make([]*contract.Ability, 0, len(list))
	for _, ab := range list {
		out = append(out, &contract.Ability{
			Name: ab.Name, Label: ab.Label, Description: ab.Description,
			Class: string(ab.Class), InputSchema: string(ab.InputSchema), ReadOnly: ab.ReadOnly,
			AlwaysAsk: abilityAlwaysAsks(ab), Effect: string(ab.Effect), Callers: ab.Callers,
			Undo: undoContract(ab.Undo),
		})
	}
	return out
}
