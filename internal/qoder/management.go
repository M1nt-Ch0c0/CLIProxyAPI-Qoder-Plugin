// management.go implements the QoderWork management API and web panel:
// account dashboard (nickname, credits, plan, check-in streak), manual/auto
// check-in (10:05 Asia/Shanghai, plus local 10:00 / 15:00 / 21:00), and quota refresh.
package qoder

import (
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

// billingBase hosts the Buddy-gas-station check-in and resource-package APIs.
// (Deprecated: superseded by per-account upstreamBaseFor(sa) region routing.)
// It is a var (not const) so tests can override it with an httptest server.
var billingBase = "https://openapi.qoder.com.cn" // unused legacy var, kept for compat

// If the panel later wants to surface "usage export ready", re-add it and wire
// it into buildDashboardEx's response.

// -----------------------------------------------------------------------------
// Account listing via host auth callbacks
// -----------------------------------------------------------------------------

type creditsSummary struct {
	// TotalRemain is currently usable credits across all active packages.
	TotalRemain int64 `json:"total_remain"`
	// TotalUsed is consumed credits in the current cycle (sum of packages).
	TotalUsed int64 `json:"total_used"`
	// TotalSize is the sum of upstream pool totals (user quota, add-on,
	// dedicated packages, org shared pool). A pool can report remaining
	// credits with total 0; TotalSize stays 0 in that case. displayNote
	// prints 池 only when TotalSize > 0. remain+used is a different sum.
	TotalSize int64 `json:"total_size"`
	// PackCount is number of resource packages included in the aggregate.
	PackCount int `json:"pack_count"`
	// FetchedAt is when this snapshot was taken (RFC3339). Upstream billing lag
	// can make remain/used look "stuck" for minutes after chat; compare this
	// timestamp — not only the numbers — when diagnosing frozen credits.
	FetchedAt string           `json:"fetched_at,omitempty"`
	Packages  []packageSummary `json:"packages"`
}

type packageSummary struct {
	Name       string `json:"name"`
	Remain     int64  `json:"remain"`
	Used       int64  `json:"used"`
	Size       int64  `json:"size"`
	CycleStart string `json:"cycle_start"`
	CycleEnd   string `json:"cycle_end"`
}

type checkinSummary struct {
	Active          bool     `json:"active"`
	TodayCheckedIn  bool     `json:"today_checked_in"`
	StreakDays      int64    `json:"streak_days"`
	DailyCredit     int64    `json:"daily_credit"`
	TodayCredit     int64    `json:"today_credit"`
	TotalCredits    int64    `json:"total_credits"`
	WeekCheckinDays int64    `json:"week_checkin_days"`
	ActivityName    string   `json:"activity_name"`
	Season          int64    `json:"season"`
	CheckinDates    []string `json:"checkin_dates,omitempty"`
}

// -----------------------------------------------------------------------------
// Auto check-in scheduler (09:00 / 21:00 local)
// -----------------------------------------------------------------------------

// Management API routes + handler
// -----------------------------------------------------------------------------

type managementRoute struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

type resourceRoute struct {
	Path        string `json:"path"`
	Menu        string `json:"menu,omitempty"`
	Description string `json:"description,omitempty"`
}

type managementRegistrationResponse struct {
	Routes    []managementRoute `json:"routes,omitempty"`
	Resources []resourceRoute   `json:"resources,omitempty"`
}

// managementBasePathCache and resourceBasePathCache hold host-injected paths
// so handleManagement doesn't hardcode /v0/management or /v0/resource/plugins.
var (
	managementBasePathCache   = "/v0/management"
	managementBasePathCacheMu sync.RWMutex

	resourceBasePathCache   = ""
	resourceBasePathCacheMu sync.RWMutex
)

func loadedManagementBasePath() string {
	managementBasePathCacheMu.RLock()
	defer managementBasePathCacheMu.RUnlock()
	return managementBasePathCache
}

func setManagementBasePath(p string) {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	if p == "" {
		return
	}
	managementBasePathCacheMu.Lock()
	managementBasePathCache = p
	managementBasePathCacheMu.Unlock()
}

func loadedResourceBasePath() string {
	resourceBasePathCacheMu.RLock()
	p := resourceBasePathCache
	resourceBasePathCacheMu.RUnlock()
	if p != "" {
		return p
	}
	return "/v0/resource/plugins/" + providerName
}

func setResourceBasePath(p string) {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	resourceBasePathCacheMu.Lock()
	resourceBasePathCache = p
	resourceBasePathCacheMu.Unlock()
}

func pluginLogoPath() string {
	return loadedResourceBasePath() + "/logo.png"
}

func matchResourceSubpath(path string) (string, bool) {
	for _, prefix := range []string{loadedResourceBasePath(), "/v0/resource/plugins/" + providerName} {
		if prefix == "" {
			continue
		}
		if path == prefix {
			return "", true
		}
		if strings.HasPrefix(path, prefix+"/") {
			return strings.TrimPrefix(path, prefix), true
		}
	}
	return "", false
}

func managementRegistration() managementRegistrationResponse {
	base := "/plugins/" + providerName
	panelBase := "/" + providerName
	return managementRegistrationResponse{
		Resources: []resourceRoute{
			{Path: "/panel", Menu: "Qoder", Description: "账号、额度与每日签到状态。"},
			{Path: "/logo.png", Description: "Qoder 插件图标。"},
			{Path: "/qbot.svg", Description: "Qoder 账号工作台装饰图标。"},
			{Path: "/panel-accounts", Description: "工作台只读账号列表。"},
			{Path: "/panel-account", Description: "工作台只读账号详情。"},
		},
		Routes: []managementRoute{
			{Method: http.MethodGet, Path: panelBase + "/accounts", Description: "查看 Qoder 账号列表。"},
			{Method: http.MethodGet, Path: panelBase + "/account", Description: "查看所选账号的额度与签到状态。"},
			{Method: http.MethodPost, Path: base + "/import", Description: "导入 PAT，换成登录凭证。"},
			{Method: http.MethodPost, Path: base + "/select", Description: "选择转发用的账号。"},
			{Method: http.MethodPost, Path: base + "/keepalive", Description: "刷新登录状态。"},
			{Method: http.MethodGet, Path: base + "/keepalive/status", Description: "上次刷新登录的结果。"},
			{Method: http.MethodGet, Path: base + "/cooldowns", Description: "正在冷却的账号和模型。"},
			{Method: http.MethodPost, Path: base + "/cooldowns/clear", Description: "清除冷却。"},
			{Method: http.MethodGet, Path: base + "/models/groups", Description: "按地区看模型列表。"},
		},
	}
}

func handleManagement(raw []byte) ([]byte, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	path := strings.TrimRight(req.Path, "/")

	// Browser UI resource routes (sandboxed iframe + same-origin static assets).
	if req.Method == http.MethodGet {
		if sub, ok := matchResourceSubpath(path); ok {
			return okEnvelope(servePanelResource(req, sub))
		}
	}

	// Plugin-layer auth + rate limit for mutating endpoints.
	// The rate limiter ONLY guards against brute-force on the management key
	// (repeated auth failures from one IP). Authenticated requests must never
	// be throttled — the panel's normal operation (checkin + reload + claim)
	// can easily exceed 5 POSTs in quick succession.
	panelBase := loadedManagementBasePath() + "/" + providerName
	panelRead := req.Method == http.MethodGet && (path == panelBase+"/accounts" || path == panelBase+"/account")
	if panelRead || req.Method == http.MethodPost || mutatingManagementPath(path) {
		ip := managementClientIP(req)
		if status, msg := checkManagementAuth(req); status != 0 {
			// Auth failed — consume a rate-limit token for this IP.
			if !allowManagementRequest(ip) {
				return okEnvelope(mgmtJSONResponse(http.StatusTooManyRequests, map[string]any{
					"error": "rate limit exceeded, try again later",
				}))
			}
			return okEnvelope(mgmtJSONResponse(status, map[string]any{"error": msg}))
		}
	}

	if panelRead {
		status, payload := readPanelAccount(req, path == panelBase+"/accounts")
		resp := mgmtJSONResponse(status, payload)
		resp.Headers.Set("Cache-Control", "no-store")
		return okEnvelope(resp)
	}

	base := loadedManagementBasePath() + "/plugins/" + providerName
	switch {
	case req.Method == http.MethodPost && path == base+"/import":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleImportPAT(req)))
	case req.Method == http.MethodPost && path == base+"/select":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleSelectAuth(req)))
	case req.Method == http.MethodPost && path == base+"/keepalive":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleKeepaliveNow(req)))
	case req.Method == http.MethodGet && path == base+"/keepalive/status":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleKeepaliveStatus()))
	case req.Method == http.MethodGet && path == base+"/cooldowns":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleCooldownList(req)))
	case req.Method == http.MethodPost && path == base+"/cooldowns/clear":
		return okEnvelope(mgmtJSONResponse(http.StatusOK, handleCooldownClear(req)))
	case req.Method == http.MethodGet && path == base+"/models/groups":
		status, payload := handleModelGroupsQuery(req)
		return okEnvelope(mgmtJSONResponse(status, payload))
	}
	return okEnvelope(mgmtJSONResponse(http.StatusNotFound, map[string]any{"error": "not found: " + path}))
}

