package webhook

import (
	"encoding/json"
	"expvar"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/klog/v2"

	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
)

const maxAdmissionBodyBytes = 1 << 20

var (
	universalDeserializer = serializer.NewCodecFactory(runtime.NewScheme()).UniversalDeserializer()

	decisionsAllow  atomic.Uint64
	decisionsDeny   atomic.Uint64
	decisionsMutate atomic.Uint64
)

func init() {
	expvar.Publish("token_lifetime_webhook_decisions_allow", expvar.Func(func() any {
		return decisionsAllow.Load()
	}))
	expvar.Publish("token_lifetime_webhook_decisions_deny", expvar.Func(func() any {
		return decisionsDeny.Load()
	}))
	expvar.Publish("token_lifetime_webhook_decisions_mutate", expvar.Func(func() any {
		return decisionsMutate.Load()
	}))
}

// Handler serves admission reviews and health endpoints.
type Handler struct {
	Store *policy.Store
	Ready func() bool
}

// NewMux returns an HTTP mux with admission, health, and metrics routes.
func (h *Handler) NewMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/mutate", h.ServeMutate)
	mux.HandleFunc("/healthz", h.ServeHealthz)
	mux.HandleFunc("/readyz", h.ServeReadyz)
	mux.Handle("/metrics", expvar.Handler())
	return mux
}

// ServeHealthz always returns 200.
func (h *Handler) ServeHealthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ServeReadyz returns 200 when the policy informer has synced.
func (h *Handler) ServeReadyz(w http.ResponseWriter, _ *http.Request) {
	if h.Ready != nil && !h.Ready() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ServeMutate handles AdmissionReview requests for TokenRequest CREATE.
func (h *Handler) ServeMutate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	defer func() {
		klog.V(4).Infof("admission handled in %s", time.Since(start))
	}()

	// AdmissionReview payloads for TokenRequest are small. Bound the body so a
	// caller that can reach the Service cannot exhaust webhook memory.
	r.Body = http.MaxBytesReader(w, r.Body, maxAdmissionBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		klog.Errorf("failed to read body: %v", err)
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	review := admissionv1.AdmissionReview{}
	if _, _, err := universalDeserializer.Decode(body, nil, &review); err != nil {
		klog.Errorf("failed to decode AdmissionReview: %v", err)
		http.Error(w, "failed to decode AdmissionReview", http.StatusBadRequest)
		return
	}
	if review.Request == nil {
		http.Error(w, "missing AdmissionReview.request", http.StatusBadRequest)
		return
	}

	response := h.admit(review.Request)
	response.UID = review.Request.UID

	out := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "admission.k8s.io/v1",
			Kind:       "AdmissionReview",
		},
		Response: response,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		klog.Errorf("failed to encode response: %v", err)
	}
}

func (h *Handler) admit(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	if req.Resource.Group != "" || req.Resource.Version != "v1" || req.Resource.Resource != "serviceaccounts" || req.SubResource != "token" || req.Operation != admissionv1.Create {
		decisionsAllow.Add(1)
		return &admissionv1.AdmissionResponse{Allowed: true}
	}

	pol := h.Store.Get()
	var requested int64
	requestedLog, mode := "unread", "none"
	bypass := pol == nil
	if pol != nil {
		mode = string(pol.Spec.OnExceed)
		if mode == "" {
			mode = string(tokenv1alpha1.OnExceedMutate)
		}
		exempt, err := policy.IsExempt(req.Namespace, pol.Spec.ExemptNamespaces)
		if err != nil {
			decisionsDeny.Add(1)
			return denied(err.Error())
		}
		bypass = exempt
	}

	// Decode bypassed requests for logging only; decoding failures must not
	// turn a policy bypass into a denial or use partially decoded values.
	var tokenReq authenticationv1.TokenRequest
	if err := json.Unmarshal(req.Object.Raw, &tokenReq); err != nil {
		if !bypass {
			decisionsDeny.Add(1)
			return denied(fmt.Sprintf("failed to decode TokenRequest: %v", err))
		}
	} else {
		if tokenReq.Spec.ExpirationSeconds != nil {
			requested = *tokenReq.Spec.ExpirationSeconds
		}
		requestedLog = strconv.FormatInt(requested, 10)
	}

	decision, err := policy.Evaluate(req.Namespace, requested, pol)
	if err != nil {
		klog.Errorf("policy evaluation error ns=%s sa=%s: %v", req.Namespace, req.Name, err)
		decisionsDeny.Add(1)
		return denied(err.Error())
	}

	expirationLog := ""
	if decision.Action == policy.ActionAllow || decision.Action == policy.ActionMutate {
		seconds := requested
		if decision.Action == policy.ActionMutate {
			seconds = decision.PatchExpirationSecs
		}
		expirationLog = " expirationTimestamp=" + estimatedExpirationTimestamp(time.Now(), seconds)
	}
	klog.Infof("decision=%s ns=%s sa=%s requested=%s max=%d mode=%s exempt=%v reason=%q%s",
		decision.Action, req.Namespace, req.Name, requestedLog, decision.MaxExpirationSecs, mode, decision.Exempt, decision.Reason, expirationLog)

	switch decision.Action {
	case policy.ActionAllow:
		decisionsAllow.Add(1)
		return &admissionv1.AdmissionResponse{Allowed: true}
	case policy.ActionDeny:
		decisionsDeny.Add(1)
		return denied(decision.Reason)
	case policy.ActionMutate:
		patch := expirationPatch(decision.PatchExpirationSecs)
		pt := admissionv1.PatchTypeJSONPatch
		decisionsMutate.Add(1)
		return &admissionv1.AdmissionResponse{
			Allowed:   true,
			Patch:     patch,
			PatchType: &pt,
			Result: &metav1.Status{
				Message: decision.Reason,
			},
		}
	default:
		decisionsDeny.Add(1)
		return denied(fmt.Sprintf("unknown decision action %q", decision.Action))
	}
}

// estimatedExpirationTimestamp uses the admitted lifetime; the API server may
// issue a shorter-lived token. Missing or unreadable lifetimes remain unknown.
func estimatedExpirationTimestamp(now time.Time, seconds int64) string {
	// Bound to RFC3339's four-digit years before adding, avoiding both int64
	// overflow and time.Duration's much smaller nanosecond range.
	maxUnix := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
	if seconds <= 0 || seconds > maxUnix-now.Unix() {
		return "unknown"
	}
	return time.Unix(now.Unix()+seconds, 0).UTC().Format(time.RFC3339)
}

func denied(msg string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		Allowed: false,
		Result: &metav1.Status{
			Message: msg,
		},
	}
}

func expirationPatch(seconds int64) []byte {
	// Only the integer value varies; base-10 int64 formatting is valid JSON
	// and needs no escaping or fallible general-purpose encoding.
	return []byte(`[{"op":"add","path":"/spec/expirationSeconds","value":` + strconv.FormatInt(seconds, 10) + `}]`)
}
