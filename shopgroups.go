package nilda

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// CUSTOMER GROUPS, THEIR PRICES AND WHAT ONLY THEY MAY BUY, KEPT BY THE SHOP (door D8 of the shop's plan 2026-11-05,
// "customer groups and price lists beyond wholesale, entitlement checks"; P12 memberships; docs/SHOP_GROUPS.md).
// EXPERIMENTAL.
//
// A plugin that sells access — a club, a membership, a trade programme — never prices a basket and is never asked while
// one is priced. It writes three things into the shop, and the shop holds them by its own rules from then on, whether the
// plugin runs or not:
//
//   - a GROUP: a name, a percent off everything, and its own price for named items. The shop prices a member through the
//     one mechanism its wholesale groups use; a buyer in several groups pays the LOWEST single price, never two
//     reductions added together.
//   - a MEMBER of it: a Core account, until a moment. ValidUntil is required and at most MaxGroupMemberAhead ahead, so a
//     membership the plugin stops renewing ends by the clock. There is no membership without an end in the shop: a plugin
//     that is stopped, broken or removed never leaves a door open.
//   - a LOCK on a product: only the named groups may buy it, or see it. The lock is the shop's record: it stays when the
//     plugin is gone, and the owner opens it in the shop. A lock naming no group is closed to everybody.
//
// All of it is write commands (WRITE_COMMANDS.md): keyed, kept with the plugin that wrote it, announced once committed.
// A plugin reads and changes only what it wrote.
//
//	shop.groups/v1  the shop PROVIDES, a memberships plugin USES.

// ContractShopGroups is the shop's door for customer groups another plugin keeps.
const ContractShopGroups = "shop.groups/v1"

// Its methods.
const (
	GroupsGroupSet     = "group.set"
	GroupsGroupRemove  = "group.remove"
	GroupsMemberSet    = "member.set"
	GroupsMemberEnd    = "member.end"
	GroupsAccessSet    = "access.set"
	GroupsAccessRemove = "access.remove"
	GroupsRead         = "groups.read"
)

// The records the write commands make, and the events the shop emits once each is committed (ecommerce.*).
const (
	GroupRecord         = "customer_group"
	GroupMemberRecord   = "customer_group_member"
	ProductAccessRecord = "product_access"

	EventCustomerGroupSet     = "ecommerce.customer_group.set"
	EventCustomerGroupRemoved = "ecommerce.customer_group.removed"
	EventGroupMemberSet       = "ecommerce.customer_group.member_set"
	EventGroupMemberEnded     = "ecommerce.customer_group.member_ended"
	EventProductAccessSet     = "ecommerce.product_access.set"
	EventProductAccessRemoved = "ecommerce.product_access.removed"
)

// What a lock leaves to everybody outside its groups (ProductAccessRequest.Mode).
const (
	AccessBuy    = "buy"    // everybody sees the product; only a member buys it
	AccessHidden = "hidden" // only a member sees it or buys it: for everybody else it is not there
)

// The codes a write may be refused with (GroupWriteAnswer.Refused). A refusal wrote nothing (WRITE_COMMANDS.md §7).
const (
	GroupUnknown       = "unknown_group"   // no group of this plugin with that id
	GroupNameTaken     = "name_taken"      // another customer group has the name
	GroupUnknownSKU    = "unknown_sku"     // the shop sells nothing under a named SKU (Item says which)
	GroupWrongCurrency = "wrong_currency"  // a price is not in the item's currency (Item says which)
	GroupNoCustomer    = "no_customer"     // not an account Core knows: a membership is an account's, never a guest's
	GroupStale         = "stale"           // the shop holds a newer revision of this member
	GroupProductLocked = "locked_by_other" // another plugin holds the product's lock
	GroupUnknownWrite  = AttributeUnknownWrite
	GroupUndoneAlready = AttributeUndoneAlready
)

var groupRefusals = []string{GroupUnknown, GroupNameTaken, GroupUnknownSKU, GroupWrongCurrency, GroupNoCustomer, GroupStale,
	GroupProductLocked, GroupUnknownWrite, GroupUndoneAlready}

