// panel_accounts.go serves redacted Qoder account observations for both the
// authenticated management routes (/v0/management/<provider>/accounts, /account)
// and the sandboxed CPAMP v2 plugin workspace (/v0/resource/plugins/<provider>/
// panel-accounts, /panel-account) when panel_public_read is enabled.
package qoder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

type panelAccount struct {
	Index    string `json:"auth_index"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

type panelDetail struct {
	Region     string        `json:"region"`
	Plan       string        `json:"plan,omitempty"`
	Credits    *panelCredits `json:"credits,omitempty"`
	Checkin    string        `json:"checkin"`
	ObservedAt string        `json:"observed_at"`
	Errors     []string      `json:"errors,omitempty"`
}

const (
	panelPublicCacheTTL        = 15 * time.Second
	panelPublicRefreshCooldown = 5 * time.Second
	panelPublicCacheMaxEntries = 256
)

type panelPublicCacheEntry struct {
	detail  panelDetail
	fetched time.Time
}

type panelPublicCall struct {
	done   chan struct{}
	detail panelDetail
}

var (
	panelPublicCacheMu  sync.Mutex
	panelPublicCache    = map[string]panelPublicCacheEntry{}
	panelPublicInflight = map[string]*panelPublicCall{}
	panelPublicNow      = time.Now
)

func resetPanelPublicCache() {
	panelPublicCacheMu.Lock()
	panelPublicCache = map[string]panelPublicCacheEntry{}
	panelPublicInflight = map[string]*panelPublicCall{}
	panelPublicCacheMu.Unlock()
}

func panelOwnsFile(name, declared, provider string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	declared = strings.ToLower(strings.TrimSpace(declared))
	provider = strings.ToLower(strings.TrimSpace(provider))
	if declared == "" {
		declared = provider
	}
	if declared != "" {
		if providerName == "qoder" {
			return isOurDeclaredType(declared) && (provider == "" || isOurDeclaredType(provider))
		}
		return declared == providerName && (provider == "" || provider == providerName)
	}
	if providerName == "qoder" {
		return isOurFamilyFileName(name)
	}
	return name == providerName+".json" || strings.HasPrefix(name, providerName+"-")
}

var (
	errPanelNotFound = errors.New("此账号已移除或不属于当前插件。")
	errPanelInvalid  = errors.New("此凭证需要重新授权。")
)

func panelInventory() ([]pluginapi.HostAuthFileEntry, error) {
	files, err := hostAuthInventory()
	if err != nil {
		return nil, errors.New("暂时无法读取账号列表。")
	}
	return slices.DeleteFunc(files, func(file pluginapi.HostAuthFileEntry) bool {
		return file.AuthIndex == "" || !panelOwnsFile(file.Name, file.Type, file.Provider)
	}), nil
}

func panelCredential(index string) (*storedAuth, bool, error) {
	files, err := panelInventory()
	if err != nil {
		return nil, false, err
	}
	for _, file := range files {
		if file.AuthIndex != index {
			continue
		}
		physical, err := hostAuthGetPhysical(index)
		if err != nil {
			return nil, false, errors.New("暂时无法读取账号凭证。")
		}
		// A file may have been replaced between the two host callbacks.
		var meta struct {
			Type     string `json:"type"`
			Provider string `json:"provider"`
			Region   string `json:"region"` // older flat credentials
		}
		if physical.AuthIndex != index || physical.Name != file.Name || json.Unmarshal(physical.JSON, &meta) != nil ||
			!panelOwnsFile(physical.Name, meta.Type, meta.Provider) {
			return nil, false, errPanelNotFound
		}
		sa, err := parseStored(physical.JSON)
		if err != nil {
			return nil, false, errPanelInvalid
		}
		if sa.Auth.Region == "" {
			sa.Auth.Region = meta.Region
		}
		return sa, file.Disabled || physical.Disabled, nil
	}
	return nil, false, errPanelNotFound
}

func readPanelAccount(req pluginapi.ManagementRequest, list bool) (int, any) {
	if list {
		files, err := panelInventory()
		if err != nil {
			return http.StatusBadGateway, map[string]string{"error": err.Error()}
		}
		rows := make([]panelAccount, 0, len(files))
		for _, file := range files {
			label := strings.TrimSpace(file.Label)
			if label == "" {
				label = file.Name
			}
			rows = append(rows, panelAccount{Index: file.AuthIndex, Name: label, Disabled: file.Disabled})
		}
		return http.StatusOK, map[string]any{"accounts": rows}
	}
	values := req.Query["auth_index"]
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return http.StatusBadRequest, map[string]string{"error": "请选择一个账号。"}
	}
	sa, disabled, err := panelCredential(values[0])
	if err != nil {
		return panelCredentialErrorStatus(err), map[string]string{"error": err.Error()}
	}
	if disabled {
		return http.StatusOK, panelDetail{Region: authRegion(sa), Checkin: "unknown", Errors: []string{"此账号已停用。"}, ObservedAt: panelPublicNow().UTC().Format(time.RFC3339)}
	}
	return http.StatusOK, observePanelAccount(sa)
}

func panelCredentialErrorStatus(err error) int {
	switch err {
	case errPanelInvalid:
		return http.StatusUnprocessableEntity
	case errPanelNotFound:
		return http.StatusNotFound
	default:
		return http.StatusBadGateway
	}
}

// readPanelResourceAccount serves the sandboxed CPAMP v2 workspace under
// /v0/resource/plugins/<provider>/panel-accounts and /panel-account.
// Responses are strictly redacted (never credentials, tokens, or upstream
// bodies), gated by panel_public_read, and protected by a per-account TTL
// cache + refresh cooldown + singleflight deduplication.
func readPanelResourceAccount(req pluginapi.ManagementRequest, list bool) (int, any) {
	if !panelPublicReadEnabled() {
		return http.StatusForbidden, map[string]string{"error": "已在插件配置中关闭内置工作台的公开只读接口（panel_public_read: false）。"}
	}
	if list {
		return readPanelAccount(req, true)
	}
	values := req.Query["auth_index"]
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return http.StatusBadRequest, map[string]string{"error": "请选择一个账号。"}
	}
	index := strings.TrimSpace(values[0])
	sa, disabled, err := panelCredential(index)
	if err != nil {
		return panelCredentialErrorStatus(err), map[string]string{"error": err.Error()}
	}
	if disabled {
		return http.StatusOK, panelDetail{Region: authRegion(sa), Checkin: "unknown", Errors: []string{"此账号已停用。"}, ObservedAt: panelPublicNow().UTC().Format(time.RFC3339)}
	}
	refreshVal := strings.TrimSpace(req.Query.Get("refresh"))
	forceRefresh := refreshVal == "1" || strings.EqualFold(refreshVal, "true")
	return http.StatusOK, observePanelAccountPublic(index, sa, forceRefresh)
}

func observePanelAccountPublic(index string, sa *storedAuth, forceRefresh bool) panelDetail {
	cacheKey := index + "|" + billingAccountKey(sa)
	now := panelPublicNow()

	panelPublicCacheMu.Lock()
	if entry, ok := panelPublicCache[cacheKey]; ok {
		age := now.Sub(entry.fetched)
		if (!forceRefresh && age < panelPublicCacheTTL) || (forceRefresh && age < panelPublicRefreshCooldown) {
			panelPublicCacheMu.Unlock()
			return entry.detail
		}
	}
	if inflight, ok := panelPublicInflight[cacheKey]; ok {
		panelPublicCacheMu.Unlock()
		<-inflight.done
		return inflight.detail
	}
	call := &panelPublicCall{done: make(chan struct{})}
	panelPublicInflight[cacheKey] = call
	panelPublicCacheMu.Unlock()

	var detail panelDetail
	completed := false
	defer func() {
		panelPublicCacheMu.Lock()
		if completed {
			fetchedAt := panelPublicNow()
			panelPublicCache[cacheKey] = panelPublicCacheEntry{detail: detail, fetched: fetchedAt}
			if len(panelPublicCache) > panelPublicCacheMaxEntries {
				for k, v := range panelPublicCache {
					if fetchedAt.Sub(v.fetched) >= panelPublicCacheTTL {
						delete(panelPublicCache, k)
					}
				}
			}
		}
		call.detail = detail
		delete(panelPublicInflight, cacheKey)
		close(call.done)
		panelPublicCacheMu.Unlock()
	}()

	detail = observePanelAccount(sa)
	completed = true
	return detail
}

// panelReadJSON makes one authenticated read. Never return upstream bodies or
// credential material to the browser.
func panelReadJSON(ctx context.Context, sa *storedAuth, path string, dest any) error {
	base := billingBaseFor(sa)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return errors.New("请求无效")
	}
	// Present desktop billing headers + per-account session cookies (acw_tc /
	// qoder_csrf_token / X-CSRF-Token) without Cosy-Machine* headers so live
	// accounts neither 401 with "missing cookie header" nor receive filtered
	// showCampaign:false responses.
	billingHeaders(req, sa)
	resp, err := hostHTTPDo(req)
	if err != nil {
		return errors.New("上游暂时无法连接")
	}
	absorbBillingResponse(sa, base, resp)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("上游返回 HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(resp.Body, dest); err != nil {
		return errors.New("上游数据格式异常")
	}
	return nil
}

func observePanelAccount(sa *storedAuth) panelDetail {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	detail := panelDetail{Region: authRegion(sa), Checkin: "unknown"}
	// Quota and activity are independent. A stalled quota read must not
	// consume the activity request's deadline (or vice versa).
	var quotaErr, activityErr error
	var offers campaignStatusResponse
	var reads sync.WaitGroup
	reads.Go(func() {
		detail.Credits, detail.Plan, quotaErr = readPanelCreditsWithPlan(ctx, sa)
	})
	reads.Go(func() {
		activityErr = panelReadJSON(ctx, sa, "/sash/api/v1/me/campaigns", &offers)
	})
	reads.Wait()
	if quotaErr != nil {
		detail.Errors = append(detail.Errors, "额度："+quotaErr.Error())
	}
	if activityErr != nil {
		detail.Errors = append(detail.Errors, "签到："+activityErr.Error())
	} else {
		detail.Checkin = panelCheckinState(offers, time.Now())
	}
	detail.ObservedAt = panelPublicNow().UTC().Format(time.RFC3339)
	return detail
}

func readPanelCredits(ctx context.Context, sa *storedAuth) (*panelCredits, error) {
	credits, _, err := readPanelCreditsWithPlan(ctx, sa)
	return credits, err
}

func readPanelCreditsWithPlan(ctx context.Context, sa *storedAuth) (*panelCredits, string, error) {
	var usage panelQuotaDocument
	if err := panelReadJSON(ctx, sa, "/api/v2/quota/usage", &usage); err != nil {
		return nil, "", err
	}
	credits, err := usage.credits()
	if err != nil {
		return nil, "", err
	}
	return credits, strings.TrimSpace(usage.UserType), nil
}

type panelPool struct {
	Name      string   `json:"name"`
	Remaining *float64 `json:"remaining"`
	Used      *float64 `json:"used"`
	Total     *float64 `json:"total"`
}

func (p panelPool) isEmpty() bool {
	return strings.TrimSpace(p.Name) == "" && p.Remaining == nil && p.Used == nil && p.Total == nil
}

type panelQuotaDocument struct {
	UserType  string      `json:"userType"`
	Base      *panelPool  `json:"userQuota"`
	Addon     *panelPool  `json:"addOnQuota"`
	Dedicated []panelPool `json:"dedicatedResourcePackages"`
	Shared    *panelPool  `json:"orgResourcePackage"`
}

type panelPackage struct {
	Name   string   `json:"name"`
	Remain float64  `json:"remain"`
	Used   *float64 `json:"used,omitempty"`
	Size   *float64 `json:"size,omitempty"`
}

type panelCredits struct {
	TotalRemain float64        `json:"total_remain"`
	Packages    []panelPackage `json:"packages"`
}

func (doc panelQuotaDocument) credits() (*panelCredits, error) {
	out := &panelCredits{}
	add := func(p panelPool, fallback string) error {
		if p.Remaining == nil || *p.Remaining < 0 || (p.Used != nil && *p.Used < 0) || (p.Total != nil && *p.Total < 0) {
			return errors.New("上游未返回有效额度")
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = fallback
		}
		out.Packages = append(out.Packages, panelPackage{Name: name, Remain: *p.Remaining, Used: p.Used, Size: p.Total})
		out.TotalRemain += *p.Remaining
		return nil
	}
	if doc.Base != nil && !doc.Base.isEmpty() {
		if err := add(*doc.Base, "套餐额度"); err != nil {
			return nil, err
		}
	}
	if doc.Addon != nil && !doc.Addon.isEmpty() {
		if err := add(*doc.Addon, "附加额度"); err != nil {
			return nil, err
		}
	}
	for i, pool := range doc.Dedicated {
		if err := add(pool, fmt.Sprintf("专用资源包 %d", i+1)); err != nil {
			return nil, err
		}
	}
	if doc.Shared != nil && !doc.Shared.isEmpty() {
		if err := add(*doc.Shared, "组织共享池"); err != nil {
			return nil, err
		}
	}
	if len(out.Packages) == 0 {
		return nil, errors.New("上游未返回额度明细")
	}
	return out, nil
}

func isPanelDailyOffer(offer campaign) bool {
	key := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(offer.CampaignKey)), "-", "_")
	if slices.Contains([]string{"daily_check_in", "cn_daily_check_in", "intl_daily_check_in", "daily_checkin", "cn_daily_checkin", "intl_daily_checkin"}, key) {
		return true
	}
	// Live Qoder daily 100-Credits rounds use rotating act-YYYYMMDD-NNN keys
	// with actionType="CLAIM_BENEFIT" and benefit.kind="CREDITS". Exclude
	// achievement-gated task campaigns and non-Credits rewards (coupons, Pro).
	if strings.EqualFold(strings.TrimSpace(offer.ActionType), "CLAIM_BENEFIT") &&
		offer.Benefit != nil &&
		strings.EqualFold(strings.TrimSpace(offer.Benefit.Kind), "CREDITS") &&
		strings.TrimSpace(offer.RequiredAchievementKey) == "" {
		return true
	}
	return false
}

func panelCheckinState(offers campaignStatusResponse, now time.Time) string {
	if offers.Campaigns == nil {
		return "unknown"
	}
	if len(offers.Campaigns) == 0 {
		return "unavailable"
	}
	state := ""
	for _, offer := range offers.Campaigns {
		if !isPanelDailyOffer(offer) {
			continue
		}
		nowAt := now.UnixMilli()
		if (offer.StartAt > 0 && nowAt < panelEpochMillis(offer.StartAt)) || (offer.EndAt > 0 && nowAt >= panelEpochMillis(offer.EndAt)) {
			continue
		}
		var current string
		switch strings.ToUpper(strings.TrimSpace(offer.ClaimStatus)) {
		case "CLAIMED", "ALREADY_CLAIMED":
			current = "claimed"
		case "CLAIMABLE":
			current = "claimable"
		case "DISABLED", "UNAVAILABLE", "INELIGIBLE", "NOT_CLAIMABLE", "NOT_ELIGIBLE", "EXPIRED", "OUT_OF_STOCK":
			current = "unavailable"
		default:
			return "unknown"
		}
		if state != "" && state != current {
			return "unknown"
		}
		state = current
	}
	if state == "" {
		return "unknown"
	}
	return state
}

func panelEpochMillis(timestamp int64) int64 {
	if timestamp < 1_000_000_000_000 {
		return timestamp * 1000
	}
	return timestamp
}
