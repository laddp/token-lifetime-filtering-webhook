package workflow_test

import (
	"os"
	"path/filepath"
	"testing"

	api "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	"sigs.k8s.io/yaml"
)

// Read the shipped policies so broadening their patterns cannot silently
// exempt tenant-created projects while tests keep using safer fixture values.
func TestSamplePolicyNamespaceBoundaries(t *testing.T) {
	for _, sample := range []struct {
		file    string
		maximum int64
	}{
		{"tokenlifetimepolicy-cluster.yaml", 31536000},
		{"tokenlifetimepolicy-mutate.yaml", 2635200},
	} {
		t.Run(sample.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(repositoryRoot(), "config/samples", sample.file))
			if err != nil {
				t.Fatal(err)
			}
			var pol api.TokenLifetimePolicy
			if err := yaml.UnmarshalStrict(data, &pol); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []api.OnExceed{api.OnExceedMutate, api.OnExceedDeny} {
				pol.Spec.OnExceed = mode
				for _, ns := range []string{"openshift", "openshift-monitoring", "kube-system", "kube-public", "kube-node-lease"} {
					t.Run(string(mode)+"/exempt/"+ns, func(t *testing.T) {
						decision, err := policy.Evaluate(ns, 63072000, &pol)
						if err != nil || decision.Action != policy.ActionAllow || !decision.Exempt || decision.PatchExpirationSecs != 0 {
							t.Fatalf("platform namespace not exempt: %+v, %v", decision, err)
						}
					})
				}
				for _, ns := range []string{"openshiftcustom", "openshiftuser", "my-openshift", "kubecustom", "default"} {
					t.Run(string(mode)+"/enforced/"+ns, func(t *testing.T) {
						decision, err := policy.Evaluate(ns, 63072000, &pol)
						if err != nil || decision.Exempt || decision.MaxExpirationSecs != sample.maximum {
							t.Fatalf("tenant namespace bypassed policy: %+v, %v", decision, err)
						}
						if mode == api.OnExceedDeny {
							if decision.Action != policy.ActionDeny || decision.PatchExpirationSecs != 0 {
								t.Fatalf("expected denial: %+v", decision)
							}
						} else if decision.Action != policy.ActionMutate || decision.PatchExpirationSecs != sample.maximum {
							t.Fatalf("expected cap at %d: %+v", sample.maximum, decision)
						}
					})
				}
			}
		})
	}
}