// GroupRefusals returns every code a write of shop.groups/v1 may be refused with, sorted.
func GroupRefusals() []string {
	out := slices.Clone(groupRefusals)
	slices.Sort(out)
	return out
}

// The contract's bounds.
const (
	MaxGroupName   = 80
	MaxGroupPrices = 200 // a group's own prices
	MaxAccessGroup = 50  // the groups one lock names
	// MaxGroupMemberAhead is how far ahead a member's ValidUntil may be. A plugin whose membership runs longer writes it
	// again before then; that is what makes a stopped plugin's memberships end.
	MaxGroupMemberAhead = 31 * 24 * time.Hour
	maxGroupID          = 128
	maxAccessPath       = 200
)

// GroupPrice is a group's own price for one item, in minor units of the item's currency.
type GroupPrice struct {
	SKU        string `json:"sku"`
	PriceMinor int64  `json:"price_minor"`
	Currency   string `json:"currency"`
}

// GroupRequest is group.set: a new group (GroupID ""), or an existing one of the caller's written whole — a price left
// out is a price taken away.
type GroupRequest struct {
	GroupID string `json:"group_id,omitempty"`
	// Name is what the owner reads on the shop's screens and a member on their basket: "Gold club".
	Name string `json:"name"`
	// PercentOff is taken off every item the group has no own price for, 0 to 100.
	PercentOff int          `json:"percent_off"`
	Prices     []GroupPrice `json:"prices"`
}

// Validate refuses a group no shop could keep.
func (r GroupRequest) Validate() error {
	if err := attributeText("group_id", r.GroupID, maxGroupID, false); err != nil {
		return err
	}
	if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > MaxGroupName || !plainLine(r.Name) {
		return fmt.Errorf("nilda: a customer group's name is one plain line of 1 to %d characters", MaxGroupName)
	}
	if r.PercentOff < 0 || r.PercentOff > 100 {
		return errors.New("nilda: a customer group's percent off is 0 to 100")
	}
	if len(r.Prices) > MaxGroupPrices {
		return fmt.Errorf("nilda: a customer group has at most %d prices of its own", MaxGroupPrices)
	}
	seen := map[string]bool{}
	for _, p := range r.Prices {
		if err := attributeText("a group price's sku", p.SKU, maxGroupID, true); err != nil {
			return err
		}
		if err := validCurrency("a group price's currency", p.Currency); err != nil {
			return err
		}
		if p.PriceMinor < 0 {
			return fmt.Errorf("nilda: the group's price for %s is negative", p.SKU)
		}
		key := strings.ToLower(p.SKU)
		if seen[key] {
			return fmt.Errorf("nilda: the group has two prices for %s", p.SKU)
		}
		seen[key] = true
	}
	return nil
}

// GroupMemberRequest is member.set: one account is in the group until ValidUntil. Written again for the same account and
// group it replaces the end, under the same record.
type GroupMemberRequest struct {
	GroupID        string `json:"group_id"`
	CustomerUserID string `json:"customer_user_id"`
	// ValidUntil is when the shop stops counting them a member, whatever happens to the plugin: after now, and at most
	// MaxGroupMemberAhead ahead (the shop holds it to its own clock).
	ValidUntil time.Time `json:"valid_until"`
	// Revision rises with every change the plugin makes to this member. The shop refuses one that is not above the one it
	// holds (stale), so a retry that arrives late never brings back a membership that was ended.
	Revision int64 `json:"revision"`
}

// Validate refuses a member no shop could keep.
func (r GroupMemberRequest) Validate() error {
	if err := attributeText("group_id", r.GroupID, maxGroupID, true); err != nil {
		return err
	}
	if err := attributeText("customer_user_id", r.CustomerUserID, maxGroupID, true); err != nil {
		return err
	}
	if r.ValidUntil.IsZero() {
		return errors.New("nilda: a group member has a valid_until — a membership with no end is written again before it")
	}
	if r.Revision < 1 {
		return errors.New("nilda: a group member's revision starts at 1")
	}
	return nil
}

