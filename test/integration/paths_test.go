package integration_test

import (
	"os"
	"path/filepath"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// go test changes the working directory to the package directory. Kubeconfig
// paths use the repository root, matching the README and Makefile workflow.
func resolveKubeconfig(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

func TestKubeconfigPathResolution(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "external.kubeconfig")
	for _, tt := range []struct{ name, path, want string }{
		{"relative", "stuff/test.kubeconfig", filepath.Join(root, "stuff/test.kubeconfig")},
		{"dot relative", "./stuff/test.kubeconfig", filepath.Join(root, "stuff/test.kubeconfig")},
		{"parent relative", "../test.kubeconfig", filepath.Join(root, "../test.kubeconfig")},
		{"absolute", external, external},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveKubeconfig(root, tt.path); got != tt.want {
				t.Fatalf("resolved %q to %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestRelativeKubeconfigLoadsOutsidePackageDirectory(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "stuff")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	config := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://test-cluster.example.test
contexts:
- name: test
  context:
    cluster: test
current-context: test
`
	if err := os.WriteFile(filepath.Join(directory, "test.kubeconfig"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	// The test itself runs from test/integration, not this temporary repository.
	cfg, err := clientcmd.BuildConfigFromFlags("", resolveKubeconfig(root, "./stuff/test.kubeconfig"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://test-cluster.example.test" {
		t.Fatalf("wrong configuration loaded: %s", cfg.Host)
	}
}
