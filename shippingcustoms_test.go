package nilda

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// customsCarrier says what each of its services files, and counts what it was asked to buy.
type customsCarrier struct {
	fakeCarrier
	services []CarrierService
	bought   int
}

func (c *customsCarrier) DescribeCarrier(context.Context) (CarrierDescription, error) {
	return CarrierDescription{Name: "Border Post", Services: c.services}, nil
}

func (c *customsCarrier) CreateLabel(context.Context, LabelRequest) (LabelResult, error) {
	c.bought++
	return LabelResult{Status: LabelPurchased, ProviderRef: "b1", TrackingNumber: "BP1"}, nil
}

func declared(incoterm string, n *CustomsTaxNumber) *Customs {
	return &Customs{Currency: "EUR", Incoterm: incoterm, TaxNumber: n,
		Items: []CustomsItem{{Description: "Candle", Quantity: 1, UnitValueMinor: 2000}}}
}

func voec() *CustomsTaxNumber {
	return &CustomsTaxNumber{Kind: CustomsNumberVOEC, Country: "NO", Number: "2012345"}
}

func customsLabel(service string, c *Customs) LabelRequest {
	return LabelRequest{Key: "order-7-1", Service: service, Origin: shipFrom(), Destination: shipTo(),
		Parcels: []Parcel{{WeightGrams: 500}}, Customs: c}
}

// NOTHING IS BOUGHT ON OTHER TERMS THAN THE SHOP ASKED: a service that does not say it files DDP or the tax number is refused
// before the plugin is asked, one the carrier does not describe too; an ordinary declaration is bought as it was.
func TestACarrierNeverDropsWhatItWasAskedToFile(t *testing.T) {
	c := &customsCarrier{services: []CarrierService{{Key: "std", Label: "Standard"},
		{Key: "ddp", Label: "Paid", FilesDDP: true}, {Key: "all", Label: "All", FilesDDP: true, FilesTaxNumber: true}}}
	for _, tc := range []struct {
		name, service string
		customs       *Customs
		bought        bool
	}{
		{"no declaration", "std", nil, true},
		{"DAP", "std", declared("DAP", nil), true},
		{"nothing said is DAP", "std", declared("", nil), true},
		{"DDP to a service that says nothing", "std", declared("DDP", nil), false},
		{"a tax number to a service that says nothing", "std", declared("", voec()), false},
		{"DDP to a service that files it", "ddp", declared("DDP", nil), true},
		{"both to a service that files one", "ddp", declared("DDP", voec()), false},
		{"both to a service that files both", "all", declared("DDP", voec()), true},
		{"DDP to a service nobody described", "other", declared("DDP", nil), false},
	} {
		c.bought = 0
		out, err := callAnyCarrier(t, c, CarrierLabelCreate, customsLabel(tc.service, tc.customs))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var res LabelResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		if (c.bought == 1) != tc.bought || (res.Status == LabelPurchased) != tc.bought {
			t.Errorf("%s: bought %d, answered %+v", tc.name, c.bought, res)
		}
		if !tc.bought && (res.Status != LabelRejected || res.FailureCode != CarrierUnsupported || res.FailureMessage == "") {
			t.Errorf("%s: refused as %+v, want rejected and unsupported, in words", tc.name, res)
		}
	}
}

// A PRICE IS FOR WHAT WAS ASKED: the rates of a service that cannot send it so are left out, and none left is said why.
func TestRatesForTermsAServiceDoesNotFileAreLeftOut(t *testing.T) {
	rate := func(service string) CarrierRate {
		return CarrierRate{Service: service, Title: service, AmountMinor: 900, Currency: "EUR"}
	}
	c := &customsCarrier{services: []CarrierService{{Key: "std", Label: "Standard"}, {Key: "ddp", Label: "Paid", FilesDDP: true}}}
	ask := func(customs *Customs, rates ...CarrierRate) RatesResult {
		t.Helper()
		c.rates = RatesResult{Status: RatesOK, Rates: rates}
		out, err := callAnyCarrier(t, c, CarrierRates, RatesRequest{Origin: shipFrom(), Destination: shipTo(),
			Parcels: []Parcel{{WeightGrams: 500}}, Currency: "EUR", Customs: customs})
		if err != nil {
			t.Fatal(err)
		}
		var res RatesResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := ask(declared("DAP", nil), rate("std"), rate("ddp")); len(res.Rates) != 2 {
		t.Errorf("DAP: %+v, want both", res)
	}
	if res := ask(declared("DDP", nil), rate("std"), rate("ddp")); len(res.Rates) != 1 || res.Rates[0].Service != "ddp" {
		t.Errorf("DDP: %+v, want the one that files it", res)
	}
	if res := ask(declared("DDP", nil), rate("std")); res.Status != RatesNoService || !strings.Contains(res.FailureMessage, "DDP") {
		t.Errorf("DDP with no such service: %+v", res)
	}
}

// A DECLARATION'S OWN RULES: the two incoterms, and a number a customs form could carry.
func TestACustomsDeclarationNamesItsTermsAndNumber(t *testing.T) {
	for _, term := range []string{"", IncotermDAP, IncotermDDP} {
		if err := declared(term, voec()).Validate(); err != nil {
			t.Errorf("%q: %v", term, err)
		}
	}
	for _, term := range []string{"ddp", "EXW", "DDP "} {
		if declared(term, nil).Validate() == nil {
			t.Errorf("the incoterm %q was taken", term)
		}
	}
	for name, n := range map[string]CustomsTaxNumber{
		"no kind":        {Number: "1"},
		"another kind":   {Kind: "eori", Number: "1"},
		"no number":      {Kind: CustomsNumberIOSS},
		"a line break":   {Kind: CustomsNumberIOSS, Number: "IM1\n2"},
		"too long":       {Kind: CustomsNumberIOSS, Number: strings.Repeat("1", maxCustomsNumber+1)},
		"country's name": {Kind: CustomsNumberVOEC, Country: "Norway", Number: "2012345"},
	} {
		if declared("", &n).Validate() == nil {
			t.Errorf("%s: %+v was taken", name, n)
		}
	}
	if raw, _ := json.Marshal(declared("DAP", nil)); strings.Contains(string(raw), "tax_number") {
		t.Errorf("a declaration without a number says one: %s", raw)
	}
}

// A CARRIER'S OWN DESCRIPTION, as it left before this: read by the shop's side as filing neither.
func TestAnOlderCarriersDescriptionFilesNeither(t *testing.T) {
	var d CarrierDescription
	if err := json.Unmarshal([]byte(`{"name":"Old Post","services":[{"key":"std","label":"Standard","supports":["customs"]}]}`), &d); err != nil {
		t.Fatal(err)
	}
	if d.Services[0].Unfiled(declared("DDP", nil)) == "" || d.Services[0].Unfiled(declared("", voec())) == "" {
		t.Error("an older carrier is taken to file what it never heard of")
	}
	if d.Services[0].Unfiled(declared("DAP", nil)) != "" || d.Services[0].Unfiled(nil) != "" {
		t.Error("an ordinary declaration is refused")
	}
}
