package nilda

// WHO PAYS THE IMPORT CHARGES, AND THE NUMBER THE TAX WAS CHARGED UNDER (shipping.carrier/v1, v0.98.0, EXPERIMENTAL).
//
// Two facts of a customs declaration cost a buyer money when a carrier drops them without a word: that the sender pays the
// import charges (IncotermDDP), and the sender's number in the scheme under which the destination's tax was charged at the
// sale (IOSS, VOEC, a GST or VAT number). A declaration that loses either is a parcel the buyer pays for a second time at
// the door. So a carrier says of each service what it files (CarrierService.FilesDDP, FilesTaxNumber), and nothing is
// bought of one that does not:
//
//   - CarrierMethods answers such a label "rejected", "unsupported", without the plugin's CreateLabel being asked, and
//     leaves the rates of such a service out of the answer: a plugin rebuilt with this SDK and otherwise unchanged is safe;
//   - Services.CreateShippingLabel asks the carrier's describe first, for a plugin built before this or in another
//     language, which may never look at the field.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The incoterms a customs declaration may name (Customs.Incoterm).
const (
	IncotermDAP = "DAP" // the receiver pays the import charges
	IncotermDDP = "DDP" // the sender pays them
)

// The kinds of number a destination's tax is charged under at the sale (CustomsTaxNumber.Kind).
const (
	CustomsNumberIOSS = "ioss" // the EU's import scheme
	CustomsNumberVOEC = "voec" // Norway's scheme for low-value goods
	CustomsNumberVAT  = "vat"  // a VAT registration in the destination
	CustomsNumberGST  = "gst"  // a GST registration in the destination
)

var customsNumberKinds = map[string]bool{CustomsNumberIOSS: true, CustomsNumberVOEC: true, CustomsNumberVAT: true, CustomsNumberGST: true}

// maxCustomsNumber is the longest tax number a declaration carries, in characters.
const maxCustomsNumber = 40

// CustomsTaxNumber is the sender's number in the scheme under which the destination's tax was charged at the sale.
type CustomsTaxNumber struct {
	// Kind is a CustomsNumber* constant.
	Kind string `json:"kind"`
	// Country is who issued it, ISO 3166-1 alpha-2: "NO", "GB", the member state for an IOSS number; "" where the shop does
	// not know.
	Country string `json:"country,omitempty"`
	Number  string `json:"number"`
}

// Validate refuses a number no customs form could carry.
func (n CustomsTaxNumber) Validate() error {
	switch {
	case !customsNumberKinds[n.Kind]:
		return fmt.Errorf("nilda: a customs tax number's kind is ioss, voec, vat or gst, got %q", n.Kind)
	case n.Country != "" && !countryCode.MatchString(n.Country):
		return fmt.Errorf("nilda: a customs tax number's country is an ISO 3166-1 alpha-2 code, got %q", n.Country)
	case n.Number == "" || len(n.Number) > maxCustomsNumber || strings.ContainsFunc(n.Number, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == ' ' || r == '-' || r == '.' || r == '/')
	}):
		return fmt.Errorf("nilda: a customs tax number is 1 to %d letters, digits, spaces, dots, hyphens and slashes", maxCustomsNumber)
	}
	return nil
}

// ErrCarrierCustomsUnfiled refuses a label whose customs declaration asks what the service does not say it files. No label
// was bought.
var ErrCarrierCustomsUnfiled = errors.New("nilda: the carrier does not file what this customs declaration asks")

// Unfiled says, in words, what c asks of customs that the service does not say it files; "" when it files it all, or when c
// is nil or an ordinary DAP declaration. A shop asks it of the services it offers for an order sold on such terms.
func (s CarrierService) Unfiled(c *Customs) string {
	switch {
	case c == nil:
	case c.Incoterm == IncotermDDP && !s.FilesDDP:
		return "it does not send a parcel with the import charges paid by the sender (DDP)"
	case c.TaxNumber != nil && !s.FilesTaxNumber:
		return "it does not give customs the number the tax was charged under"
	}
	return ""
}

// asksOfCustoms is whether a declaration says anything a carrier must say it files.
func asksOfCustoms(c *Customs) bool {
	return c != nil && (c.Incoterm == IncotermDDP || c.TaxNumber != nil)
}

// unfiledBy is Unfiled for a service named by its key: one the carrier does not describe files nothing that is known.
func (d CarrierDescription) unfiledBy(service string, c *Customs) string {
	for _, s := range d.Services {
		if s.Key == service {
			return s.Unfiled(c)
		}
	}
	return CarrierService{}.Unfiled(c)
}

// labelCustomsRule answers, without asking the carrier to buy, a label whose customs declaration asks what its service does
// not file.
func labelCustomsRule(ctx context.Context, c Carrier, req LabelRequest) (*LabelResult, error) {
	if !asksOfCustoms(req.Customs) {
		return nil, nil
	}
	d, err := c.DescribeCarrier(ctx)
	if err != nil {
		return nil, err
	}
	if why := d.unfiledBy(req.Service, req.Customs); why != "" {
		return &LabelResult{Status: LabelRejected, FailureCode: CarrierUnsupported, FailureMessage: "no label was bought: " + why}, nil
	}
	return nil, nil
}

// customsRatesFor leaves out the rates of services that do not file what the question's customs declaration asks; with none
// left the answer is "no_service", said why.
func customsRatesFor(ctx context.Context, c Carrier, req RatesRequest, res RatesResult) (RatesResult, error) {
	if !asksOfCustoms(req.Customs) || len(res.Rates) == 0 {
		return res, nil
	}
	d, err := c.DescribeCarrier(ctx)
	if err != nil {
		return res, err
	}
	kept, why := make([]CarrierRate, 0, len(res.Rates)), ""
	for _, r := range res.Rates {
		if w := d.unfiledBy(r.Service, req.Customs); w != "" {
			why = w
			continue
		}
		kept = append(kept, r)
	}
	if len(kept) == 0 {
		return RatesResult{Status: RatesNoService, FailureCode: CarrierUnsupported, FailureMessage: "no service of this carrier fits: " + why}, nil
	}
	res.Rates = kept
	return res, nil
}

// carrierFiles asks the carrier, before a label is bought, whether the service files what the declaration asks.
func (s *Services) carrierFiles(ctx context.Context, provider string, req LabelRequest) error {
	if !asksOfCustoms(req.Customs) {
		return nil
	}
	var d CarrierDescription
	if err := s.callOne(ctx, provider, CarrierDescribe, json.RawMessage(`{}`), "", &d); err != nil {
		return err
	}
	if why := d.unfiledBy(req.Service, req.Customs); why != "" {
		return fmt.Errorf("%w: %s", ErrCarrierCustomsUnfiled, why)
	}
	return nil
}