// -----------------------------------------------------------------------------
// Plugin-layer management auth + rate limit (v0.6.31)
// -----------------------------------------------------------------------------
//
// When management_key is configured (config_yaml or WB_MANAGEMENT_KEY env), all
// mutations and private account observations require a matching Bearer token.
// Public resources contain only the static menu entry.
//
// A per-IP token-bucket rate limiter guards against brute-force when the key
// check fails repeatedly.

const (
	mgmtRateLimitCapacity = 5                // burst
	mgmtRateLimitRefill   = time.Minute / 10 // 1 token per 6s
	mgmtRateLimitTTL      = 10 * time.Minute // idle entry eviction
)

type mgmtRateEntry struct {
	tokens   float64
	lastSeen time.Time
}

var (
	mgmtRateLimit   = map[string]*mgmtRateEntry{}
	mgmtRateLimitMu sync.Mutex
)

func loadedManagementKey() string {
	managementAPIKeyMu.RLock()
	defer managementAPIKeyMu.RUnlock()
	return managementAPIKey
}

// checkManagementAuth returns an HTTP status + error message when the request
// should be rejected. status=0 means allow.
// checkManagementAuth mirrors the community-plugin convention (grok-panel):
// trust the host middleware. The host already authenticated the request with
// the CPA management key before forwarding to the plugin — re-checking here
// would force operators to configure a second key just for the plugin.
//
// If a management_key is explicitly configured (config_yaml management_key: or
// WB_MANAGEMENT_KEY env), we enforce it as defence-in-depth on top of the
// host check. Otherwise (the default) we return 0 and let the request through.
func checkManagementAuth(req pluginapi.ManagementRequest) (int, string) {
	want := loadedManagementKey()
	if want == "" {
		return 0, "" // trust host middleware (community convention)
	}
	got := strings.TrimSpace(req.Headers.Get("Authorization"))
	if !strings.HasPrefix(got, "Bearer ") {
		return http.StatusUnauthorized, "missing Bearer token"
	}
	token := strings.TrimSpace(strings.TrimPrefix(got, "Bearer "))
	if subtle.ConstantTimeCompare([]byte(token), []byte(want)) != 1 {
		return http.StatusForbidden, "invalid management key"
	}
	return 0, ""
}

