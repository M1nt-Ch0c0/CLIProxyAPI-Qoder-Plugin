package qoder

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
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
	t.Cleanup(func() {
		hostCall = previousHost
		billingBaseOverride = previousBase
		resetBillingJars()
		resetPanelPublicCache()
	})
	resetBillingJars()
	resetPanelPublicCache()

	var requests atomic.Int32
	var bootstraps atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer test-international" {
			t.Errorf("unexpected management observation: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Cosy-ClientType") != billingClientType || r.Header.Get("Cosy-Version") != billingClientVer || r.Header.Get("User-Agent") != "Qoder" {
			t.Errorf("missing desktop billing headers on %s: ct=%q cv=%q ua=%q",
				r.URL.Path, r.Header.Get("Cosy-ClientType"), r.Header.Get("Cosy-Version"), r.Header.Get("User-Agent"))
		}
		for header := range r.Header {
			if strings.HasPrefix(strings.ToLower(header), "cosy-machine") {
				t.Errorf("unexpected machine identity header %s on %s", header, r.URL.Path)
			}
		}
		switch r.URL.Path {
		case "/api/v1/me":
			bootstraps.Add(1)
			w.Header().Add("Set-Cookie", "acw_tc=acw-panel; Path=/; HttpOnly")
			w.Header().Add("Set-Cookie", csrfCookieName+"=csrf-panel; Path=/")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/v2/quota/usage":
			if !strings.Contains(r.Header.Get("Cookie"), "acw_tc=acw-panel") || r.Header.Get("X-CSRF-Token") != "csrf-panel" {
				t.Errorf("quota request missing bootstrapped session cookies: cookie=%q csrf=%q",
					r.Header.Get("Cookie"), r.Header.Get("X-CSRF-Token"))
			}
			_, _ = w.Write([]byte(`{"userType":"pro","userQuota":{"remaining":0},"addOnQuota":{"remaining":3.5,"total":6}}`))
		case "/sash/api/v1/me/campaigns":
			if !strings.Contains(r.Header.Get("Cookie"), "acw_tc=acw-panel") || r.Header.Get("X-CSRF-Token") != "csrf-panel" {
				t.Errorf("campaigns request missing bootstrapped session cookies: cookie=%q csrf=%q",
					r.Header.Get("Cookie"), r.Header.Get("X-CSRF-Token"))
			}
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
	if res.StatusCode != 200 || detail.Checkin != "claimable" || detail.Region != "intl" || detail.Plan != "pro" || detail.Credits == nil || detail.Credits.TotalRemain != 3.5 || len(detail.Credits.Packages) != 2 || detail.Credits.Packages[0].Used != nil || bootstraps.Load() != 1 || requests.Load() != 3 || len(detail.Errors) > 0 || strings.Contains(string(res.Body), "test-international") {
		t.Fatalf("detail result (bootstraps=%d requests=%d): %s", bootstraps.Load(), requests.Load(), res.Body)
	}
	if _, err := time.Parse(time.RFC3339, detail.ObservedAt); err != nil {
		t.Fatal(err)
	}
	res = panelRequest(t, "GET", "/v0/resource/plugins/"+providerName+"/panel", url.Values{"auth_index": {"i"}})
	if res.StatusCode != 200 || strings.Contains(string(res.Body), "International") || gets != 4 || requests.Load() != 3 {
		t.Fatal("public menu document must not perform inline account reads")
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
		Summary      []quotaMetric     `json:"summary"`
		Subscription map[string]string `json:"subscription"`
	}
	if err := json.Unmarshal(native.Result, &quota); err != nil {
		t.Fatal(err)
	}
	if len(quota.Summary) != 3 || quota.Summary[0].Value != 3.5 || quota.Summary[1].Value != 0 ||
		quota.Summary[2].Value != 3.5 || quota.Summary[2].Label != "附加额度" ||
		quota.Subscription["plan"] != "pro" || bootstraps.Load() != 1 || requests.Load() != 4 {
		t.Fatalf("native quota response (bootstraps=%d requests=%d): %s", bootstraps.Load(), requests.Load(), native.Result)
	}
}

