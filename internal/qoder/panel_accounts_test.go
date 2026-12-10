package qoder

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

func panelRequest(t *testing.T, method, path string, query url.Values) pluginapi.ManagementResponse {
	t.Helper()
	raw, err := handleManagement(mustJSON(pluginapi.ManagementRequest{Method: method, Path: path, Query: query}))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope
	var res pluginapi.ManagementResponse
	if err := json.Unmarshal(raw, &env); err != nil || !env.OK {
		t.Fatalf("bad envelope: %v", err)
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPanelAccountManagementRead(t *testing.T) {
	previousHost, previousBase := hostCall, billingBaseOverride
	t.Cleanup(func() { hostCall = previousHost; billingBaseOverride = previousBase })
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer test-international" {
			t.Errorf("unexpected management observation: %s %s", r.Method, r.URL.Path)
		}
		for header := range r.Header {
			if strings.HasPrefix(strings.ToLower(header), "cosy-") || header == "Cookie" {
				t.Errorf("unexpected header %s", header)
			}
		}
		switch r.URL.Path {
		case "/api/v2/quota/usage":
			_, _ = w.Write([]byte(`{"userQuota":{"remaining":0},"addOnQuota":{"remaining":3.5,"total":6}}`))
		case "/sash/api/v1/me/campaigns":
			_, _ = w.Write([]byte(`{"campaigns":[{"campaignKey":"intl_daily_check_in","claimStatus":"CLAIMABLE"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	billingBaseOverride = func(region string) string {
		if region != "intl" {
			t.Errorf("wrong region: %s", region)
		}
		return upstream.URL
	}
	files := []pluginapi.HostAuthFileEntry{
		{AuthIndex: "i", Label: "International", Name: "qoder-i.json", Provider: "qoder"},
		{AuthIndex: "c", Name: "qoder-cn.json", Disabled: true},
		{AuthIndex: "other", Name: "qoder-lookalike.json", Type: "other"},
		{AuthIndex: "stale", Name: "qoder-stale.json"},
		{AuthIndex: "reassigned", Name: "qoder-reassigned.json", Type: "qoder"},
	}
	gets := 0
	hostCall = func(method string, data []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostAuthList:
			return okEnvelope(rpcHostAuthListResponse{Files: files})
		case pluginabi.MethodHostAuthGet:
			var req struct {
				Index string `json:"auth_index"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				t.Fatal(err)
			}
			gets++
			for _, f := range files {
				if f.AuthIndex != req.Index {
					continue
				}
				s := `{"type":"qoder","region":"intl","accessToken":"test-international"}`
				if req.Index == "stale" {
					s = `{"type":"other","accessToken":"sensitive"}`
				}
				if req.Index == "reassigned" {
					s = `{"provider":"other","accessToken":"sensitive"}`
				}
				return okEnvelope(rpcHostAuthGetResponse{AuthIndex: req.Index, Name: f.Name, JSON: []byte(s)})
			}
		}
		t.Fatalf("unexpected host callback: %s", method)
		return nil, nil
	}
	base := loadedManagementBasePath() + "/" + providerName
	res := panelRequest(t, "GET", base+"/accounts", nil)
	var list struct {
		Accounts []panelAccount `json:"accounts"`
	}
	if err := json.Unmarshal(res.Body, &list); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || len(list.Accounts) != 4 || list.Accounts[0].Name != "International" || res.Headers.Get("Cache-Control") != "no-store" || gets != 0 || requests.Load() != 0 {
		t.Fatalf("list response: %s", res.Body)
	}
	for _, tc := range []struct {
		q      url.Values
		status int
	}{
		{nil, 400}, {url.Values{"auth_index": {"i", "c"}}, 400}, {url.Values{"auth_index": {"other"}}, 404}, {url.Values{"auth_index": {"stale"}}, 404}, {url.Values{"auth_index": {"reassigned"}}, 404}, {url.Values{"auth_index": {"c"}}, 200},
	} {
		res = panelRequest(t, "GET", base+"/account", tc.q)
		if res.StatusCode != tc.status {
			t.Fatalf("query %v: status %d", tc.q, res.StatusCode)
		}
	}
	if requests.Load() != 0 || gets != 3 {
		t.Fatalf("unexpected reads before detail: %d upstream %d host.get", requests.Load(), gets)
	}
	res = panelRequest(t, "GET", base+"/account", url.Values{"auth_index": {"i"}})
	var detail panelDetail
	if err := json.Unmarshal(res.Body, &detail); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || detail.Checkin != "claimable" || detail.Region != "intl" || detail.Credits == nil || detail.Credits.TotalRemain != 3.5 || len(detail.Credits.Packages) != 2 || detail.Credits.Packages[0].Used != nil || requests.Load() != 2 || len(detail.Errors) > 0 || strings.Contains(string(res.Body), "test-international") {
		t.Fatalf("detail result: %s", res.Body)
	}
	if _, err := time.Parse(time.RFC3339, detail.ObservedAt); err != nil {
		t.Fatal(err)
	}
	res = panelRequest(t, "GET", "/v0/resource/plugins/"+providerName+"/panel", url.Values{"auth_index": {"i"}})
	if res.StatusCode != 200 || strings.Contains(string(res.Body), "International") || gets != 4 || requests.Load() != 2 {
		t.Fatal("public menu must not perform account reads")
	}
	if res = panelRequest(t, "POST", base+"/account", nil); res.StatusCode != 404 {
		t.Fatal("panel accepted write")
	}
	raw, err := handleMethod("quota.fetch", mustJSON(map[string]string{"auth_index": "i", "provider": providerName}))
	if err != nil {
		t.Fatal(err)
	}
	var native envelope
	if err := json.Unmarshal(raw, &native); err != nil || !native.OK {
		t.Fatalf("native quota fetch failed: %v", err)
	}
	var quota struct {
		Summary []quotaMetric `json:"summary"`
	}
	if err := json.Unmarshal(native.Result, &quota); err != nil {
		t.Fatal(err)
	}
	if len(quota.Summary) != 3 || quota.Summary[0].Value != 3.5 || quota.Summary[1].Value != 0 ||
		quota.Summary[2].Value != 3.5 || quota.Summary[2].Label != "附加额度" || requests.Load() != 3 {
		t.Fatalf("native quota response: %s", native.Result)
	}

}

func TestPanelCreditsPresence(t *testing.T) {
	for _, tc := range []struct {
		json  string
		known bool
		value float64
	}{
		{`{}`, false, 0}, {`{"userQuota":{}}`, false, 0}, {`{"userQuota":{"remaining":null}}`, false, 0},
		{`{"userQuota":{"remaining":5},"dedicatedResourcePackages":[{}]}`, false, 0},
		{`{"userQuota":{"remaining":0}}`, true, 0}, {`{"userQuota":{"remaining":0.25},"orgResourcePackage":{"remaining":20}}`, true, 20.25},
	} {
		var doc panelQuotaDocument
		if err := json.Unmarshal([]byte(tc.json), &doc); err != nil {
			t.Fatal(err)
		}
		credits, err := doc.credits()
		if (err == nil) != tc.known || (credits != nil && credits.TotalRemain != tc.value) {
			t.Fatalf("input %s returned %+v (%v)", tc.json, credits, err)
		}
	}
}

func TestPanelOrganizationPoolWithoutTotal(t *testing.T) {
	var doc panelQuotaDocument
	if err := json.Unmarshal([]byte(`{"orgResourcePackage":{"remaining":7.125,"used":2.875}}`), &doc); err != nil {
		t.Fatal(err)
	}
	credits, err := doc.credits()
	if err != nil || credits == nil || credits.TotalRemain != 7.125 || len(credits.Packages) != 1 {
		t.Fatalf("organization balance = %+v, err = %v", credits, err)
	}
	pool := credits.Packages[0]
	if pool.Name != "组织共享池" || pool.Size != nil || pool.Used == nil || *pool.Used != 2.875 {
		t.Fatalf("organization pool: %+v", pool)
	}
}

func TestPanelCheckinOnlyCurrentDailyOffers(t *testing.T) {
	now := time.Unix(1800000000, 0)
	check := func(want string, items ...campaign) {
		t.Helper()
		if got := panelCheckinState(campaignStatusResponse{Campaigns: items}, now); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check("unknown")
	check("unavailable", []campaign{}...)
	check("unknown", campaign{CampaignKey: "other_reward", ClaimStatus: "CLAIMED"})
	check("unknown", campaign{CampaignKey: "cn_daily_check_in", ClaimStatus: "CLAIMED", EndAt: now.Unix() - 1})
	check("claimed", campaign{CampaignKey: "cn_daily_check_in", ClaimStatus: "CLAIMED", StartAt: now.UnixMilli() - 1})
	check("unknown", campaign{CampaignKey: "cn_daily_check_in", ClaimStatus: "CLAIMED"}, campaign{CampaignKey: "daily_check_in", ClaimStatus: "CLAIMABLE"})
}

func TestPanelRegistrationSplitProvider(t *testing.T) {
	prev := providerName
	providerName = "qoder-intl"
	t.Cleanup(func() { providerName = prev })
	reg := managementRegistration()
	if len(reg.Resources) != 1 || reg.Resources[0].Path != "/panel" {
		t.Fatal(reg.Resources)
	}
	found := 0
	for _, r := range reg.Routes {
		if r.Method == "GET" && (r.Path == "/qoder-intl/accounts" || r.Path == "/qoder-intl/account") {
			found++
		}
	}
	if found != 2 || panelOwnsFile("qoder-cn-x.json", "", "") || !panelOwnsFile("qoder-intl.json", "", "") || panelOwnsFile("qoder-intl.json", "other", "") {
		t.Fatal("split provider ownership or registration mismatch")
	}
}

func TestPanelActivityFailurePreservesBalance(t *testing.T) {
	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.URL.Path == "/api/v2/quota/usage" {
			_, _ = w.Write([]byte(`{"orgResourcePackage":{"remaining":0,"used":5.2}}`))
			return
		}
		http.Error(w, "sensitive provider diagnostic", http.StatusForbidden)
	}))
	t.Cleanup(upstream.Close)
	prev := billingBaseOverride
	billingBaseOverride = func(string) string { return upstream.URL }
	t.Cleanup(func() { billingBaseOverride = prev })
	d := observePanelAccount(&storedAuth{Auth: storedTokens{Region: regionCN, AccessToken: "fixture"}})
	if reads.Load() != 2 || d.Credits == nil || d.Credits.TotalRemain != 0 || d.Checkin != "unknown" ||
		len(d.Errors) != 1 || !strings.Contains(d.Errors[0], "403") || strings.Contains(d.Errors[0], "sensitive") {
		t.Fatalf("partial detail = %+v", d)
	}
}
