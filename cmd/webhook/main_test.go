package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestBuildConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	config := func(name, host string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		content := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: " + host + "\ncontexts:\n- name: test\n  context:\n    cluster: test\ncurrent-context: test\n"
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	explicit := config("explicit", "https://explicit.example.test")
	env := config("environment", "https://environment.example.test")
	t.Setenv("KUBECONFIG", env)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	for _, tt := range []struct{ name, path, want string }{{"explicit overrides environment", explicit, "https://explicit.example.test"}, {"environment overrides in-cluster", "", "https://environment.example.test"}} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildConfig(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != tt.want {
				t.Fatalf("host %q, want %q", got.Host, tt.want)
			}
		})
	}
	if _, err := buildConfig(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("invalid explicit path fell back to environment")
	}
	t.Setenv("KUBECONFIG", filepath.Join(dir, "missing"))
	if _, err := buildConfig(""); err == nil || errors.Is(err, rest.ErrNotInCluster) {
		t.Fatalf("invalid environment path fell back: %v", err)
	}
	t.Setenv("KUBECONFIG", "")
	if _, err := buildConfig(""); !errors.Is(err, rest.ErrNotInCluster) {
		t.Fatalf("expected in-cluster fallback, got %v", err)
	}
}

func TestWaitForSync(t *testing.T) {
	for _, synced := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		if !synced {
			cancel()
		}
		done := make(chan struct{})
		go func() { waitForSync(ctx, func() bool { return synced }); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("sync wait did not finish")
		}
		cancel()
	}
}

func TestSuccessfulInClusterConfigSelection(t *testing.T) {
	t.Setenv("KUBECONFIG", "")
	want := &rest.Config{Host: "https://in-cluster.example.test", BearerToken: "service-account-token", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("cluster-ca")}}
	calls := 0
	got, err := configFromSources("", func() (*rest.Config, error) { calls++; return want, nil })
	if err != nil || got != want || calls != 1 {
		t.Fatalf("in-cluster selection: config %v, calls %d, error %v", got, calls, err)
	}
	failure := errors.New("service-account credentials unavailable")
	if _, err = configFromSources("", func() (*rest.Config, error) { return nil, failure }); !errors.Is(err, failure) {
		t.Fatalf("credential error not propagated: %v", err)
	}
	// An explicit but invalid kubeconfig must not fall back to a service account.
	if _, err = configFromSources(filepath.Join(t.TempDir(), "missing"), func() (*rest.Config, error) { t.Fatal("unexpected in-cluster fallback"); return want, nil }); err == nil {
		t.Fatal("invalid explicit config accepted")
	}
}
