package nilda

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A SETTINGS PAGE'S LIVE STATUS (v0.79.0): the page names one of the plugin's own report pages, and that report's
// Status is the headline Core draws above the form. These hold the two wire words and the rules Core applies.

func TestASettingsPageNamesItsStatusReportOnTheWire(t *testing.T) {
	b, err := json.Marshal(AdminPage{Key: "settings", Label: "Settings", Kind: AdminPageSettings, Status: "connection"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"status":"connection"`) {
		t.Errorf("the page's status travels as %s; Core reads \"status\"", b)
	}
	b, _ = json.Marshal(AdminPage{Key: "settings", Label: "Settings", Kind: AdminPageSettings})
	if strings.Contains(string(b), `"status"`) {
		t.Errorf("a page without a status writes the key anyway: %s", b)
	}
}

func TestAReportsStatusTravelsInTheWordsCoreReads(t *testing.T) {
	out, handled, err := DispatchAdminReport(context.Background(), AdminReportHook, []byte(`{"page":"connection"}`),
		func(context.Context, AdminReportRequest) (AdminReportResult, error) {
			return AdminReportResult{Status: &ReportStatus{OK: false, Headline: "Not connected", Reason: "No key is set"}}, nil
		})
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	var wire map[string]any
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatal(err)
	}
	st, ok := wire["status"].(map[string]any)
	if !ok {
		t.Fatalf("the status is not under \"status\": %s", out)
	}
	if st["ok"] != false || st["headline"] != "Not connected" || st["reason"] != "No key is set" {
		t.Errorf("the status travels as %v; Core reads ok, headline and reason", st)
	}
	// ok is always written: a red status must not read as a missing key.
	if !strings.Contains(string(out), `"ok":false`) {
		t.Errorf("a red status drops its ok: %s", out)
	}
}

func TestValidateStatusHoldsCoresRule(t *testing.T) {
	pages := []AdminPage{
		{Key: "settings", Label: "Settings", Kind: AdminPageSettings, Status: "connection"},
		{Key: "connection", Label: "Connection", Kind: AdminPageReport},
		{Key: "orders", Label: "Orders", Kind: AdminPageList},
	}
	if err := pages[0].ValidateStatus(pages); err != nil {
		t.Errorf("a settings page naming its own report is refused: %v", err)
	}
	if err := pages[1].ValidateStatus(pages); err != nil {
		t.Errorf("a page with no status is refused: %v", err)
	}
	for _, c := range []struct {
		name string
		page AdminPage
		want string
	}{
		{"names nothing declared", AdminPage{Key: "settings", Kind: AdminPageSettings, Status: "health"}, "not a report page"},
		{"names a list page", AdminPage{Key: "settings", Kind: AdminPageSettings, Status: "orders"}, "not a report page"},
		{"names itself", AdminPage{Key: "settings", Kind: AdminPageSettings, Status: "settings"}, "not a report page"},
		{"is a report", AdminPage{Key: "sales", Kind: AdminPageReport, Status: "connection"}, "only a settings page"},
		{"is a list", AdminPage{Key: "orders", Kind: AdminPageList, Status: "connection"}, "only a settings page"},
	} {
		err := c.page.ValidateStatus(pages)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error saying %q", c.name, err, c.want)
		}
	}
}

func TestReportStatusValidate(t *testing.T) {
	ok := []ReportStatus{
		{OK: true, Headline: "Connected — test mode"},
		{OK: false, Headline: "Not connected", Reason: "No key is set"},
		{OK: false, Headline: "Not connected"},
	}
	for _, s := range ok {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v is refused: %v", s, err)
		}
	}
	long := strings.Repeat("x", MaxReportStatusHeadlineLen+1)
	for _, c := range []struct {
		name string
		s    ReportStatus
		want string
	}{
		{"no headline", ReportStatus{OK: true}, "needs a headline"},
		{"a blank headline", ReportStatus{OK: true, Headline: "  "}, "needs a headline"},
		{"a long headline", ReportStatus{OK: true, Headline: long}, "longer than"},
		{"a long reason", ReportStatus{Headline: "Not connected", Reason: strings.Repeat("y", MaxAdminNoticeLen+1)}, "longer than"},
		{"a reason on a green status", ReportStatus{OK: true, Headline: "Connected", Reason: "but"}, "only a status that is not OK"},
		{"a line break in the headline", ReportStatus{OK: true, Headline: "Connected\nlive"}, "one line"},
	} {
		err := c.s.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error saying %q", c.name, err, c.want)
		}
	}
	// AdminReportResult.Validate holds the status too, so one call in a plugin's test checks the whole answer.
	bad := AdminReportResult{Status: &ReportStatus{OK: true}}
	if err := bad.Validate(AdminPage{Key: "connection", Kind: AdminPageReport}); err == nil {
		t.Error("a report whose status has no headline passes AdminReportResult.Validate")
	}
	good := AdminReportResult{Status: &ReportStatus{OK: true, Headline: "Connected — live mode"}}
	if err := good.Validate(AdminPage{Key: "connection", Kind: AdminPageReport}); err != nil {
		t.Errorf("a report with a good status fails AdminReportResult.Validate: %v", err)
	}
}
