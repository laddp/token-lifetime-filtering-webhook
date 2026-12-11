package webhook_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	api "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/webhook"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/klog/v2"
)

func FuzzAdmissionDecode(f *testing.F) {
	for _, input := range []string{"", "{}", "null", `{"request":null}`, `{"spec":{"expirationSeconds":"invalid"}}`} {
		f.Add([]byte(input))
	}
	// Preserve the case-sensitive Kubernetes decoding regression as a seed.
	f.Add([]byte(`{"0000000":"","request":{"ResourCe":""}}`))
	for _, seconds := range []*int64{nil, int64ptr(-1), int64ptr(60), int64ptr(7200)} {
		data, err := json.Marshal(reviewFor("default", "builder", seconds))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	for _, token := range []string{`null`, `[]`, `{"spec":null}`, `{"spec":{"expirationSeconds":9223372036854775808}}`, `{"spec":{"expirationSeconds":"invalid"}}`} {
		review := reviewFor("default", "builder", nil)
		review.Request.Object.Raw = []byte(token)
		data, err := json.Marshal(review)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	state := klog.CaptureState()
	f.Cleanup(state.Restore)
	klog.LogToStderr(false)
	klog.SetOutput(io.Discard)
	handlers := []*webhook.Handler{
		{Store: policy.NewStore()},
		configuredHandler(api.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: api.OnExceedDeny}),
		configuredHandler(api.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: api.OnExceedMutate}),
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 65536 {
			return
		}
		for index, handler := range handlers {
			rr := httptest.NewRecorder()
			handler.ServeMutate(rr, httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(data)))
			if rr.Code == http.StatusBadRequest {
				continue
			}
			if rr.Code != http.StatusOK {
				t.Fatalf("unexpected HTTP status %d", rr.Code)
			}
			// Read exact wire keys: the Kubernetes decoder is case sensitive,
			// whereas encoding/json struct decoding also matches mixed-case keys.
			var input map[string]json.RawMessage
			if err := json.Unmarshal(data, &input); err != nil {
				t.Fatalf("accepted invalid review: %v", err)
			}
			var request map[string]json.RawMessage
			if err := json.Unmarshal(input["request"], &request); err != nil || request == nil {
				t.Fatalf("accepted invalid request: %v", err)
			}
			var uid string
			if raw := request["uid"]; raw != nil {
				if err := json.Unmarshal(raw, &uid); err != nil {
					t.Fatal(err)
				}
			}
			var output admissionv1.AdmissionReview
			if err := json.Unmarshal(rr.Body.Bytes(), &output); err != nil || output.Response == nil {
				t.Fatalf("invalid response: %s, %v", rr.Body.Bytes(), err)
			}
			response := output.Response
			if output.APIVersion != "admission.k8s.io/v1" || output.Kind != "AdmissionReview" || string(response.UID) != uid {
				t.Fatalf("response envelope/UID changed: %+v", output)
			}
			if index == 0 && (!response.Allowed || len(response.Patch) != 0) {
				t.Fatalf("no-policy request was enforced: %+v", response)
			}
			if len(response.Patch) == 0 {
				continue
			}
			if index != 2 || !response.Allowed || response.PatchType == nil || *response.PatchType != admissionv1.PatchTypeJSONPatch {
				t.Fatalf("unexpected mutation: %+v", response)
			}
			var ops []struct {
				Op, Path string
				Value    int64
			}
			if err := json.Unmarshal(response.Patch, &ops); err != nil || len(ops) != 1 || ops[0].Op != "add" || ops[0].Path != "/spec/expirationSeconds" || ops[0].Value != 3600 {
				t.Fatalf("invalid expiration patch: %s, %v", response.Patch, err)
			}
			// Applying a patch requires an object-valued spec; other malformed
			// shapes are ultimately rejected by API-server validation.
			var token map[string]interface{}
			if err := json.Unmarshal(request["object"], &token); err != nil {
				t.Fatal(err)
			}
			if _, ok := token["spec"].(map[string]interface{}); !ok {
				continue
			}
			patch, err := jsonpatch.DecodePatch(response.Patch)
			if err != nil {
				t.Fatal(err)
			}
			patched, err := patch.Apply(request["object"])
			if err != nil {
				t.Fatalf("mutation patch cannot be applied: %v", err)
			}
			if err := json.Unmarshal(patched, &token); err != nil {
				t.Fatal(err)
			}
			if token["spec"].(map[string]interface{})["expirationSeconds"] != float64(3600) {
				t.Fatal("mutation failed to cap expiration")
			}
		}
	})
}
