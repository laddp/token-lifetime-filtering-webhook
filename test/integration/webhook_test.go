//go:build integration

package integration_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const workloadNamespace = "token-lifetime-webhook"
const webhookName = "token-lifetime-webhook"

var policyResource = schema.GroupVersionResource{Group: "tokenfiltering.openshift.io", Version: "v1alpha1", Resource: "tokenlifetimepolicies"}

type cluster struct {
	t                           *testing.T
	kube                        *kubernetes.Clientset
	policies                    dynamic.ResourceInterface
	kubeconfig, root, namespace string
	removeWorkloadNamespace     bool
}

// TestOpenShiftLifecycle replaces any existing project installation on the
// selected test cluster, then removes the test resources. Other resources remain.
func TestOpenShiftLifecycle(t *testing.T) {
	kubeconfig := os.Getenv("WEBHOOK_TEST_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("set WEBHOOK_TEST_KUBECONFIG to an OpenShift test cluster")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
	absolute := resolveKubeconfig(root, kubeconfig)
	cfg, err := clientcmd.BuildConfigFromFlags("", absolute)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Timeout = 15 * time.Second
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := &cluster{t: t, kube: kube, policies: dyn.Resource(policyResource), kubeconfig: absolute, root: root}
	existingNamespace, err := resetInstallation(c.command)
	if err != nil {
		t.Fatalf("reset existing installation: %v", err)
	}
	c.removeWorkloadNamespace = !existingNamespace
	t.Cleanup(func() { c.cleanup() })
	c.oc("apply", "-f", "config/crd")
	c.oc("wait", "--for=condition=Established", "crd/tokenlifetimepolicies.tokenfiltering.openshift.io", "--timeout=120s")
	if !c.run("CRD defaults and validation", c.testCRD) {
		return
	}
	ns, err := kube.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "token-lifetime-test-"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c.namespace = ns.Name
	_, err = kube.CoreV1().ServiceAccounts(c.namespace).Create(context.Background(), &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "probe"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Apply the checked-in YAML with only the selected test image substituted.
	image := os.Getenv("WEBHOOK_TEST_IMAGE")
	if image == "" {
		image = "quay.io/pladd/token-lifetime-webhook:latest"
	}
	data, err := os.ReadFile(filepath.Join(c.root, "config/deploy/manifests.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "quay.io/pladd/token-lifetime-webhook:latest", image, 1))
	path := filepath.Join(t.TempDir(), "workload.yaml")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	c.oc("apply", "-f", path)
	c.oc("apply", "--dry-run=server", "--warnings-as-errors", "-f", path)
	c.rollout()
	// Startup succeeds before a fail-closed registration exists.
	c.oc("apply", "-f", "config/webhook")
	c.waitForCA()
	tests := []struct {
		name string
		run  func(*testing.T)
	}{
		{"no policy allows unchanged", func(t *testing.T) { c.expectLifetime(t, 7200, 7200) }},
		{"default one-year mutation", func(t *testing.T) {
			c.applyPolicy(t, map[string]interface{}{})
			c.expectLifetime(t, 63072000, 31536000)
		}},
		{"live maximum update and under-limit request", func(t *testing.T) {
			c.applyPolicy(t, map[string]interface{}{"maxExpiration": "1h", "onExceed": "Mutate"})
			c.expectLifetime(t, 7200, 3600)
			c.expectLifetime(t, 1800, 1800)
		}},
		{"live Deny mode", func(t *testing.T) {
			c.applyPolicy(t, map[string]interface{}{"maxExpiration": "1h", "onExceed": "Deny"})
			c.expectDenied(t)
		}},
		{"namespace exemption", func(t *testing.T) {
			c.applyPolicy(t, map[string]interface{}{"maxExpiration": "1h", "onExceed": "Deny", "exemptNamespaces": []interface{}{c.namespace}})
			c.expectLifetime(t, 7200, 7200)
		}},
		{"policy deletion and recreation", func(t *testing.T) {
			c.applyPolicy(t, map[string]interface{}{"maxExpiration": "1h", "onExceed": "Deny"})
			c.expectDenied(t)
			if err := c.policies.Delete(context.Background(), "cluster", metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			c.expectLifetime(t, 7200, 7200)
			c.applyPolicy(t, map[string]interface{}{"maxExpiration": "1h", "onExceed": "Deny"})
			c.expectDenied(t)
		}},
		{"outage and recovery", c.testRecovery},
	}
	for _, test := range tests {
		if !c.run(test.name, test.run) {
			return
		}
	}
}

// Subtests run sequentially; direct helper failures belong to the active subtest.
func (c *cluster) run(name string, test func(*testing.T)) bool {
	parent := c.t
	return parent.Run(name, func(t *testing.T) {
		c.t = t
		defer func() { c.t = parent }()
		test(t)
	})
}

func (c *cluster) command(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "oc", append([]string{"--kubeconfig", c.kubeconfig}, args...)...)
	command.Dir = c.root
	return command.CombinedOutput()
}
func (c *cluster) oc(args ...string) []byte {
	c.t.Helper()
	out, err := c.command(args...)
	if err != nil {
		c.t.Fatalf("oc %v: %v\n%s", args, err, out)
	}
	return out
}
func (c *cluster) cleanup() {
	if err := removeInstallation(c.command, c.removeWorkloadNamespace); err != nil {
		c.t.Errorf("cleanup installation: %v", err)
		return
	}
	if c.namespace != "" {
		args := []string{"delete", "namespace", c.namespace, "--ignore-not-found", "--wait=true", "--timeout=180s"}
		if out, err := c.command(args...); err != nil {
			c.t.Errorf("cleanup test namespace: %v\n%s", err, out)
		}
	}
}
func (c *cluster) rollout() {
	c.oc("rollout", "status", "deployment/"+webhookName, "-n", workloadNamespace, "--timeout=180s")
}
func poll(t *testing.T, description string, check func() (bool, error)) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Minute)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var last error
	for {
		ok, err := check()
		if ok {
			return
		}
		last = err
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s: %v", description, last)
		case <-tick.C:
		}
	}
}
func (c *cluster) waitForCA() {
	poll(c.t, "Service CA injection", func() (bool, error) {
		m, err := c.kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(context.Background(), webhookName, metav1.GetOptions{})
		return err == nil && len(m.Webhooks) == 1 && len(m.Webhooks[0].ClientConfig.CABundle) > 0, err
	})
}
func (c *cluster) testCRD(t *testing.T) {
	ctx := context.Background()
	p := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "tokenfiltering.openshift.io/v1alpha1", "kind": "TokenLifetimePolicy", "metadata": map[string]interface{}{"name": "cluster"}, "spec": map[string]interface{}{}}}
	got, err := c.policies.Create(ctx, p, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{"maxExpiration": "1y", "onExceed": "Mutate"} {
		value, _, err := unstructured.NestedString(got.Object, "spec", field)
		if err != nil || value != want {
			t.Fatalf("default %s=%q, error %v", field, value, err)
		}
	}
	other := p.DeepCopy()
	other.SetName("other")
	if _, err = c.policies.Create(ctx, other, metav1.CreateOptions{}); !apierrors.IsInvalid(err) {
		t.Fatalf("non-singleton accepted or wrong failure: %v", err)
	}
	bad := got.DeepCopy()
	_ = unstructured.SetNestedField(bad.Object, "InvalidMode", "spec", "onExceed")
	if _, err = c.policies.Update(ctx, bad, metav1.UpdateOptions{}); !apierrors.IsInvalid(err) {
		t.Fatalf("invalid mode accepted or wrong failure: %v", err)
	}
	if err = c.policies.Delete(ctx, "cluster", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
}
func (c *cluster) applyPolicy(t *testing.T, spec map[string]interface{}) {
	t.Helper()
	ctx := context.Background()
	p := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "tokenfiltering.openshift.io/v1alpha1", "kind": "TokenLifetimePolicy", "metadata": map[string]interface{}{"name": "cluster"}, "spec": spec}}
	old, err := c.policies.Get(ctx, "cluster", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = c.policies.Create(ctx, p, metav1.CreateOptions{})
	} else if err == nil {
		p.SetResourceVersion(old.GetResourceVersion())
		_, err = c.policies.Update(ctx, p, metav1.UpdateOptions{})
	}
	if err != nil {
		t.Fatal(err)
	}
}
func (c *cluster) token(namespace, account string, seconds int64) (*authenticationv1.TokenRequest, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return c.kube.CoreV1().ServiceAccounts(namespace).CreateToken(ctx, account, &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &seconds}}, metav1.CreateOptions{})
}
func (c *cluster) expectLifetime(t *testing.T, requested, want int64) {
	t.Helper()
	poll(t, fmt.Sprintf("requested lifetime %ds to become %ds", requested, want), func() (bool, error) {
		token, err := c.token(c.namespace, "probe", requested)
		if err != nil {
			return false, err
		}
		if token.Spec.ExpirationSeconds == nil || *token.Spec.ExpirationSeconds != want {
			return false, fmt.Errorf("unexpected response expirationSeconds (wanted %d)", want)
		}
		// Check issued JWT claims as well as the admitted request, without logging the token.
		parts := strings.Split(token.Status.Token, ".")
		if len(parts) != 3 {
			return false, fmt.Errorf("issued token is not a JWT")
		}
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return false, fmt.Errorf("invalid JWT encoding")
		}
		var claims struct {
			Issued  int64 `json:"iat"`
			Expires int64 `json:"exp"`
		}
		if err = json.Unmarshal(payload, &claims); err != nil {
			return false, fmt.Errorf("invalid JWT claims")
		}
		lifetime := claims.Expires - claims.Issued
		if claims.Issued <= 0 || lifetime <= 0 || lifetime > want {
			return false, fmt.Errorf("issued lifetime %ds exceeds admitted %ds or is nonpositive", lifetime, want)
		}
		if token.Status.ExpirationTimestamp.Unix() != claims.Expires {
			return false, fmt.Errorf("expirationTimestamp differs from JWT exp")
		}
		return true, nil
	})
}
func (c *cluster) expectDenied(t *testing.T) {
	t.Helper()
	poll(t, "over-limit rejection", func() (bool, error) {
		_, err := c.token(c.namespace, "probe", 7200)
		if err == nil {
			return false, fmt.Errorf("request still allowed")
		}
		if !isPolicyDenial(err) {
			return false, fmt.Errorf("unexpected request error: %v", err)
		}
		return true, nil
	})
}
func (c *cluster) testRecovery(t *testing.T) {
	// These conditions establish a real Service CA TLS call before outage testing.
	c.expectDenied(t)
	registration, err := c.kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(context.Background(), webhookName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if registration.Webhooks[0].FailurePolicy == nil || *registration.Webhooks[0].FailurePolicy != admissionv1.Fail {
		t.Fatal("webhook is not fail-closed")
	}
	c.oc("scale", "deployment/"+webhookName, "-n", workloadNamespace, "--replicas=0")
	c.oc("wait", "--for=delete", "pod", "-l", "app.kubernetes.io/name=token-lifetime-webhook", "-n", workloadNamespace, "--timeout=180s")
	poll(t, "fail-closed outage", func() (bool, error) {
		_, err := c.token(c.namespace, "probe", 1800)
		return err != nil && strings.Contains(err.Error(), "failed calling webhook"), err
	})
	// Its own ServiceAccount remains able to mount tokens even with every pod down.
	if _, err = c.token(workloadNamespace, webhookName, 1800); err != nil {
		t.Fatalf("own namespace not excluded during outage: %v", err)
	}
	c.oc("delete", "-f", "config/webhook")
	c.expectLifetime(t, 7200, 7200)
	c.oc("scale", "deployment/"+webhookName, "-n", workloadNamespace, "--replicas=2")
	c.rollout()
	c.oc("apply", "-f", "config/webhook")
	c.waitForCA()
	c.expectDenied(t)
}
