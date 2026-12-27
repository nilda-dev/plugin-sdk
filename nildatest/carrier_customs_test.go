package nildatest

import (
	"context"
	"errors"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// deafCarrier is a carrier plugin written before v0.98.0 or in another language: it answers for itself, with none of this
// SDK's guards, and never looks at who pays the import charges.
type deafCarrier struct{ bought int }

func (d *deafCarrier) ServiceMethods() []nilda.ServiceMethod {
	return []nilda.ServiceMethod{
		nilda.Serves(nilda.ContractShippingCarrier, nilda.CarrierDescribe, func(context.Context, struct{}) (nilda.CarrierDescription, error) {
			return nilda.CarrierDescription{Name: "Old Post", Services: []nilda.CarrierService{{Key: "std", Label: "Standard"}}}, nil
		}),
		nilda.Serves(nilda.ContractShippingCarrier, nilda.CarrierLabelCreate, func(context.Context, nilda.LabelRequest) (nilda.LabelResult, error) {
			d.bought++
			return nilda.LabelResult{Status: nilda.LabelPurchased, ProviderRef: "o1", TrackingNumber: "OP1"}, nil
		}),
	}
}

// THE SHOP'S SIDE ASKS FIRST: a carrier that never says it files DDP or a tax number is not sent the label, however it would
// have answered; one that says so buys it, and an ordinary label costs no call more.
func TestALabelOnTermsACarrierDoesNotKnowIsNotBought(t *testing.T) {
	ctx := context.Background()
	desk := NewServices()
	old := &deafCarrier{}
	desk.Provider("oldpost", old)
	rate := nilda.CarrierRate{Service: "std", Title: "Standard", AmountMinor: 900, Currency: "EUR"}
	silent, able := NewStubCarrier("Silent", rate), NewStubCarrier("Able", rate)
	able.DDP, able.TaxNumbers = true, true
	desk.Provider("silent", silent)
	desk.Provider("able", able)
	core, _, srv := desk.Core("shop", nilda.ContractShippingCarrier)
	defer srv.Close()
	ship := core.API().Services()

	label := func(key string, c *nilda.Customs) nilda.LabelRequest {
		return nilda.LabelRequest{Key: key, Service: "std", Origin: addr("AT"), Destination: addr("NO"),
			Parcels: []nilda.Parcel{{WeightGrams: 800}}, Customs: c}
	}
	items := []nilda.CustomsItem{{Description: "Candle", Quantity: 1, UnitValueMinor: 2000}}
	ddp := &nilda.Customs{Currency: "EUR", Incoterm: nilda.IncotermDDP, Items: items}
	numbered := &nilda.Customs{Currency: "EUR", Items: items,
		TaxNumber: &nilda.CustomsTaxNumber{Kind: nilda.CustomsNumberVOEC, Country: "NO", Number: "2012345"}}

	for _, provider := range []string{"oldpost", "silent"} {
		for name, c := range map[string]*nilda.Customs{"ddp": ddp, "number": numbered} {
			if _, err := ship.CreateShippingLabel(ctx, provider, label(name, c)); !errors.Is(err, nilda.ErrCarrierCustomsUnfiled) {
				t.Errorf("%s, %s: %v, want ErrCarrierCustomsUnfiled", provider, name, err)
			}
		}
	}
	if old.bought != 0 || silent.Bought() != 0 {
		t.Errorf("labels were bought all the same: %d and %d", old.bought, silent.Bought())
	}
	for name, c := range map[string]*nilda.Customs{"ddp": ddp, "number": numbered} {
		if res, err := ship.CreateShippingLabel(ctx, "able", label(name, c)); err != nil || res.Status != nilda.LabelPurchased {
			t.Errorf("a carrier that files it, %s: %+v %v", name, res, err)
		}
	}
	before := len(desk.Calls())
	dap := &nilda.Customs{Currency: "EUR", Incoterm: nilda.IncotermDAP, Items: items}
	if res, err := ship.CreateShippingLabel(ctx, "oldpost", label("dap", dap)); err != nil || res.Status != nilda.LabelPurchased {
		t.Errorf("an ordinary declaration: %+v %v", res, err)
	}
	if n := len(desk.Calls()) - before; n != 1 {
		t.Errorf("an ordinary label made %d calls, want the one it always made", n)
	}
}
