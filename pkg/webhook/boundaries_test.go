package webhook_test

import (
	"encoding/json"
	"strings"
	"testing"

	api "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
)

func TestAdmissionConfigurationBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name      string
		maximum   string
		mode      api.OnExceed
		patterns  []string
		requested *int64
		allow     bool
		patch     bool
		message   string
	}{
		{name: "zero max deny positive", maximum: "0s", mode: api.OnExceedDeny, requested: int64ptr(60), message: "exceeds max 0s"},
		{name: "zero max deny unspecified", maximum: "0s", mode: api.OnExceedDeny, message: "requested unspecified"},
		{name: "zero max mutate positive", maximum: "0s", requested: int64ptr(60), allow: true, patch: true},
		{name: "zero max mutate unspecified", maximum: "0s", allow: true, patch: true},
		{name: "zero max mutate zero", maximum: "0s", requested: int64ptr(0), allow: true, patch: true},
		{name: "zero max mutate negative", maximum: "0s", requested: int64ptr(-1), allow: true, patch: true},
		{name: "fractional maximum", maximum: "1.5h", message: "invalid maxExpiration"},
		{name: "signed maximum", maximum: "-1h", message: "invalid maxExpiration"},
		{name: "overflow maximum", maximum: "9223372036854775807s1s", message: "invalid maxExpiration"},
		{name: "numeric maximum", maximum: "3600", message: "invalid maxExpiration"},
		{name: "match before invalid glob", maximum: "invalid", patterns: []string{"default", "["}, allow: true},
		{name: "invalid glob before match", maximum: "1h", patterns: []string{"[", "default"}, message: "invalid exemptNamespaces"},
		{name: "trimmed match", maximum: "invalid", patterns: []string{"", "  ", " default "}, allow: true},
		{name: "blank patterns enforce", maximum: "invalid", patterns: []string{"", "  "}, message: "invalid maxExpiration"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := configuredHandler(api.TokenLifetimePolicySpec{MaxExpiration: tt.maximum, OnExceed: tt.mode, ExemptNamespaces: tt.patterns})
			response := post(t, h, reviewFor("default", "builder", tt.requested)).Response
			if response.Allowed != tt.allow {
				t.Fatalf("allowed %v, want %v: %+v", response.Allowed, tt.allow, response)
			}
			if tt.message != "" && (response.Result == nil || !strings.Contains(response.Result.Message, tt.message)) {
				t.Fatalf("missing reason %q: %+v", tt.message, response.Result)
			}
			if (len(response.Patch) != 0) != tt.patch {
				t.Fatalf("unexpected patch %s", response.Patch)
			}
			if tt.patch {
				var ops []struct {
					Op, Path string
					Value    int64
				}
				if err := json.Unmarshal(response.Patch, &ops); err != nil || len(ops) != 1 || ops[0].Op != "add" || ops[0].Path != "/spec/expirationSeconds" || ops[0].Value != 0 {
					t.Fatalf("expected zero-lifetime patch, got %s: %v", response.Patch, err)
				}
			}
		})
	}
}
