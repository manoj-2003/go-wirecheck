package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDiffAgainstGitBase commits one version of a module in a subdirectory
// of a repo, edits the working tree, and runs "wirecheck diff" against HEAD.
func TestDiffAgainstGitBase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	mod := filepath.Join(repo, "service")
	writeFile(t, filepath.Join(mod, "go.mod"), "module example.com/service\n\ngo 1.22\n")
	writeFile(t, filepath.Join(mod, "api", "user.go"),
		"package api\n\ntype User struct {\n\tID    int    `json:\"id\"`\n\tEmail string `json:\"email\"`\n}\n")
	gitCmd(t, repo, "init", "-q")
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-q", "-m", "v1")

	writeFile(t, filepath.Join(mod, "api", "user.go"),
		"package api\n\ntype User struct {\n\tID string `json:\"id\"`\n}\n")

	var stdout, stderr bytes.Buffer
	code := run([]string{"diff", "-dir", mod, "./api"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, &stdout, &stderr)
	}
	for _, want := range []string{"api.User.email", "field-removed", "api.User.id", "type-changed", "2 breaking"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output missing %q:\n%s", want, &stdout)
		}
	}

	stdout.Reset()
	if code := run([]string{"diff", "-dir", mod, "-fail-on", "never", "-format", "json", "./api"}, &stdout, &stderr); code != 0 {
		t.Fatalf("-fail-on never: exit code = %d\n%s", code, &stderr)
	}
	if !strings.Contains(stdout.String(), `"rule": "field-removed"`) {
		t.Errorf("json output:\n%s", &stdout)
	}
}

func TestDiffOldDirNoChanges(t *testing.T) {
	src := "package api\n\ntype User struct{ ID int }\n"
	dirs := [2]string{t.TempDir(), t.TempDir()}
	for _, d := range dirs {
		writeFile(t, filepath.Join(d, "go.mod"), "module example.com/api\n\ngo 1.22\n")
		writeFile(t, filepath.Join(d, "api.go"), src)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"diff", "-old", dirs[0], "-dir", dirs[1]}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d\n%s", code, &stderr)
	}
	if !strings.Contains(stdout.String(), "No JSON wire changes") {
		t.Errorf("output:\n%s", &stdout)
	}
}

func TestColor(t *testing.T) {
	dirs := [2]string{t.TempDir(), t.TempDir()}
	for i, field := range []string{"ID int", "ID string"} {
		writeFile(t, filepath.Join(dirs[i], "go.mod"), "module example.com/api\n\ngo 1.22\n")
		writeFile(t, filepath.Join(dirs[i], "api.go"), "package api\n\ntype User struct{ "+field+" }\n")
	}
	for _, tc := range []struct {
		mode      string
		wantColor bool
	}{
		{"always", true},
		{"never", false},
		{"auto", false}, // a bytes.Buffer is not a terminal
	} {
		var stdout, stderr bytes.Buffer
		run([]string{"diff", "-old", dirs[0], "-dir", dirs[1], "-color", tc.mode}, &stdout, &stderr)
		out := stdout.String()
		if got := strings.Contains(out, "\x1b["); got != tc.wantColor {
			t.Errorf("-color %s: colored = %v, want %v\n%q", tc.mode, got, tc.wantColor, out)
		}
		if tc.wantColor && !strings.Contains(out, "\x1b[1;31mBREAKING") {
			t.Errorf("-color always: BREAKING not red:\n%q", out)
		}
	}
}

func TestBadArgs(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"nope"},
		{"diff", "-format", "xml"},
		{"diff", "-fail-on", "sometimes"},
		{"diff", "-color", "rainbow"},
		{"diff", "-base", "no-such-ref", "-dir", t.TempDir()},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}