func TestPanelPublicResourceRoutesAndCaching(t *testing.T) {
	previousHost, previousBase, previousNow := hostCall, billingBaseOverride, panelPublicNow
	t.Cleanup(func() {
		hostCall = previousHost
		billingBaseOverride = previousBase
		panelPublicNow = previousNow
		_ = configure(nil)
		resetBillingJars()
		resetPanelPublicCache()
	})
	_ = configure(nil)
	resetBillingJars()
	resetPanelPublicCache()

	clock := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	panelPublicNow = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		clock = clock.Add(d)
		clockMu.Unlock()
	}

	var quotaHits atomic.Int32
	var hostListHits atomic.Int32
	gate := make(chan struct{})
	var gateActive atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			w.Header().Add("Set-Cookie", "acw_tc=acw-pub; Path=/; HttpOnly")
			w.Header().Add("Set-Cookie", csrfCookieName+"=csrf-pub; Path=/")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/v2/quota/usage":
			if gateActive.Load() {
				<-gate
			}
			quotaHits.Add(1)
			_, _ = w.Write([]byte(`{"userType":"free","userQuota":{"remaining":12.5},"addOnQuota":{}}`))
		case "/sash/api/v1/me/campaigns":
			_, _ = w.Write([]byte(`{"showCampaign":true,"campaigns":[{"campaignKey":"act-20261217-101","actionType":"CLAIM_BENEFIT","claimStatus":"CLAIMED","benefit":{"kind":"CREDITS","amount":100}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	billingBaseOverride = func(string) string { return upstream.URL }

	files := []pluginapi.HostAuthFileEntry{
		{AuthIndex: "a1", Label: "Alice", Name: "qoder-cn-a1.json", Provider: "qoder"},
		{AuthIndex: "a2", Label: "Paused", Name: "qoder-cn-a2.json", Provider: "qoder", Disabled: true},
	}
	hostCall = func(method string, data []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostAuthList:
			hostListHits.Add(1)
			return okEnvelope(rpcHostAuthListResponse{Files: files})
		case pluginabi.MethodHostAuthGet:
			var req struct {
				Index string `json:"auth_index"`
			}
			_ = json.Unmarshal(data, &req)
			for _, f := range files {
				if f.AuthIndex == req.Index {
					rawJSON := `{"type":"qoder","region":"cn","accessToken":"secret-public-token"}`
					if f.Disabled {
						rawJSON = `{"type":"qoder","region":"cn","disabled":true,"accessToken":"secret-public-token"}`
					}
					return okEnvelope(rpcHostAuthGetResponse{
						AuthIndex: f.AuthIndex,
						Name:      f.Name,
						JSON:      []byte(rawJSON),
					})
				}
			}
		}
		t.Fatalf("unexpected host callback: %s", method)
		return nil, nil
	}

	resBase := "/v0/resource/plugins/" + providerName

	// Static embedded assets + workspace HTML + 404.
	logoResp := panelRequest(t, "GET", resBase+"/logo.png", nil)
	if logoResp.StatusCode != 200 || logoResp.Headers.Get("Content-Type") != "image/png" || !bytes.HasPrefix(logoResp.Body, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("logo.png response invalid: status=%d ct=%q len=%d", logoResp.StatusCode, logoResp.Headers.Get("Content-Type"), len(logoResp.Body))
	}
	svgResp := panelRequest(t, "GET", resBase+"/qbot.svg", nil)
	if svgResp.StatusCode != 200 || !strings.Contains(svgResp.Headers.Get("Content-Type"), "image/svg+xml") || !strings.Contains(string(svgResp.Body), "<svg") {
		t.Fatalf("qbot.svg response invalid: status=%d ct=%q", svgResp.StatusCode, svgResp.Headers.Get("Content-Type"))
	}
	panelResp := panelRequest(t, "GET", resBase+"/panel", nil)
	if panelResp.StatusCode != 200 || panelResp.Headers.Get("Cache-Control") != "no-store" ||
		!strings.Contains(string(panelResp.Body), "cpamp:plugin-theme") ||
		!strings.Contains(string(panelResp.Body), "panel-accounts") {
		t.Fatalf("workspace HTML response unexpected: status=%d", panelResp.StatusCode)
	}
	if nf := panelRequest(t, "GET", resBase+"/does-not-exist", nil); nf.StatusCode != 404 {
		t.Fatalf("unknown resource status = %d, want 404", nf.StatusCode)
	}

	// Redacted public account list.
	listResp := panelRequest(t, "GET", resBase+"/panel-accounts", nil)
	if listResp.StatusCode != 200 || listResp.Headers.Get("Cache-Control") != "no-store" ||
		!strings.Contains(string(listResp.Body), `"Alice"`) || strings.Contains(string(listResp.Body), "secret-public-token") {
		t.Fatalf("public accounts response: %d %s", listResp.StatusCode, listResp.Body)
	}

	// Singleflight deduplication on concurrent cold reads.
	gateActive.Store(true)
	var wg sync.WaitGroup
	results := make([]pluginapi.ManagementResponse, 4)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}})
		}(i)
	}
	time.Sleep(40 * time.Millisecond)
	gateActive.Store(false)
	close(gate)
	wg.Wait()
	if quotaHits.Load() != 1 {
		t.Fatalf("singleflight expected 1 upstream quota hit, got %d", quotaHits.Load())
	}
	for i, r := range results {
		var d panelDetail
		if err := json.Unmarshal(r.Body, &d); err != nil {
			t.Fatalf("result %d parse: %v", i, err)
		}
		if r.StatusCode != 200 || d.Credits == nil || d.Credits.TotalRemain != 12.5 || d.Checkin != "claimed" || d.Plan != "free" || strings.Contains(string(r.Body), "secret-public-token") {
			t.Fatalf("result %d unexpected: %s", i, r.Body)
		}
	}

	// Warm cache hit (within 15s) and refresh=1 cooldown (within 5s).
	_ = panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}})
	_ = panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}, "refresh": {"1"}})
	if quotaHits.Load() != 1 {
		t.Fatalf("cache/cooldown bypassed: quotaHits=%d, want 1", quotaHits.Load())
	}

	// After 6s cooldown, refresh=1 fetches fresh upstream state.
	advance(6 * time.Second)
	_ = panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}, "refresh": {"1"}})
	if quotaHits.Load() != 2 {
		t.Fatalf("refresh after cooldown expected quotaHits=2, got %d", quotaHits.Load())
	}

	// After 16s TTL expiry, normal read refreshes automatically.
	advance(16 * time.Second)
	_ = panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}})
	if quotaHits.Load() != 3 {
		t.Fatalf("read after TTL expiry expected quotaHits=3, got %d", quotaHits.Load())
	}

	// Disable via panel_public_read: false -> /panel serves notice, /panel-accounts & /panel-account return 403 with zero host/upstream reads.
	cfgRaw := mustJSON(map[string]any{"config_yaml": []byte("panel_public_read: false\n")})
	if err := configure(cfgRaw); err != nil {
		t.Fatalf("configure panel_public_read=false: %v", err)
	}
	beforeHostHits := hostListHits.Load()
	beforeQuotaHits := quotaHits.Load()

	disabledPanel := panelRequest(t, "GET", resBase+"/panel", nil)
	if disabledPanel.StatusCode != 200 || !strings.Contains(string(disabledPanel.Body), "panel_public_read: false") || strings.Contains(string(disabledPanel.Body), "panel-accounts") {
		t.Fatalf("disabled /panel should serve fallback notice, got: %s", disabledPanel.Body)
	}
	if r := panelRequest(t, "GET", resBase+"/panel-accounts", nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled /panel-accounts status = %d, want 403", r.StatusCode)
	}
	if r := panelRequest(t, "GET", resBase+"/panel-account", url.Values{"auth_index": {"a1"}}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled /panel-account status = %d, want 403", r.StatusCode)
	}
	if hostListHits.Load() != beforeHostHits || quotaHits.Load() != beforeQuotaHits {
		t.Fatalf("panel_public_read=false must not read host or upstream (host %d->%d, quota %d->%d)",
			beforeHostHits, hostListHits.Load(), beforeQuotaHits, quotaHits.Load())
	}
	// Static icon remains available even when public workspace reads are disabled.
	if r := panelRequest(t, "GET", resBase+"/logo.png", nil); r.StatusCode != 200 {
		t.Fatalf("logo.png should stay 200 when panel_public_read=false, got %d", r.StatusCode)
	}
}

func TestPanelLogoPathAndCustomResourceBase(t *testing.T) {
	prevProvider := providerName
	t.Cleanup(func() {
		providerName = prevProvider
		setResourceBasePath("")
	})
	setResourceBasePath("")

	reg := wbRegistration()
	if reg.Metadata.Logo != "/v0/resource/plugins/qoder/logo.png" {
		t.Fatalf("unified logo = %q, want /v0/resource/plugins/qoder/logo.png", reg.Metadata.Logo)
	}
	foundConfig := false
	for _, f := range reg.Metadata.ConfigFields {
		if f.Name == "panel_public_read" && f.Type == pluginapi.ConfigFieldTypeBoolean {
			foundConfig = true
		}
	}
	if !foundConfig {
		t.Fatalf("panel_public_read boolean config field missing from %+v", reg.Metadata.ConfigFields)
	}

	providerName = "qoder-intl"
	if got := pluginLogoPath(); got != "/v0/resource/plugins/qoder-intl/logo.png" {
		t.Fatalf("split logo = %q, want /v0/resource/plugins/qoder-intl/logo.png", got)
	}

	providerName = prevProvider
	raw, err := handleMethod(pluginabi.MethodManagementRegister, mustJSON(pluginapi.ManagementRegistrationRequest{
		BasePath:         "/v0/management",
		ResourceBasePath: "/custom/resource/plugins/qoder",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil || !env.OK {
		t.Fatalf("management register failed: %s", raw)
	}
	if got := pluginLogoPath(); got != "/custom/resource/plugins/qoder/logo.png" {
		t.Fatalf("custom ResourceBasePath logo = %q", got)
	}
	resp := panelRequest(t, "GET", "/custom/resource/plugins/qoder/logo.png", nil)
	if resp.StatusCode != 200 || resp.Headers.Get("Content-Type") != "image/png" {
		t.Fatalf("custom ResourceBasePath logo serve failed: status=%d ct=%q", resp.StatusCode, resp.Headers.Get("Content-Type"))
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
		{`{"userQuota":{"remaining":5},"addOnQuota":{"total":10,"used":2}}`, false, 0},
		{`{"userQuota":{"remaining":0}}`, true, 0}, {`{"userQuota":{"remaining":0.25},"orgResourcePackage":{"remaining":20}}`, true, 20.25},
		{`{"userQuota":{"remaining":100},"addOnQuota":{}}`, true, 100},
		{`{"userQuota":{"remaining":100},"addOnQuota":{"total":null,"used":null,"remaining":null},"orgResourcePackage":{}}`, true, 100},
		{`{"userQuota":{},"orgResourcePackage":{"remaining":25}}`, true, 25},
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
	// Live act-YYYYMMDD-NNN daily 100-Credits rounds and status variants.
	check("claimable", campaign{CampaignKey: "act-20260930-516", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMABLE", Benefit: &campaignBen{Kind: "CREDITS", Amount: 100}})
	check("claimed", campaign{CampaignKey: "act-20260930-516", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMED", Benefit: &campaignBen{Kind: "CREDITS", Amount: 100}})
	check("unavailable", campaign{CampaignKey: "act-20260930-516", ActionType: "CLAIM_BENEFIT", ClaimStatus: "NOT_CLAIMABLE", Benefit: &campaignBen{Kind: "CREDITS", Amount: 100}})
	// Non-Credits / coupon / achievement-gated / banner rows must not spoof check-in status.
	check("unknown", campaign{CampaignKey: "act-20260928-620", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMED", Benefit: &campaignBen{Kind: "COUPON", Amount: 1}})
	check("unknown", campaign{CampaignKey: "act-task-1", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMABLE", Benefit: &campaignBen{Kind: "CREDITS", Amount: 50}, RequiredAchievementKey: "first_chat"})
	check("claimable",
		campaign{CampaignKey: "act-banner", ActionType: "VIEW_DETAILS", ClaimStatus: "CLAIMED"},
		campaign{CampaignKey: "act-20260928-620", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMED", Benefit: &campaignBen{Kind: "COUPON", Amount: 1}},
		campaign{CampaignKey: "act-20260930-516", ActionType: "CLAIM_BENEFIT", ClaimStatus: "CLAIMABLE", Benefit: &campaignBen{Kind: "CREDITS", Amount: 100}},
	)
}

func TestPanelRegistrationSplitProvider(t *testing.T) {
	prev := providerName
	providerName = "qoder-intl"
	t.Cleanup(func() { providerName = prev })
	reg := managementRegistration()
	menuCount := 0
	resourcePaths := map[string]bool{}
	for _, r := range reg.Resources {
		resourcePaths[r.Path] = true
		if strings.TrimSpace(r.Menu) != "" {
			menuCount++
			if r.Path != "/panel" {
				t.Fatalf("unexpected menu route %+v", r)
			}
		}
	}
	if menuCount != 1 {
		t.Fatalf("expected exactly 1 menu route, got %d in %+v", menuCount, reg.Resources)
	}
	for _, required := range []string{"/panel", "/logo.png", "/qbot.svg", "/panel-accounts", "/panel-account"} {
		if !resourcePaths[required] {
			t.Fatalf("missing required resource route %s in %+v", required, reg.Resources)
		}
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
	resetBillingJars()
	t.Cleanup(resetBillingJars)

	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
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
