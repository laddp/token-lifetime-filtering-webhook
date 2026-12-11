package workflow_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestImageClean(t *testing.T) {
	for _, tt := range []struct {
		name, image, state string
		wantError          bool
	}{
		{"default", "", "present", false},
		{"custom image", "registry.example.test:5000/team/webhook:dev", "present", false},
		{"missing image", "registry.example.test/team/webhook:missing", "missing", false},
		{"image in use", "registry.example.test/team/webhook:used", "in-use", true},
		{"storage error", "registry.example.test/team/webhook:error", "error", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fakeTools(t)
			script := `#!/bin/sh
set -eu
printf 'podman %s\n' "$*" >> "$WORKFLOW_TEST_DIR/calls"
test "$#" -eq 4
test "$1 $2 $3" = 'image rm --ignore'
case "$WORKFLOW_IMAGE_STATE" in
 in-use) echo 'image is in use by a container' >&2; exit 2;;
 error) echo 'storage unavailable' >&2; exit 125;;
 missing) exit 0;;
 present) rm -f "$WORKFLOW_TEST_DIR/selected-image";;
esac
`
			if err := os.WriteFile(filepath.Join(c.dir, "podman"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			c.env = append(c.env, "WORKFLOW_IMAGE_STATE="+tt.state)
			for _, name := range []string{"selected-image", "unrelated-image"} {
				if err := os.WriteFile(filepath.Join(c.dir, name), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"image-clean"}
			wantImage := tt.image
			if tt.image != "" {
				args = append(args, "IMG="+tt.image)
			} else {
				wantImage = "quay.io/pladd/token-lifetime-webhook:latest"
			}
			out, err := c.run(args...)
			if (err != nil) != tt.wantError {
				t.Fatalf("unexpected cleanup result %v\n%s", err, out)
			}
			if got := c.read(t, "calls"); got != "podman image rm --ignore "+wantImage+"\n" {
				t.Fatalf("unexpected cleanup commands: %s", got)
			}
			if _, err = os.Stat(filepath.Join(c.dir, "unrelated-image")); err != nil {
				t.Fatal("unrelated image removed")
			}
			if tt.state == "present" {
				if _, err = os.Stat(filepath.Join(c.dir, "selected-image")); !os.IsNotExist(err) {
					t.Fatal("selected image was not removed")
				}
				if out, err = c.run(args...); err != nil {
					t.Fatalf("repeated cleanup failed: %v\n%s", err, out)
				}
			} else if tt.wantError {
				if _, err = os.Stat(filepath.Join(c.dir, "selected-image")); err != nil {
					t.Fatal("in-use/unavailable image forcibly removed")
				}
			}
			if strings.Contains(string(out), "prune") {
				t.Fatal("cleanup invoked global pruning")
			}
		})
	}
}

func TestCleanOnlyRemovesBinaryArtifacts(t *testing.T) {
	c := fakeTools(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bin/webhook", "keep.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("make", "-f", filepath.Join(c.root, "Makefile"), "clean")
	command.Dir = dir
	command.Env = c.env
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("clean: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin")); !os.IsNotExist(err) {
		t.Fatal("bin directory remains")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal("unrelated file removed")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("clean invoked a container or cluster tool")
	}
}