// GroupMemberEndRequest is member.end: the account is out of the group now.
type GroupMemberEndRequest struct {
	RecordID string `json:"record_id"`
	Revision int64  `json:"revision"`
}

// Validate refuses an end that names nobody.
func (r GroupMemberEndRequest) Validate() error {
	if r.Revision < 1 {
		return errors.New("nilda: a group member's revision starts at 1")
	}
	return attributeText("record_id", r.RecordID, maxGroupID, true)
}

// ProductAccessRequest is access.set: the product SKU belongs to (all its choices) is for the named groups only.
type ProductAccessRequest struct {
	SKU  string `json:"sku"`
	Mode string `json:"mode"` // AccessBuy or AccessHidden
	// GroupIDs are the caller's groups; membership of ANY one opens it. Empty closes it to everybody.
	GroupIDs []string `json:"group_ids"`
	// JoinPath is where the shop's "for members only" line leads: a path of this site ("/memberships"), "" for no link.
	JoinPath string `json:"join_path,omitempty"`
}

// Validate refuses a lock no shop could hold.
func (r ProductAccessRequest) Validate() error {
	if err := attributeText("sku", r.SKU, maxGroupID, true); err != nil {
		return err
	}
	if r.Mode != AccessBuy && r.Mode != AccessHidden {
		return fmt.Errorf("nilda: a product's lock is %s or %s — access.remove opens it", AccessBuy, AccessHidden)
	}
	if len(r.GroupIDs) > MaxAccessGroup {
		return fmt.Errorf("nilda: a product's lock names at most %d groups", MaxAccessGroup)
	}
	for _, id := range r.GroupIDs {
		if err := attributeText("a lock's group_id", id, maxGroupID, true); err != nil {
			return err
		}
	}
	return sitePath("join_path", r.JoinPath)
}

// sitePath refuses a path that could lead off this site; "" is none.
func sitePath(what, p string) error {
	if p == "" {
		return nil
	}
	if len(p) > maxAccessPath || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\ ") || !plainLine(p) {
		return fmt.Errorf("nilda: %s is a path of this site, starting with one /, of at most %d bytes", what, maxAccessPath)
	}
	return nil
}

