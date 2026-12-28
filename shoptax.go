package nilda

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// WHAT A SHOP SOLD WHERE (shop.tax/v1, TAX_PROVIDER.md §6). EXPERIMENTAL.
//
// A US state asks a seller to register once their sales into it reach the state's line. A plugin that watches those lines
// needs sums, not orders: this contract gives the shop's sales by region and month, and nothing of any buyer.

// ContractShopTax is the shop's read for a tax plugin.
const ContractShopTax = "shop.tax/v1"

// ShopTaxSales is its one method.
const ShopTaxSales = "sales.by_region"

// MaxShopTaxMonths is the longest period of one read.
const MaxShopTaxMonths = 36

var taxMonth = regexp.MustCompile(`^20[0-9]{2}-(0[1-9]|1[0-2])$`)

// RegionSalesRequest asks for a country's sales, month by month. From and To are months, "2026-01", both included.
type RegionSalesRequest struct {
	Country string `json:"country"`
	From    string `json:"from"`
	To      string `json:"to"`
}

// Validate refuses a period that is none, or longer than the contract reads at once.
func (r RegionSalesRequest) Validate() error {
	if err := validCountry("the country", r.Country); err != nil {
		return err
	}
	if !taxMonth.MatchString(r.From) || !taxMonth.MatchString(r.To) || r.To < r.From {
		return errors.New(`nilda: a period is from one month to a later one or the same, each as "2026-01"`)
	}
	from, _ := time.Parse("2006-01", r.From)
	to, _ := time.Parse("2006-01", r.To)
	if n := (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month()) + 1; n > MaxShopTaxMonths {
		return fmt.Errorf("nilda: a period is at most %d months", MaxShopTaxMonths)
	}
	return nil
}

// RegionSales is what was sold into one region in one month, in one currency.
type RegionSales struct {
	// Region is the region's code ("CA"); "" for sales whose address names none the shop knows, which are never left out.
	Region   string `json:"region"`
	Month    string `json:"month"`
	Currency string `json:"currency"`
	// Orders is how many sales there were, those refunded since included: a state counts them.
	Orders int64 `json:"orders"`
	// SalesMinor is the money that came in for them, delivery and fees included, without tax and less what went back. A
	// refund counts in the month of its sale.
	SalesMinor int64 `json:"sales_minor"`
	// RefundedMinor is what went back of the money that came in, without its tax: with SalesMinor it is what was sold before refunds,
	// which a state whose rule says gross sales counts. A payment made twice and given back is in it too, so the sum may be more than
	// was sold, never less.
	RefundedMinor int64 `json:"refunded_minor,omitempty"`
	// TaxedOrders and TaxedSalesMinor are the part of both that carried tax.
	TaxedOrders     int64 `json:"taxed_orders"`
	TaxedSalesMinor int64 `json:"taxed_sales_minor"`
	// TaxMinor is the tax charged on them, less the tax of what went back.
	TaxMinor int64 `json:"tax_minor"`
	// MarketplaceOrders and MarketplaceSalesMinor are the part of Orders and SalesMinor sold through a marketplace: some
	// states count such sales towards a seller's line and some do not. Absent: none, or a shop that cannot tell them apart.
	MarketplaceOrders     int64 `json:"marketplace_orders,omitempty"`
	MarketplaceSalesMinor int64 `json:"marketplace_sales_minor,omitempty"`
	// MarketplaceRefundedMinor is their part of RefundedMinor.
	MarketplaceRefundedMinor int64 `json:"marketplace_refunded_minor,omitempty"`
}

// RegionSalesAnswer is a period's sales. A region and month without any is not listed.
type RegionSalesAnswer struct {
	// TimeZone is where a month begins and ends: the shop's own, an IANA name.
	TimeZone string        `json:"time_zone"`
	Sales    []RegionSales `json:"sales"`
}

// ValidateFor refuses sums of another period, or a region counted twice.
func (a RegionSalesAnswer) ValidateFor(r RegionSalesRequest) error {
	if err := attributeText("the shop's time zone", a.TimeZone, 64, true); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, s := range a.Sales {
		if err := errors.Join(attributeText("a region", s.Region, 10, false), taxCurrency("a sum's currency", s.Currency)); err != nil {
			return err
		}
		key := strings.Join([]string{s.Region, s.Month, s.Currency}, "|")
		switch {
		case !taxMonth.MatchString(s.Month) || s.Month < r.From || s.Month > r.To:
			return fmt.Errorf("nilda: the month %q was not asked about", s.Month)
		case seen[key]:
			return fmt.Errorf("nilda: %s is there twice", key)
		case s.Orders < 1 || s.TaxedOrders < 0 || s.TaxedOrders > s.Orders || s.SalesMinor < 0 || s.TaxMinor < 0 ||
			s.TaxedSalesMinor < 0 || s.TaxedSalesMinor > s.SalesMinor || s.MarketplaceOrders < 0 || s.MarketplaceOrders > s.Orders ||
			s.MarketplaceSalesMinor < 0 || s.MarketplaceSalesMinor > s.SalesMinor || s.RefundedMinor < 0 ||
			s.MarketplaceRefundedMinor < 0 || s.MarketplaceRefundedMinor > s.RefundedMinor:
			return fmt.Errorf("nilda: the sums of %s do not hold together", key)
		}
		seen[key] = true
	}
	return nil
}

// ShopTaxProvider is the shop. Declare "provides": ["shop.tax/v1"] with service_provider; Serve finds it by itself.
type ShopTaxProvider interface {
	SalesByRegion(ctx context.Context, req RegionSalesRequest) (RegionSalesAnswer, error)
}

// ShopTaxMethods are the shop's methods, checking the request before the shop sees it and the answer before it leaves.
func ShopTaxMethods(p ShopTaxProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopTax, ShopTaxSales, func(ctx context.Context, req RegionSalesRequest) (RegionSalesAnswer, error) {
			if err := req.Validate(); err != nil {
				return RegionSalesAnswer{}, err
			}
			a, err := p.SalesByRegion(ctx, req)
			if err != nil {
				return RegionSalesAnswer{}, err
			}
			if a.Sales == nil {
				a.Sales = []RegionSales{} // none is an empty list on the wire, never null
			}
			if err := a.ValidateFor(req); err != nil {
				return RegionSalesAnswer{}, err
			}
			return a, nil
		}),
	}
}

// SalesByRegion asks the shop what it sold where.
func (s *Services) SalesByRegion(ctx context.Context, req RegionSalesRequest) (RegionSalesAnswer, error) {
	if err := req.Validate(); err != nil {
		return RegionSalesAnswer{}, err
	}
	res, err := s.Call(ctx, ContractShopTax, ShopTaxSales, req, ServiceCallOptions{})
	if err != nil {
		return RegionSalesAnswer{}, err
	}
	if len(res.Answers) == 0 {
		return RegionSalesAnswer{}, fmt.Errorf("nilda: no shop answered %s %s", ContractShopTax, ShopTaxSales)
	}
	var a RegionSalesAnswer
	if err := res.Answers[0].Decode(&a); err != nil {
		return RegionSalesAnswer{}, err
	}
	return a, a.ValidateFor(req)
}
