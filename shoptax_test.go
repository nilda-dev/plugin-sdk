package nilda

import "testing"

// shopTaxV1 is the shop's sales by region (TAX_PROVIDER.md §6): sums for a plugin that watches the states' lines.
var shopTaxV1 = contractDef{
	name:   ContractShopTax,
	status: ContractExperimental,
	description: "The shop's sales by region and month, as sums with nothing of any buyer, for a tax plugin that watches where a seller must " +
		"register (TAX_PROVIDER.md).",
	methods: []methodDef{
		{ContractMethod{Name: ShopTaxSales, AnsweredBy: "provider", RetryClass: "failure", Fallback: "block", Idempotent: true, Agent: "none",
			AgentReason: "the owner and their assistant read the same figures in the tax plugin's report and in the shop's own reports",
			Description: "EXPERIMENTAL. What was sold into a country's regions, month by month: how many sales, their money without tax and less what went back, what went back, and the part of both that carried tax or was sold through a marketplace."},
			RegionSalesRequest{}, RegionSalesAnswer{}},
	},
}

func TestSalesByRegionHoldTogether(t *testing.T) {
	req := RegionSalesRequest{Country: "US", From: "2025-01", To: "2026-12"}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]RegionSalesRequest{
		"no country":        {From: "2026-01", To: "2026-02"},
		"no month":          {Country: "US", From: "2026", To: "2026-02"},
		"a thirteenth":      {Country: "US", From: "2026-13", To: "2027-01"},
		"backwards":         {Country: "US", From: "2026-02", To: "2026-01"},
		"more than 3 years": {Country: "US", From: "2023-12", To: "2026-12"},
	} {
		if r.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	good := func() RegionSalesAnswer {
		return RegionSalesAnswer{TimeZone: "Europe/Vienna", Sales: []RegionSales{
			{Region: "CA", Month: "2026-11", Currency: "USD", Orders: 3, SalesMinor: 9000, TaxedOrders: 1, TaxedSalesMinor: 3000, TaxMinor: 217,
				MarketplaceOrders: 2, MarketplaceSalesMinor: 6000, RefundedMinor: 500, MarketplaceRefundedMinor: 500},
			{Region: "", Month: "2026-11", Currency: "USD", Orders: 1, SalesMinor: 0}}}
	}
	if err := good().ValidateFor(req); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*RegionSalesAnswer){
		"no time zone":               func(a *RegionSalesAnswer) { a.TimeZone = "" },
		"another month":              func(a *RegionSalesAnswer) { a.Sales[0].Month = "2024-12" },
		"a region twice":             func(a *RegionSalesAnswer) { a.Sales[1] = a.Sales[0] },
		"sums of no order":           func(a *RegionSalesAnswer) { a.Sales[0].Orders = 0 },
		"more taxed than sold":       func(a *RegionSalesAnswer) { a.Sales[0].TaxedSalesMinor = 9001 },
		"more taxed orders than all": func(a *RegionSalesAnswer) { a.Sales[0].TaxedOrders = 4 },
		"more on marketplaces":       func(a *RegionSalesAnswer) { a.Sales[0].MarketplaceSalesMinor = 9001 },
		"more given back there":      func(a *RegionSalesAnswer) { a.Sales[0].MarketplaceRefundedMinor = 501 },
		"a refund below 0":           func(a *RegionSalesAnswer) { a.Sales[1].RefundedMinor = -1 },
		"more orders there than all": func(a *RegionSalesAnswer) { a.Sales[0].MarketplaceOrders = 4 },
		"a currency that is none":    func(a *RegionSalesAnswer) { a.Sales[0].Currency = "usd" },
	} {
		a := good()
		spoil(&a)
		if a.ValidateFor(req) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
