// Package sqlccheck tests scripts/sqlc.sh --check, the drift guard CI and contributors both run.
package sqlccheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const stubSqlc = `#!/bin/sh
# Stands in for sqlc. "generate" runs whatever $FAKE_GENERATE says, inside apps/api.
case "$1" in
  version) echo v1.30.0 ;;
  generate) sh -c "$FAKE_GENERATE" ;;
esac
`

// fixture is a throwaway git repository with the real script, a one line sqlc.yaml and one committed generated file.
type fixture struct {
	dir, path, bash string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	bash := findBash(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "scripts", "sqlc.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(rel, body string, mode os.FileMode) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(body, "\r\n", "\n")), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/sqlc.sh", string(script), 0o755)
	write("apps/api/sqlc.yaml", "version: \"2\"\nsql:\n  - gen:\n      go:\n        out: internal/x/xdb\n", 0o644)
	write("apps/api/internal/x/xdb/q.sql.go", "package xdb\n", 0o644)
	write("bin/sqlc", stubSqlc, 0o755)
	git := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.email", "t@example.test")
	git("config", "user.name", "t")
	git("config", "core.autocrlf", "false")
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	return fixture{bash: bash, dir: dir, path: filepath.Join(dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")}
}

// check runs the script with the fake generator and returns its combined output and whether it succeeded.
func (f fixture) check(t *testing.T, generate string) (string, bool) {
	t.Helper()
	c := exec.Command(f.bash, "scripts/sqlc.sh", "--check")
	c.Dir = f.dir
	c.Env = append(envWithout("PATH"), "PATH="+f.path, "FAKE_GENERATE="+generate)
	out, err := c.CombinedOutput()
	return string(out), err == nil
}

func TestCheckPassesOnCleanTree(t *testing.T) {
	f := newFixture(t)
	if out, ok := f.check(t, "true"); !ok {
		t.Fatalf("clean tree must pass:\n%s", out)
	}
}

func TestCheckFailsWhenAGeneratedFileChanges(t *testing.T) {
	f := newFixture(t)
	out, ok := f.check(t, "echo '// stale' >> internal/x/xdb/q.sql.go")
	if ok {
		t.Fatal("a changed generated file must fail the check")
	}
	if !strings.Contains(out, "npm run sqlc") || !strings.Contains(out, "commit") || !strings.Contains(out, "q.sql.go") {
		t.Fatalf("message must name the file and say to run the generator and commit:\n%s", out)
	}
}

func TestCheckFailsWhenAFileIsDeleted(t *testing.T) {
	f := newFixture(t)
	out, ok := f.check(t, "rm internal/x/xdb/q.sql.go")
	if ok {
		t.Fatal("a generated file that disappears must fail the check")
	}
	// Failing is not enough: it must fail because of the deletion, not because the script broke.
	if !strings.Contains(out, "out of date") || !strings.Contains(out, "q.sql.go") {
		t.Fatalf("message must say the code is out of date and name the missing file:\n%s", out)
	}
}

func TestCheckFailsOnNewUntrackedFile(t *testing.T) {
	f := newFixture(t)
	out, ok := f.check(t, "echo 'package xdb' > internal/x/xdb/new.sql.go")
	if ok {
		t.Fatal("a new untracked generated file must fail the check")
	}
	if !strings.Contains(out, "new.sql.go") {
		t.Fatalf("message must name the new file:\n%s", out)
	}
}

func TestCheckIgnoresChangesOutsideGeneratedDirs(t *testing.T) {
	f := newFixture(t)
	if out, ok := f.check(t, "echo x > ../../unrelated.txt"); !ok {
		t.Fatalf("a file outside the generated directories is not drift:\n%s", out)
	}
}

// envWithout returns os.Environ() minus one variable, matched case-insensitively: Windows spells it "Path".
func envWithout(name string) []string {
	var out []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.EqualFold(k, name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// findBash returns a bash that understands the host PATH. On Windows exec.LookPath("bash") can find
// System32ash.exe, the WSL launcher, which ignores the Windows PATH, so prefer Git for Windows and skip
// with a clear message when only WSL is present.
func findBash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		p, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash not found")
		}
		return p
	}
	var candidates []string
	for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles(x86)")} {
		if root != "" {
			candidates = append(candidates, filepath.Join(root, "Git", "bin", "bash.exe"))
		}
	}
	if p, err := exec.LookPath("bash"); err == nil && !isWSLBash(p) {
		candidates = append([]string{p}, candidates...)
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	t.Skip("only WSL bash (System32\bash.exe) or no bash found: install Git for Windows to run this test")
	return ""
}

func isWSLBash(p string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(p)), "/windows/system32/")
}