// GroupWriteAnswer is every groups write's answer: the record, or the refusal.
type GroupWriteAnswer struct {
	WriteAnswer
	Refused string `json:"refused,omitempty"`
	// Item is the SKU a refusal is about (unknown_sku, wrong_currency).
	Item string `json:"item,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a GroupWriteAnswer) Validate() error {
	switch {
	case a.Refused == "" && a.RecordID == "":
		return errors.New("nilda: a write's answer names its record, or refused says why nothing was written")
	case a.Refused != "" && (a.RecordID != "" || a.Already):
		return errors.New("nilda: a refused write names no record")
	case a.Refused != "" && !slices.Contains(groupRefusals, a.Refused):
		return fmt.Errorf("nilda: refused %q is not a code shop.groups/v1 knows (%s)", a.Refused, strings.Join(groupRefusals, ", "))
	}
	return attributeText("record_id", a.RecordID, maxGroupID, false)
}

// GroupsReadRequest is groups.read: what the caller wrote, as the shop holds it now.
type GroupsReadRequest struct{}

// GroupHeld is one of the caller's groups. Members counts those whose time has not run out.
type GroupHeld struct {
	GroupID    string       `json:"group_id"`
	Name       string       `json:"name"`
	PercentOff int          `json:"percent_off"`
	Prices     []GroupPrice `json:"prices"`
	Members    int64        `json:"members"`
}

// ProductAccessHeld is one of the caller's locks.
type ProductAccessHeld struct {
	RecordID string   `json:"record_id"`
	SKU      string   `json:"sku"`
	Mode     string   `json:"mode"`
	GroupIDs []string `json:"group_ids"`
	// PageIDs are the content items of the product's own page, one per language. While a product is hidden the shop keeps
	// them PRIVATE, so nobody finds or opens them; a plugin granted `page_access` (PageGate) opens them to the members.
	PageIDs []string `json:"page_ids"`
}

// GroupsReadAnswer is groups.read's answer.
type GroupsReadAnswer struct {
	// Currency is the shop's (ISO 4217), the one a group's own price is in; "" while the owner has chosen none.
	Currency string              `json:"currency,omitempty"`
	Groups   []GroupHeld         `json:"groups"`
	Access   []ProductAccessHeld `json:"access"`
	// Opened are the locks of the caller's that the OWNER opened in the shop, by record: leave those products open. A lock
	// that is in neither list is simply missing — the shop's data was put back from before — and is written again: absence
	// never means open.
	Opened []string `json:"opened,omitempty"`
}

// Validate refuses an answer that names a record twice or a mode nobody knows.
func (a GroupsReadAnswer) Validate() error {
	seen := map[string]bool{}
	for _, g := range a.Groups {
		if g.GroupID == "" || seen["g"+g.GroupID] {
			return errors.New("nilda: groups.read names every group once, by its id")
		}
		seen["g"+g.GroupID] = true
	}
	for _, l := range a.Access {
		if l.RecordID == "" || seen["l"+l.RecordID] || (l.Mode != AccessBuy && l.Mode != AccessHidden) {
			return errors.New("nilda: groups.read names every lock once, by its id, with its mode")
		}
		seen["l"+l.RecordID] = true
	}
	return nil
}

// GroupsProvider is the shop. Each write is answered through the shop's one write-command helper (WRITE_COMMANDS.md §3).
type GroupsProvider interface {
	SetCustomerGroup(ctx context.Context, req GroupRequest) (GroupWriteAnswer, error)
	RemoveCustomerGroup(ctx context.Context, req UndoInput) (GroupWriteAnswer, error)
	SetGroupMember(ctx context.Context, req GroupMemberRequest) (GroupWriteAnswer, error)
	EndGroupMember(ctx context.Context, req GroupMemberEndRequest) (GroupWriteAnswer, error)
	SetProductAccess(ctx context.Context, req ProductAccessRequest) (GroupWriteAnswer, error)
	RemoveProductAccess(ctx context.Context, req UndoInput) (GroupWriteAnswer, error)
	ReadGroups(ctx context.Context, req GroupsReadRequest) (GroupsReadAnswer, error)
}

// GroupsMethods are the shop's groups methods, each checking the request before the shop sees it and the answer before
// it leaves.
func GroupsMethods(p GroupsProvider) []ServiceMethod {
	return []ServiceMethod{
		groupWrite(GroupsGroupSet, GroupRequest.Validate, p.SetCustomerGroup),
		groupWrite(GroupsGroupRemove, validUndo, p.RemoveCustomerGroup),
		groupWrite(GroupsMemberSet, GroupMemberRequest.Validate, p.SetGroupMember),
		groupWrite(GroupsMemberEnd, GroupMemberEndRequest.Validate, p.EndGroupMember),
		groupWrite(GroupsAccessSet, ProductAccessRequest.Validate, p.SetProductAccess),
		groupWrite(GroupsAccessRemove, validUndo, p.RemoveProductAccess),
		Serves(ContractShopGroups, GroupsRead, func(ctx context.Context, req GroupsReadRequest) (GroupsReadAnswer, error) {
			a, err := p.ReadGroups(ctx, req)
			if err != nil {
				return a, err
			}
			if a.Groups == nil {
				a.Groups = []GroupHeld{}
			}
			if a.Access == nil {
				a.Access = []ProductAccessHeld{}
			}
			return a, a.Validate()
		}),
	}
}

func validUndo(u UndoInput) error { return attributeText("record_id", u.RecordID, maxGroupID, true) }

func groupWrite[In any](method string, check func(In) error, fn func(context.Context, In) (GroupWriteAnswer, error)) ServiceMethod {
	return Serves(ContractShopGroups, method, func(ctx context.Context, req In) (GroupWriteAnswer, error) {
		if err := check(req); err != nil {
			return GroupWriteAnswer{}, err
		}
		a, err := fn(ctx, req)
		if err != nil {
			return a, err
		}
		return a, a.Validate()
	})
}

// ---- a memberships plugin's side -------------------------------------------------------------------------------

// SetCustomerGroup writes one of the plugin's groups. key is derived from what the write is FOR ("plan:<id>:<revision>"),
// never random: a retry with it is answered with the first write.
func (s *Services) SetCustomerGroup(ctx context.Context, key string, req GroupRequest) (GroupWriteAnswer, error) {
	if req.Prices == nil {
		req.Prices = []GroupPrice{}
	}
	return groupCall(ctx, s, GroupsGroupSet, key, req, req.Validate())
}

// RemoveCustomerGroup takes a group away: its members pay the public price from their next basket. A lock that named it
// stays, and is closed to whoever only that group let in.
func (s *Services) RemoveCustomerGroup(ctx context.Context, key, groupID string) (GroupWriteAnswer, error) {
	req := UndoInput{RecordID: groupID}
	return groupCall(ctx, s, GroupsGroupRemove, key, req, validUndo(req))
}

// SetGroupMember puts an account in a group until a moment, or moves that moment.
func (s *Services) SetGroupMember(ctx context.Context, key string, req GroupMemberRequest) (GroupWriteAnswer, error) {
	return groupCall(ctx, s, GroupsMemberSet, key, req, req.Validate())
}

// EndGroupMember takes an account out of a group now.
func (s *Services) EndGroupMember(ctx context.Context, key string, req GroupMemberEndRequest) (GroupWriteAnswer, error) {
	return groupCall(ctx, s, GroupsMemberEnd, key, req, req.Validate())
}

// SetProductAccess locks a product to the plugin's groups, or changes its lock.
func (s *Services) SetProductAccess(ctx context.Context, key string, req ProductAccessRequest) (GroupWriteAnswer, error) {
	if req.GroupIDs == nil {
		req.GroupIDs = []string{}
	}
	return groupCall(ctx, s, GroupsAccessSet, key, req, req.Validate())
}

// RemoveProductAccess opens a product this plugin locked to everybody.
func (s *Services) RemoveProductAccess(ctx context.Context, key, recordID string) (GroupWriteAnswer, error) {
	req := UndoInput{RecordID: recordID}
	return groupCall(ctx, s, GroupsAccessRemove, key, req, validUndo(req))
}

// CustomerGroups reads what the plugin wrote, as the shop holds it now.
func (s *Services) CustomerGroups(ctx context.Context) (GroupsReadAnswer, error) {
	var a GroupsReadAnswer
	res, err := s.Call(ctx, ContractShopGroups, GroupsRead, GroupsReadRequest{}, ServiceCallOptions{})
	if err != nil {
		return a, err
	}
	if len(res.Answers) == 0 {
		return a, fmt.Errorf("nilda: no shop answered %s %s", ContractShopGroups, GroupsRead)
	}
	if err := res.Answers[0].Decode(&a); err != nil {
		return a, err
	}
	return a, a.Validate()
}

func groupCall(ctx context.Context, s *Services, method, key string, req any, invalid error) (GroupWriteAnswer, error) {
	if invalid != nil {
		return GroupWriteAnswer{}, invalid
	}
	if strings.TrimSpace(key) == "" {
		return GroupWriteAnswer{}, errors.New("nilda: a write into the shop needs an idempotency key — derive it from what the write is for")
	}
	res, err := s.Call(ctx, ContractShopGroups, method, req, ServiceCallOptions{IdempotencyKey: key})
	if err != nil {
		return GroupWriteAnswer{}, err
	}
	if len(res.Answers) == 0 {
		return GroupWriteAnswer{}, fmt.Errorf("nilda: no shop answered %s %s", ContractShopGroups, method)
	}
	var a GroupWriteAnswer
	if err := res.Answers[0].Decode(&a); err != nil {
		return GroupWriteAnswer{}, err
	}
	return a, a.Validate()
}
