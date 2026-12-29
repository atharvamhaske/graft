package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestWorkOSVerifiedAudit(t *testing.T) {
	const base = "../../../site/public/evidence/7a74gb7zcgpimnax"
	for _, v := range os.Environ() {
		if matches([]string{v}) > 0 {
			k, _, _ := strings.Cut(v, "=")
			t.Setenv(k, "")
		}
	}
	t.Setenv("PILOT_WORKOS_ORG", "org_Test")
	old := privateClient
	t.Cleanup(func() { privateClient = old })
	calls := 0
	status := 200
	reply := `{"success":true}`
	var receipt strings.Builder
	var report report
	if err := readWitnessReport(base+".json", &report); err != nil {
		t.Fatal(err)
	}
	privateClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != gatewayRoot+"custom_api/hidden/audit_logs/events" || r.Header.Get("Authorization") != "" || r.Header.Get("Api-Key") != "" || r.Header.Get("Idempotency-Key") != "org_Test-"+report.BundleSHA {
			t.Fatal("unexpected gateway request")
		}
		var body struct {
			Org   string `json:"organization_id"`
			Event struct {
				Action  string
				Targets []struct{ Type, ID string }
			}
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(data, &body) != nil || body.Org != "org_Test" || body.Event.Action != "audit.verified" || len(body.Event.Targets) != 1 || body.Event.Targets[0].ID != report.BundleSHA || body.Event.Targets[0].Type != "audit" || strings.Contains(string(data), report.ID) || strings.Contains(string(data), "qty") {
			t.Fatal("unexpected event")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	send := func(path string) error { receipt.Reset(); return workOS(t.Context(), path, base+".json", &receipt) }
	t.Setenv("PILOT_WORKOS_ROUTE", "custom_api/../hidden")
	if send(base+".zip") == nil {
		t.Fatal("unsafe route")
	}
	t.Setenv("PILOT_WORKOS_ROUTE", "custom_api/hidden")
	t.Setenv("WORKOS_API_KEY", "fixture")
	if send(base+".zip") == nil {
		t.Fatal("credential accepted")
	}
	t.Setenv("WORKOS_API_KEY", "")
	data, err := os.ReadFile(base + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	data[12] ^= 1
	bad := t.TempDir() + "/bad.zip"
	if err = os.WriteFile(bad, data, 0600); err != nil {
		t.Fatal(err)
	}
	if send(bad) == nil || calls != 0 {
		t.Fatal("unverified export")
	}
	for range 2 {
		if err = send(base + ".zip"); err != nil || strings.Contains(receipt.String(), "hidden") || !strings.Contains(receipt.String(), `"workos_confirmed":true`) {
			t.Fatalf("unexpected receipt %s %v", receipt.String(), err)
		}
	}
	for _, tc := range []struct {
		status int
		reply  string
	}{{403, "private details"}, {200, `{"success":false}`}, {200, "invalid"}} {
		status, reply = tc.status, tc.reply
		if err = send(base + ".zip"); err == nil || strings.Contains(receipt.String(), "workos_confirmed") || strings.Contains(err.Error(), "private details") {
			t.Fatal("provider failure mishandled")
		}
	}
	if calls != 5 {
		t.Fatalf("got %d calls", calls)
	}
}
