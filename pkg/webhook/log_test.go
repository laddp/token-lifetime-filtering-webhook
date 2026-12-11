package webhook_test

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/webhook"
	"k8s.io/klog/v2"
)

func TestDecisionLogExpiration(t *testing.T) {
	state := klog.CaptureState()
	t.Cleanup(state.Restore)
	klog.LogToStderr(false)
	var logs bytes.Buffer
	klog.SetOutput(&logs)

	for _, tt := range []struct {
		name      string
		requested *int64
		mode      tokenv1alpha1.OnExceed
		max       string
		bypass    string
		action    string
		lifetime  int64
		raw       string
	}{
		{name: "allow", requested: int64ptr(1800), action: "allow", lifetime: 1800},
		{name: "allow at maximum", requested: int64ptr(3600), action: "allow", lifetime: 3600},
		{name: "mutate", requested: int64ptr(7200), action: "mutate", lifetime: 3600},
		{name: "mutate unspecified", action: "mutate", lifetime: 3600},
		{name: "deny", requested: int64ptr(7200), mode: tokenv1alpha1.OnExceedDeny, action: "deny"},
		{name: "no policy", requested: int64ptr(7200), bypass: "no policy", action: "allow", lifetime: 7200},
		{name: "exempt", requested: int64ptr(7200), bypass: "exempt", action: "allow", lifetime: 7200},
		{name: "no policy unspecified", bypass: "no policy", action: "allow"},
		{name: "exempt unspecified", bypass: "exempt", action: "allow"},
		{name: "no policy zero", requested: int64ptr(0), bypass: "no policy", action: "allow"},
		{name: "exempt negative", requested: int64ptr(-1), bypass: "exempt", action: "allow"},
		{name: "no policy malformed", bypass: "no policy", action: "allow", raw: `{"spec":{"expirationSeconds":"invalid"}}`},
		{name: "exempt malformed", bypass: "exempt", action: "allow", raw: `{"spec":{"expirationSeconds":"invalid"}}`},
		{name: "no policy partial decode", bypass: "no policy", action: "allow", raw: `{"spec":{"expirationSeconds":7200,"audiences":42}}`},
		{name: "exempt partial decode", bypass: "exempt", action: "allow", raw: `{"spec":{"expirationSeconds":7200,"audiences":42}}`},
		{name: "long lifetime", requested: int64ptr(31536000000), max: "31536000000s", action: "allow", lifetime: 31536000000},
		{name: "unrepresentable allow", requested: int64ptr(math.MaxInt64), max: "9223372036854775807s", action: "allow"},
		{name: "unrepresentable mutation", max: "9223372036854775807s", action: "mutate"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			if tt.max == "" {
				tt.max = "1h"
			}
			h := configuredHandler(tokenv1alpha1.TokenLifetimePolicySpec{
				MaxExpiration: tt.max, OnExceed: tt.mode,
				ExemptNamespaces: []string{"exempt"},
			})
			ns := "default"
			if tt.bypass == "no policy" {
				h = &webhook.Handler{Store: policy.NewStore()}
			} else if tt.bypass == "exempt" {
				ns = "exempt"
			}
			before := time.Now().Unix()
			review := reviewFor(ns, "builder", tt.requested)
			if tt.raw != "" {
				review.Request.Object.Raw = []byte(tt.raw)
			}
			out := post(t, h, review)
			after := time.Now().Unix()
			if tt.bypass != "" && (!out.Response.Allowed || len(out.Response.Patch) != 0) {
				t.Fatalf("bypassed request should allow unchanged: %+v", out.Response)
			}
			klog.Flush()
			message := logs.String()
			if !strings.Contains(message, "decision="+tt.action+" ") {
				t.Fatalf("unexpected decision log: %s", message)
			}
			if tt.raw != "" && !strings.Contains(message, "requested=unread ") {
				t.Fatalf("malformed request should log unread lifetime: %s", message)
			}
			_, timestamp, found := strings.Cut(message, " expirationTimestamp=")
			if tt.action == "deny" {
				if found {
					t.Fatalf("denied request has an expiration: %s", message)
				}
				return
			}
			if !found {
				t.Fatalf("missing expiration timestamp: %s", message)
			}
			timestamp = strings.Fields(timestamp)[0]
			if tt.lifetime == 0 {
				if timestamp != "unknown" {
					t.Fatalf("expected unknown expiration, got %q", timestamp)
				}
				return
			}
			expiration, err := time.Parse(time.RFC3339, timestamp)
			if err != nil || !strings.HasSuffix(timestamp, "Z") {
				t.Fatalf("invalid UTC expiration %q: %v", timestamp, err)
			}
			if expiration.Unix() < before+tt.lifetime || expiration.Unix() > after+tt.lifetime {
				t.Fatalf("expiration %s does not reflect admitted lifetime %ds", timestamp, tt.lifetime)
			}
		})
	}
}
