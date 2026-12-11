package webhook_test

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/webhook"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func configuredHandler(spec tokenv1alpha1.TokenLifetimePolicySpec) *webhook.Handler {
	s := policy.NewStore()
	s.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: spec})
	return &webhook.Handler{Store: s}
}

func TestMalformedAdmissionReview(t *testing.T) {
	h := &webhook.Handler{Store: policy.NewStore()}
	for _, body := range []string{`not json`, `{}`, `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview"}`, `{"apiVersion":"admission.k8s.io/v1","kind":"AdmissionReview","request":"invalid"}`} {
		rr := httptest.NewRecorder()
		h.NewMux().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader(body)))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("body %q: HTTP %d", body, rr.Code)
		}
	}
}

func TestUnrelatedRequestsBypassPolicy(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*admissionv1.AdmissionRequest)
	}{
		{"group", func(r *admissionv1.AdmissionRequest) { r.Resource.Group = "other" }},
		{"version", func(r *admissionv1.AdmissionRequest) { r.Resource.Version = "v2" }},
		{"resource", func(r *admissionv1.AdmissionRequest) { r.Resource.Resource = "secrets" }},
		{"subresource", func(r *admissionv1.AdmissionRequest) { r.SubResource = "status" }},
		{"operation", func(r *admissionv1.AdmissionRequest) { r.Operation = admissionv1.Update }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := configuredHandler(tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "invalid", ExemptNamespaces: []string{"["}})
			review := reviewFor("default", "default", int64ptr(7200))
			tt.change(review.Request)
			review.Request.Object.Raw = []byte(`{"spec":{"expirationSeconds":"invalid"}}`)
			out := post(t, h, review)
			if !out.Response.Allowed || len(out.Response.Patch) != 0 || out.Response.UID != review.Request.UID {
				t.Fatalf("unexpected response: %+v", out.Response)
			}
		})
	}
}

func TestInvalidPolicyDenies(t *testing.T) {
	for _, tt := range []struct {
		name    string
		spec    tokenv1alpha1.TokenLifetimePolicySpec
		message string
	}{
		{"duration", tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "invalid"}, "invalid maxExpiration"},
		{"glob", tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", ExemptNamespaces: []string{"["}}, "invalid exemptNamespaces"},
		{"mode", tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: "invalid"}, "invalid onExceed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			review := reviewFor("default", "default", int64ptr(7200))
			out := post(t, configuredHandler(tt.spec), review)
			if out.Response.Allowed || out.Response.Result == nil || !strings.Contains(out.Response.Result.Message, tt.message) || out.Response.UID != review.Request.UID {
				t.Fatalf("unexpected denial: %+v", out.Response)
			}
		})
	}
}

func TestMutationPatchApplies(t *testing.T) {
	for _, tt := range []struct {
		expiration *int64
		maximum    string
		want       int64
	}{
		{nil, "1h", 3600},
		{int64ptr(0), "1h", 3600},
		{int64ptr(7200), "1h", 3600},
		{nil, "9223372036854775807s", math.MaxInt64},
	} {
		review := reviewFor("default", "default", tt.expiration)
		// Preserve an unrelated field while patching expiration.
		var input map[string]interface{}
		if err := json.Unmarshal(review.Request.Object.Raw, &input); err != nil {
			t.Fatal(err)
		}
		input["spec"].(map[string]interface{})["audiences"] = []string{"example-audience"}
		review.Request.Object.Raw, _ = json.Marshal(input)
		out := post(t, configuredHandler(tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: tt.maximum}), review)
		if !out.Response.Allowed || out.Response.UID != review.Request.UID || out.Response.PatchType == nil || *out.Response.PatchType != admissionv1.PatchTypeJSONPatch {
			t.Fatalf("unexpected response: %+v", out.Response)
		}
		var ops []struct {
			Op, Path string
			Value    int64
		}
		if err := json.Unmarshal(out.Response.Patch, &ops); err != nil {
			t.Fatal(err)
		}
		if len(ops) != 1 || ops[0].Op != "add" || ops[0].Path != "/spec/expirationSeconds" || ops[0].Value != tt.want {
			t.Fatalf("invalid patch: %s", out.Response.Patch)
		}
		patch, err := jsonpatch.DecodePatch(out.Response.Patch)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := patch.Apply(review.Request.Object.Raw)
		if err != nil {
			t.Fatal(err)
		}
		var token authenticationv1.TokenRequest
		if err := json.Unmarshal(updated, &token); err != nil {
			t.Fatal(err)
		}
		if token.Spec.ExpirationSeconds == nil || *token.Spec.ExpirationSeconds != tt.want || len(token.Spec.Audiences) != 1 || token.Spec.Audiences[0] != "example-audience" {
			t.Fatal("patch failed to preserve token fields or cap expiration")
		}
	}
}

func TestHealthAndReadiness(t *testing.T) {
	for _, tt := range []struct {
		name   string
		ready  func() bool
		status int
	}{{"synced", func() bool { return true }, http.StatusOK}, {"not synced", func() bool { return false }, http.StatusServiceUnavailable}, {"no callback", nil, http.StatusOK}} {
		t.Run(tt.name, func(t *testing.T) {
			h := &webhook.Handler{Store: policy.NewStore(), Ready: tt.ready}
			for _, path := range []string{"/readyz", "/healthz"} {
				rr := httptest.NewRecorder()
				h.NewMux().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
				want := tt.status
				if path == "/healthz" {
					want = http.StatusOK
				}
				if rr.Code != want {
					t.Fatalf("%s: HTTP %d, want %d", path, rr.Code, want)
				}
				if want == http.StatusOK && rr.Body.String() != "ok" {
					t.Fatalf("%s: unexpected body %q", path, rr.Body.String())
				}
			}
		})
	}
}

func TestDecisionMetrics(t *testing.T) {
	h := configuredHandler(tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h"})
	snapshot := func() map[string]int64 {
		t.Helper()
		rr := httptest.NewRecorder()
		h.NewMux().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rr.Code != http.StatusOK {
			t.Fatal(rr.Code)
		}
		var all map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &all); err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, name := range []string{"allow", "deny", "mutate"} {
			key := "token_lifetime_webhook_decisions_" + name
			var value int64
			if err := json.Unmarshal(all[key], &value); err != nil {
				t.Fatal(err)
			}
			out[name] = value
		}
		return out
	}
	before := snapshot()
	post(t, h, reviewFor("default", "default", int64ptr(60)))
	post(t, h, reviewFor("default", "default", int64ptr(7200)))
	h.Store.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: tokenv1alpha1.OnExceedDeny}})
	post(t, h, reviewFor("default", "default", int64ptr(7200)))
	after := snapshot()
	for _, name := range []string{"allow", "deny", "mutate"} {
		if after[name]-before[name] != 1 {
			t.Fatalf("%s counter delta = %d", name, after[name]-before[name])
		}
	}
}

type failingResponseWriter struct {
	header http.Header
	writes int
	status int
}

func (w *failingResponseWriter) Header() http.Header    { return w.header }
func (w *failingResponseWriter) WriteHeader(status int) { w.status = status }
func (w *failingResponseWriter) Write(data []byte) (int, error) {
	w.writes++
	return 0, io.ErrClosedPipe
}

func TestAdmissionResponseWriteFailure(t *testing.T) {
	review := reviewFor("default", "default", int64ptr(7200))
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	writer := &failingResponseWriter{header: make(http.Header)}
	configuredHandler(tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: tokenv1alpha1.OnExceedDeny}).NewMux().ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(body)))
	if writer.writes != 1 || writer.header.Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected response handling: %+v", writer)
	}
}
