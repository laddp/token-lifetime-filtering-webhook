package integration_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// These command-level tests run in the normal local suite. The same helpers are
// used by the opt-in lifecycle test; no cluster connection is needed here.
type commandRunner func(...string) ([]byte, error)

func resetInstallation(run commandRunner) (bool, error) {
	out, err := run("get", "namespace/token-lifetime-webhook", "--ignore-not-found", "-o", "name")
	if err != nil {
		return false, fmt.Errorf("inspect workload namespace: %w: %s", err, out)
	}
	existingNamespace := strings.TrimSpace(string(out)) != ""
	if err = removeInstallation(run, false); err != nil {
		return existingNamespace, err
	}
	return existingNamespace, nil
}

func removeInstallation(run commandRunner, removeNamespace bool) error {
	// Delete the registration first, so even an unavailable old installation
	// cannot block token mounts or recovery. The CRD removes old policy instances.
	commands := [][]string{
		{"delete", "mutatingwebhookconfiguration/token-lifetime-webhook", "--ignore-not-found", "--wait=true", "--timeout=180s"},
		{"delete", "deployment/token-lifetime-webhook", "service/token-lifetime-webhook", "serviceaccount/token-lifetime-webhook", "poddisruptionbudget/token-lifetime-webhook", "secret/token-lifetime-webhook-tls", "-n", "token-lifetime-webhook", "--ignore-not-found", "--wait=true", "--timeout=180s"},
		{"delete", "clusterrolebinding/token-lifetime-webhook", "clusterrole/token-lifetime-webhook", "--ignore-not-found", "--wait=true", "--timeout=180s"},
		{"delete", "crd/tokenlifetimepolicies.tokenfiltering.openshift.io", "--ignore-not-found", "--wait=true", "--timeout=180s"},
	}
	if removeNamespace {
		commands = append(commands, []string{"delete", "namespace/token-lifetime-webhook", "--ignore-not-found", "--wait=true", "--timeout=180s"})
	}
	for _, args := range commands {
		if out, err := run(args...); err != nil {
			return fmt.Errorf("oc %v: %w: %s", args, err, out)
		}
	}
	return nil
}

type fakeInstallation struct {
	resources map[string]bool
	calls     [][]string
	failure   string
}

func (f *fakeInstallation) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	if strings.Join(args[:2], " ") == f.failure {
		return []byte("simulated failure"), fmt.Errorf("command failed")
	}
	if args[0] == "get" {
		if f.resources[args[1]] {
			return []byte(args[1] + "\n"), nil
		}
		return nil, nil
	}
	if args[0] != "delete" {
		return nil, fmt.Errorf("unexpected command %v", args)
	}
	for _, resource := range args[1:] {
		if strings.HasPrefix(resource, "-") {
			break
		}
		delete(f.resources, resource)
		if resource == "crd/tokenlifetimepolicies.tokenfiltering.openshift.io" {
			delete(f.resources, "tokenlifetimepolicy/cluster")
		}
	}
	return nil, nil
}
func existingInstallation() *fakeInstallation {
	return &fakeInstallation{resources: map[string]bool{
		"namespace/token-lifetime-webhook":                    true,
		"mutatingwebhookconfiguration/token-lifetime-webhook": true,
		"deployment/token-lifetime-webhook":                   true, "service/token-lifetime-webhook": true, "serviceaccount/token-lifetime-webhook": true, "poddisruptionbudget/token-lifetime-webhook": true, "secret/token-lifetime-webhook-tls": true,
		"clusterrolebinding/token-lifetime-webhook": true, "clusterrole/token-lifetime-webhook": true, "crd/tokenlifetimepolicies.tokenfiltering.openshift.io": true, "tokenlifetimepolicy/cluster": true,
		"configmap/unrelated": true, "namespace/unrelated": true, "deployment/unrelated": true,
	}}
}

