package nilda

import (
	"context"
	"strings"
	"testing"
	"time"
)

type groupsShop struct {
	answer GroupWriteAnswer
	calls  int
}

func (g *groupsShop) write() (GroupWriteAnswer, error) { g.calls++; return g.answer, nil }
func (g *groupsShop) SetCustomerGroup(context.Context, GroupRequest) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) RemoveCustomerGroup(context.Context, UndoInput) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) SetGroupMember(context.Context, GroupMemberRequest) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) EndGroupMember(context.Context, GroupMemberEndRequest) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) SetProductAccess(context.Context, ProductAccessRequest) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) RemoveProductAccess(context.Context, UndoInput) (GroupWriteAnswer, error) {
	return g.write()
}
func (g *groupsShop) ReadGroups(context.Context, GroupsReadRequest) (GroupsReadAnswer, error) {
	return GroupsReadAnswer{}, nil
}

func TestTheGroupsDoorRefusesWhatNoShopCouldKeep(t *testing.T) {
	t.Parallel()
	soon := time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		err error
		ok  bool
	}{
		"a group":              {GroupRequest{Name: "Gold", PercentOff: 10, Prices: []GroupPrice{{"A", 0, "EUR"}}}.Validate(), true},
		"no name":              {GroupRequest{Name: " "}.Validate(), false},
		"a long name":          {GroupRequest{Name: strings.Repeat("ß", MaxGroupName+1)}.Validate(), false},
		"over 100 percent":     {GroupRequest{Name: "Gold", PercentOff: 101}.Validate(), false},
		"a negative percent":   {GroupRequest{Name: "Gold", PercentOff: -1}.Validate(), false},
		"a negative price":     {GroupRequest{Name: "Gold", Prices: []GroupPrice{{"A", -1, "EUR"}}}.Validate(), false},
		"two prices, one item": {GroupRequest{Name: "Gold", Prices: []GroupPrice{{"A", 1, "EUR"}, {"a", 2, "EUR"}}}.Validate(), false},
		"a price, no currency": {GroupRequest{Name: "Gold", Prices: []GroupPrice{{"A", 1, ""}}}.Validate(), false},
		"a member":             {GroupMemberRequest{GroupID: "g", CustomerUserID: "u", ValidUntil: soon, Revision: 1}.Validate(), true},
		"a member for ever":    {GroupMemberRequest{GroupID: "g", CustomerUserID: "u", Revision: 1}.Validate(), false},
		"a guest":              {GroupMemberRequest{GroupID: "g", ValidUntil: soon, Revision: 1}.Validate(), false},
		"no revision":          {GroupMemberRequest{GroupID: "g", CustomerUserID: "u", ValidUntil: soon}.Validate(), false},
		"a lock":               {ProductAccessRequest{SKU: "A", Mode: AccessBuy, GroupIDs: []string{"g"}, JoinPath: "/club"}.Validate(), true},
		"a lock for nobody":    {ProductAccessRequest{SKU: "A", Mode: AccessHidden}.Validate(), true},
		"a lock with no mode":  {ProductAccessRequest{SKU: "A"}.Validate(), false},
		"a way off the site":   {ProductAccessRequest{SKU: "A", Mode: AccessBuy, JoinPath: "//evil.example"}.Validate(), false},
		"a full address":       {ProductAccessRequest{SKU: "A", Mode: AccessBuy, JoinPath: "https://evil.example"}.Validate(), false},
		"a backslash":          {ProductAccessRequest{SKU: "A", Mode: AccessBuy, JoinPath: `/\evil.example`}.Validate(), false},
	} {
		if (tc.err == nil) != tc.ok {
			t.Errorf("%s: %v", name, tc.err)
		}
	}
}

func TestServeFindsTheGroupsDoorAndHoldsItsAnswers(t *testing.T) {
	t.Parallel()
	shop := &groupsShop{answer: GroupWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "g1"}}}
	byMethod := map[string]ServiceMethod{}
	for _, m := range GroupsMethods(shop) {
		byMethod[m.Method] = m
	}
	if len(byMethod) != 7 {
		t.Fatalf("%d methods", len(byMethod))
	}
	call := func(method, payload string) error {
		_, err := byMethod[method].Handle(context.Background(), []byte(payload))
		return err
	}
	if err := call(GroupsGroupSet, `{"name":"Gold","percent_off":10,"prices":[]}`); err != nil {
		t.Fatal(err)
	}
	if call(GroupsGroupSet, `{"name":"Gold","percent_off":200,"prices":[]}`) == nil || shop.calls != 1 {
		t.Errorf("a request no shop could keep reached the shop (%d calls)", shop.calls)
	}
	shop.answer = GroupWriteAnswer{Refused: "because"}
	if call(GroupsAccessRemove, `{"record_id":"x"}`) == nil {
		t.Error("an unknown refusal left the shop")
	}
	shop.answer = GroupWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "x"}, Refused: GroupStale}
	if call(GroupsMemberEnd, `{"record_id":"x","revision":2}`) == nil {
		t.Error("an answer that is a record and a refusal left the shop")
	}
	if err := call(GroupsRead, `{}`); err != nil {
		t.Error(err)
	}
}

func TestAMembersOnlyItemSaysSoInOneLineAndLinksThisSite(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		m  CommerceMembersOnly
		ok bool
	}{
		"words":              {CommerceMembersOnly{Text: "Only for members"}, true},
		"words and a way in": {CommerceMembersOnly{Text: "Only for members", JoinLabel: "Join", JoinPath: "/club"}, true},
		"no words":           {CommerceMembersOnly{JoinLabel: "Join", JoinPath: "/club"}, false},
		"a label, no path":   {CommerceMembersOnly{Text: "x", JoinLabel: "Join"}, false},
		"another site":       {CommerceMembersOnly{Text: "x", JoinLabel: "Join", JoinPath: "https://evil.example"}, false},
		"two lines":          {CommerceMembersOnly{Text: "a\nb"}, false},
	} {
		if err := (CommerceProduct{ID: "A", MembersOnly: &tc.m}).Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