// allowManagementRequest applies a per-IP token bucket. ip may be empty when the
// host doesn't forward X-Forwarded-For / RemoteAddr — in that case use a single
// global bucket.
func allowManagementRequest(ip string) bool {
	if ip == "" {
		ip = "_global"
	}
	mgmtRateLimitMu.Lock()
	defer mgmtRateLimitMu.Unlock()
	now := time.Now()
	e, ok := mgmtRateLimit[ip]
	if !ok {
		e = &mgmtRateEntry{tokens: mgmtRateLimitCapacity, lastSeen: now}
		mgmtRateLimit[ip] = e
	}
	// Refill.
	elapsed := now.Sub(e.lastSeen)
	e.tokens += float64(elapsed) / float64(mgmtRateLimitRefill)
	if e.tokens > mgmtRateLimitCapacity {
		e.tokens = mgmtRateLimitCapacity
	}
	e.lastSeen = now
	if e.tokens < 1 {
		return false
	}
	e.tokens--
	// Lazy eviction of idle entries (don't grow the map forever).
	if len(mgmtRateLimit) > 1024 {
		for k, v := range mgmtRateLimit {
			if now.Sub(v.lastSeen) > mgmtRateLimitTTL {
				delete(mgmtRateLimit, k)
			}
		}
	}
	return true
}

// managementClientIP extracts a best-effort client identifier for rate limiting.
// CPA host doesn't currently forward RemoteAddr, so fall back to X-Forwarded-For
// / X-Real-IP headers if the deployment adds them via a reverse proxy.
func managementClientIP(req pluginapi.ManagementRequest) string {
	if xff := strings.TrimSpace(req.Headers.Get("X-Forwarded-For")); xff != "" {
		if i := strings.Index(xff, ","); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return xff
	}
	if xr := strings.TrimSpace(req.Headers.Get("X-Real-Ip")); xr != "" {
		return xr
	}
	return ""
}

// mutatingManagementPath reports whether the path performs a write (checkin,
// import, trial claim, select, refresh, config toggle). Read endpoints pass.
func mutatingManagementPath(path string) bool {
	base := loadedManagementBasePath() + "/plugins/" + providerName
	switch path {
	case base + "/refresh",
		base + "/checkin",
		base + "/checkin/config",
		base + "/import",
		base + "/select",
		base + "/keepalive",
		base + "/claim-pro":
		return true
	}
	return false
}

func mgmtJSONResponse(status int, v any) pluginapi.ManagementResponse {
	body, _ := json.Marshal(v)
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=utf-8")
	return pluginapi.ManagementResponse{StatusCode: status, Headers: h, Body: body}
}

func mgmtHTMLResponse(body []byte) pluginapi.ManagementResponse {
	h := http.Header{}
	h.Set("Content-Type", "text/html; charset=utf-8")
	return pluginapi.ManagementResponse{StatusCode: http.StatusOK, Headers: h, Body: body}
}

// checkinLocks serializes per-account manual check-in (B4).
// Entries are pruned during dashboard prune to avoid unbounded growth
// when auth accounts are deleted/rotated.
var (
	checkinLocks sync.Map // auth_index -> *sync.Mutex
)