func TestResetExistingInstallation(t *testing.T) {
	fake := existingInstallation()
	present, err := resetInstallation(fake.run)
	if err != nil || !present {
		t.Fatalf("reset: existing namespace %v, error %v", present, err)
	}
	want := map[string]bool{"namespace/token-lifetime-webhook": true, "configmap/unrelated": true, "namespace/unrelated": true, "deployment/unrelated": true}
	if !reflect.DeepEqual(fake.resources, want) {
		t.Fatalf("reset left project resources or removed unrelated resources: %v", fake.resources)
	}
	if fake.calls[1][1] != "mutatingwebhookconfiguration/token-lifetime-webhook" {
		t.Fatal("reset did not unregister the webhook first")
	}
	for _, args := range fake.calls[1:] {
		if !strings.Contains(strings.Join(args, " "), "--wait=true --timeout=180s") {
			t.Fatalf("reset does not wait for deletion: %v", args)
		}
	}
	// Missing old resources are valid, so repeating reset is safe.
	if _, err = resetInstallation(fake.run); err != nil {
		t.Fatal(err)
	}
	if err = removeInstallation(fake.run, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fake.resources, want) {
		t.Fatal("final cleanup removed a pre-existing namespace")
	}
}

func TestCleanupNamespaceOwnership(t *testing.T) {
	fake := &fakeInstallation{resources: map[string]bool{"namespace/unrelated": true}}
	present, err := resetInstallation(fake.run)
	if err != nil || present {
		t.Fatalf("empty cluster reset: %v, %v", present, err)
	}
	fake.resources["namespace/token-lifetime-webhook"] = true
	if err = removeInstallation(fake.run, true); err != nil {
		t.Fatal(err)
	}
	if fake.resources["namespace/token-lifetime-webhook"] || !fake.resources["namespace/unrelated"] {
		t.Fatalf("wrong namespace cleanup: %v", fake.resources)
	}
}

func TestResetStopsOnFailure(t *testing.T) {
	for _, failure := range []string{"get namespace/token-lifetime-webhook", "delete mutatingwebhookconfiguration/token-lifetime-webhook", "delete deployment/token-lifetime-webhook"} {
		t.Run(failure, func(t *testing.T) {
			fake := existingInstallation()
			fake.failure = failure
			if _, err := resetInstallation(fake.run); err == nil {
				t.Fatal("reset ignored deletion or authorization error")
			}
			if !fake.resources["crd/tokenlifetimepolicies.tokenfiltering.openshift.io"] {
				t.Fatal("reset continued after failure")
			}
			if failure == "delete mutatingwebhookconfiguration/token-lifetime-webhook" && !fake.resources["deployment/token-lifetime-webhook"] {
				t.Fatal("workload removed despite failed webhook unregistration")
			}
		})
	}
}

// Admission denials do not consistently carry the Forbidden reason/code across
// API servers. Match our webhook's explicit decision rather than transport errors.
func isPolicyDenial(err error) bool {
	return err != nil && strings.Contains(err.Error(), `admission webhook "tokenlifetime.tokenfiltering.openshift.io" denied the request:`) && strings.Contains(err.Error(), "exceeds max")
}

func TestPolicyDenialClassification(t *testing.T) {
	for _, tt := range []struct {
		message string
		want    bool
	}{
		{`admission webhook "tokenlifetime.tokenfiltering.openshift.io" denied the request: requested 2h (7200s) exceeds max 1h (3600s)`, true},
		{`admission webhook "other.example" denied the request: exceeds max`, false},
		{`failed calling webhook "tokenlifetime.tokenfiltering.openshift.io": service unavailable`, false},
		{`admission webhook "tokenlifetime.tokenfiltering.openshift.io" denied the request: invalid configuration`, false},
		{"", false},
	} {
		if got := isPolicyDenial(errors.New(tt.message)); got != tt.want {
			t.Errorf("classification of %q = %v, want %v", tt.message, got, tt.want)
		}
	}
	if isPolicyDenial(nil) {
		t.Fatal("successful request classified as denial")
	}
}
