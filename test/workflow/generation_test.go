package workflow_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
)

const crdFile = "tokenfiltering.openshift.io_tokenlifetimepolicies.yaml"

// Compare the full API contract, ignoring documentation and generator metadata.
// In particular defaults, CEL rules, enum, field types, scope, and printer
// columns must all survive regeneration.
func crdContract(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]interface{}
	if err := yaml.UnmarshalStrict(data, &document); err != nil {
		t.Fatal(err)
	}
	metadata := document["metadata"].(map[string]interface{})
	delete(metadata, "annotations")
	var normalize func(interface{})
	normalize = func(value interface{}) {
		switch v := value.(type) {
		case map[string]interface{}:
			delete(v, "description")
			if subresources, ok := v["subresources"].(map[string]interface{}); ok && len(subresources) == 0 {
				delete(v, "subresources")
			}
			for _, child := range v {
				normalize(child)
			}
		case []interface{}:
			for _, child := range v {
				normalize(child)
			}
		}
	}
	normalize(document)
	return document
}

func TestCRDRegeneration(t *testing.T) {
	tool := os.Getenv("CONTROLLER_GEN")
	if tool == "" {
		var err error
		tool, err = exec.LookPath("controller-gen")
		if err != nil {
			t.Skip("run make test-generated to install controller-gen and check CRD regeneration")
		}
	}
	root := repositoryRoot()
	output := t.TempDir()
	command := exec.Command(tool, "crd", "paths=./api/...", "output:crd:artifacts:config="+output)
	command.Dir = root
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("CRD generation failed: %v\n%s", err, data)
	}
	want := crdContract(t, filepath.Join(root, "config/crd", crdFile))
	got := crdContract(t, filepath.Join(output, crdFile))
	if !reflect.DeepEqual(got, want) {
		before, _ := json.MarshalIndent(want, "", "  ")
		after, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("regenerated CRD changed the API contract; update API markers and checked-in YAML together\nchecked-in:\n%s\ngenerated:\n%s", before, after)
	}
}
