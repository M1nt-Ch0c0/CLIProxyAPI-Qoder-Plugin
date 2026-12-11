package qoder

import (
	"encoding/json"
	"testing"
)

func TestQuotaContract(t *testing.T) {
	if !wbRegistration().Capabilities.QuotaProvider {
		t.Fatal("quota provider missing from registration")
	}
	for method, field := range map[string]string{"quota.identifier": "identifier", "quota.describe": "supported_providers"} {
		raw, err := handleMethod(method, nil)
		var reply struct {
			OK     bool           `json:"ok"`
			Result map[string]any `json:"result"`
		}
		if err != nil || json.Unmarshal(raw, &reply) != nil || !reply.OK || reply.Result[field] == nil {
			t.Fatalf("%s returned an invalid envelope: %s", method, raw)
		}
	}
	for _, request := range []string{`{}`, `{"provider":"other","auth_index":"123"}`} {
		raw, err := handleMethod("quota.fetch", []byte(request))
		var reply envelope
		if err != nil || json.Unmarshal(raw, &reply) != nil || reply.OK || reply.Error == nil || reply.Error.Code != "invalid_request" {
			t.Fatalf("unscoped fetch accepted: %s", raw)
		}
	}
	metrics := quotaMetrics(&panelCredits{TotalRemain: 2.5, Packages: []panelPackage{{Name: "套餐", Remain: 0}, {Name: "专用", Remain: 2.5}}})
	if len(metrics) != 3 || metrics[0].Value != 2.5 || metrics[1].Value != 0 || metrics[2].Unit != "Credits" {
		t.Fatalf("quota metrics: %#v", metrics)
	}
}
