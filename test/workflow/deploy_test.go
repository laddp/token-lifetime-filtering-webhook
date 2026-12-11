package workflow_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type deploymentCheck struct {
	root, dir string
	env       []string
}

func fakeTools(t *testing.T) *deploymentCheck {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is required for deployment workflow tests")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
	dir := t.TempDir()
	tools := map[string]string{
		"podman": `#!/bin/sh
set -eu
printf 'podman %s\n' "$*" >> "$WORKFLOW_TEST_DIR/calls"
test "$1" = push
test "$2" = --digestfile
printf '%s\n' "$3" > "$WORKFLOW_TEST_DIR/digest-path"
if [ "$WORKFLOW_FAIL" = push ]; then exit 1; fi
printf '%s\n' 'sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' > "$3"
`,
		"oc": `#!/bin/sh
set -eu
printf 'oc %s\n' "$*" >> "$WORKFLOW_TEST_DIR/calls"
if [ "$1 $2" = "$WORKFLOW_FAIL" ]; then exit 1; fi
if [ "$1" = apply ] && [ "$2" = -f ]; then
  case "$3" in */manifests.yaml) cp "$3" "$WORKFLOW_TEST_DIR/workload";; esac
fi
`,
	}
	for name, contents := range tools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0755); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "WORKFLOW_TEST_DIR="+dir, "WORKFLOW_FAIL=", "MAKEFLAGS=", "MFLAGS=", "MAKELEVEL=0", "GOBIN="+filepath.Join(dir, "gobin"))
	return &deploymentCheck{root: root, dir: dir, env: env}
}
func (c *deploymentCheck) run(args ...string) ([]byte, error) {
	command := exec.Command("make", args...)
	command.Dir = c.root
	command.Env = c.env
	return command.CombinedOutput()
}
func (c *deploymentCheck) read(t *testing.T, name string) string {
	t.Helper()
	out, err := os.ReadFile(filepath.Join(c.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
func (c *deploymentCheck) checkCleanup(t *testing.T) {
	t.Helper()
	path := strings.TrimSpace(c.read(t, "digest-path"))
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("temporary deployment directory remains: %s (error %v)", filepath.Dir(path), err)
	}
}

func TestDeployLocalPinsPushedImage(t *testing.T) {
	for _, tt := range []struct{ image, repo string }{
		{"quay.io/pladd/token-lifetime-webhook:latest", "quay.io/pladd/token-lifetime-webhook"},
		{"registry.example.test:5000/team/webhook:dev", "registry.example.test:5000/team/webhook"},
		{"registry.example.test:5000/team/webhook", "registry.example.test:5000/team/webhook"},
	} {
		t.Run(tt.image, func(t *testing.T) {
			c := fakeTools(t)
			manifest := filepath.Join(c.root, "config/deploy/manifests.yaml")
			original, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			out, err := c.run("deploy-local", "IMG="+tt.image)
			if err != nil {
				t.Fatalf("deploy-local: %v\n%s", err, out)
			}
			calls := c.read(t, "calls")
			if !strings.HasPrefix(calls, "podman push --digestfile ") {
				t.Fatalf("deployment did not push first: %s", calls)
			}
			if !strings.Contains(strings.SplitN(calls, "\n", 2)[0], " "+tt.image) {
				t.Fatal("wrong source image pushed")
			}
			rendered := c.read(t, "workload")
			expected := strings.Replace(string(original), "image: quay.io/pladd/token-lifetime-webhook:latest", "image: "+tt.repo+"@"+digest, 1)
			if rendered != expected {
				t.Fatal("workload was not pinned to the pushed digest with other fields preserved")
			}
			restart := strings.Index(calls, "oc rollout restart ")
			ready := strings.Index(calls, "oc rollout status ")
			register := strings.Index(calls, "oc apply -f config/webhook")
			if restart < 0 || ready < restart || register < ready {
				t.Fatalf("unsafe deployment order: %s", calls)
			}
			current, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(original, current) {
				t.Fatal("checked-in manifest was modified")
			}
			c.checkCleanup(t)
		})
	}
}

func TestDeployLocalStopsOnFailure(t *testing.T) {
	for _, failure := range []string{"push", "rollout status"} {
		t.Run(failure, func(t *testing.T) {
			c := fakeTools(t)
			c.env = append(c.env, "WORKFLOW_FAIL="+failure)
			if out, err := c.run("deploy-local"); err == nil {
				t.Fatalf("deploy-local unexpectedly succeeded: %s", out)
			}
			calls := c.read(t, "calls")
			if failure == "push" && strings.Contains(calls, "oc ") {
				t.Fatal("cluster was changed after failed push")
			}
			if strings.Contains(calls, "oc apply -f config/webhook") {
				t.Fatal("webhook registered after failed deployment")
			}
			c.checkCleanup(t)
		})
	}
}

func TestDeployLocalDryRunDoesNotPush(t *testing.T) {
	c := fakeTools(t)
	if out, err := c.run("-n", "deploy-local"); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("dry run executed deployment commands")
	}
}

func TestDeployPublishedDoesNotPush(t *testing.T) {
	c := fakeTools(t)
	if out, err := c.run("deploy"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	calls := c.read(t, "calls")
	if strings.Contains(calls, "podman ") || !strings.Contains(calls, "oc apply -f config/deploy/manifests.yaml") {
		t.Fatal("published deployment did not use checked-in YAML directly")
	}
}
