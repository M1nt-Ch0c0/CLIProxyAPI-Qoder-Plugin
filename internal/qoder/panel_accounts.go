// The CPAMP menu exposes a static public document. Account reads are served
// only through the authenticated management namespace.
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
	Credits    *panelCredits `json:"credits,omitempty"`
	Checkin    string        `json:"checkin"`
	ObservedAt string        `json:"observed_at"`
	Errors     []string      `json:"errors,omitempty"`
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
		status := http.StatusBadGateway
		switch err {
		case errPanelInvalid:
			status = http.StatusUnprocessableEntity
		case errPanelNotFound:
			status = http.StatusNotFound
		}
		return status, map[string]string{"error": err.Error()}
	}
	if disabled {
		return http.StatusOK, panelDetail{Region: authRegion(sa), Checkin: "unknown", Errors: []string{"此账号已停用。"}, ObservedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	return http.StatusOK, observePanelAccount(sa)
}

// panelReadJSON makes one authenticated read. Never return upstream bodies or
// credential material to the browser.
func panelReadJSON(ctx context.Context, sa *storedAuth, path string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, billingBaseFor(sa)+path, nil)
	if err != nil {
		return errors.New("请求无效")
	}
	req.Header.Set("Authorization", "Bearer "+sa.Auth.AccessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := hostHTTPDo(req)
	if err != nil {
		return errors.New("上游暂时无法连接")
	}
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
		detail.Credits, quotaErr = readPanelCredits(ctx, sa)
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
	detail.ObservedAt = time.Now().UTC().Format(time.RFC3339)
	return detail
}

func readPanelCredits(ctx context.Context, sa *storedAuth) (*panelCredits, error) {
	var usage panelQuotaDocument
	if err := panelReadJSON(ctx, sa, "/api/v2/quota/usage", &usage); err != nil {
		return nil, err
	}
	return usage.credits()
}

type panelPool struct {
	Name      string   `json:"name"`
	Remaining *float64 `json:"remaining"`
	Used      *float64 `json:"used"`
	Total     *float64 `json:"total"`
}

type panelQuotaDocument struct {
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
	if doc.Base != nil {
		if err := add(*doc.Base, "套餐额度"); err != nil {
			return nil, err
		}
	}
	if doc.Addon != nil {
		if err := add(*doc.Addon, "附加额度"); err != nil {
			return nil, err
		}
	}
	for i, pool := range doc.Dedicated {
		if err := add(pool, fmt.Sprintf("专用资源包 %d", i+1)); err != nil {
			return nil, err
		}
	}
	if doc.Shared != nil {
		if err := add(*doc.Shared, "组织共享池"); err != nil {
			return nil, err
		}
	}
	if len(out.Packages) == 0 {
		return nil, errors.New("上游未返回额度明细")
	}
	return out, nil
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
		// An unrelated offer alongside the daily one can also be CLAIMED.
		// Opaque activity keys do not identify a daily check-in.
		key := strings.ReplaceAll(strings.ToLower(offer.CampaignKey), "-", "_")
		if !slices.Contains([]string{"daily_check_in", "cn_daily_check_in", "intl_daily_check_in", "daily_checkin", "cn_daily_checkin", "intl_daily_checkin"}, key) {
			continue
		}
		nowAt := now.UnixMilli()
		if (offer.StartAt > 0 && nowAt < panelEpochMillis(offer.StartAt)) || (offer.EndAt > 0 && nowAt >= panelEpochMillis(offer.EndAt)) {
			continue
		}
		var current string
		switch strings.ToUpper(offer.ClaimStatus) {
		case "CLAIMED", "ALREADY_CLAIMED":
			current = "claimed"
		case "CLAIMABLE":
			current = "claimable"
		case "DISABLED", "UNAVAILABLE", "INELIGIBLE":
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
