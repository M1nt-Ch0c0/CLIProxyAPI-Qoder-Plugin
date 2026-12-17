package qoder

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// The management quota ABI was added after the v7 SDK used by the executor.
// Keep its wire responses additive so older hosts can ignore the capability.
type quotaMetric struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Value  float64 `json:"value"`
	Format string  `json:"format"`
	Unit   string  `json:"unit"`
}

func quotaOwnsProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return false
	}
	if providerName == "qoder" {
		return isOurDeclaredType(p)
	}
	return p == strings.ToLower(providerName)
}

func handleQuotaFetch(raw []byte) ([]byte, error) {
	var req struct {
		AuthIndex string `json:"auth_index"`
		Provider  string `json:"provider"`
	}
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.AuthIndex) == "" || !quotaOwnsProvider(req.Provider) {
		return errorEnvelope("invalid_request", "A Qoder credential index is required"), nil
	}
	account, disabled, err := panelCredential(req.AuthIndex)
	if err != nil || disabled {
		return errorEnvelope("credential_unavailable", "Qoder credential is unavailable"), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	credits, userType, err := readPanelCreditsWithPlan(ctx, account)
	if err != nil {
		return errorEnvelope("quota_unavailable", "Qoder balance is unavailable"), nil
	}
	result := map[string]any{"summary": quotaMetrics(credits)}
	if userType != "" {
		result["subscription"] = map[string]string{"plan": userType}
	}
	return okEnvelope(result)
}

func quotaMetrics(credits *panelCredits) []quotaMetric {
	metrics := []quotaMetric{{Key: "available", Label: "账号可见额度", Value: credits.TotalRemain, Format: "number", Unit: "Credits"}}
	for i, pool := range credits.Packages {
		metrics = append(metrics, quotaMetric{
			Key: "pool_" + strconv.Itoa(i+1), Label: pool.Name,
			Value: pool.Remain, Format: "number", Unit: "Credits",
		})
	}
	return metrics
}
