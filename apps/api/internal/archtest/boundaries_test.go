package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/"

func internalDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..")
}

func repoRoot() string { return filepath.Join(internalDir(), "..", "..", "..") }

func isModule(name string) bool {
	for _, m := range Modules {
		if m == name {
			return true
		}
	}
	return false
}

// goFiles lists the non test Go files of a module, subpackages included. Generated sqlc packages (a directory
// ending in "db" under the module) are the module's own and are scanned too: they only name their own tables.
func goFiles(t *testing.T, module string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(internalDir(), module), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// importViolations returns "from -> to (file)" for every import of another module's sqlc package.
func importViolations(t *testing.T, root string, modules []string) []ImportException {
	t.Helper()
	var found []ImportException
	seen := map[ImportException]bool{}
	for _, from := range modules {
		files := goFilesIn(t, filepath.Join(root, from))
		for _, f := range files {
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			for _, imp := range af.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				rest, ok := strings.CutPrefix(path, modulePath)
				if !ok {
					continue
				}
				to, _, _ := strings.Cut(rest, "/")
				if to == from || !isIn(modules, to) {
					continue
				}
				if !strings.HasSuffix(rest, "db") || !strings.Contains(rest, "/") {
					continue // only the generated query packages are private
				}
				v := ImportException{From: from, To: to}
				if !seen[v] {
					seen[v] = true
					found = append(found, v)
				}
			}
		}
	}
	return found
}

func isIn(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func goFilesIn(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var sqlRef = regexp.MustCompile(`(?i)\b(?:from|join|into|update|table)\s+(?:only\s+)?(?:public\.)?([a-z_][a-z0-9_]*)`)

// tablesIn returns the known tables a piece of SQL names.
func tablesIn(sql string, known map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, m := range sqlRef.FindAllStringSubmatch(sql, -1) {
		if _, ok := known[m[1]]; ok {
			out[m[1]] = true
		}
	}
	return out
}

// tableViolations returns every (module, table) pair where the module names a table another module owns, in a
// .sql query file or in a string literal of a Go file.
func tableViolations(t *testing.T, root string, modules []string, owner map[string]string) []TableException {
	t.Helper()
	var found []TableException
	seen := map[TableException]bool{}
	add := func(from string, tables map[string]bool) {
		for tbl := range tables {
			if owner[tbl] == from {
				continue
			}
			v := TableException{From: from, Table: tbl}
			if !seen[v] {
				seen[v] = true
				found = append(found, v)
			}
		}
	}
	for _, from := range modules {
		dir := filepath.Join(root, from)
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			switch {
			case strings.HasSuffix(p, ".sql") && strings.Contains(filepath.ToSlash(p), "/queries/"):
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				add(from, tablesIn(string(b), owner))
			case strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && !isGenerated(p):
				af, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
				if err != nil {
					return err
				}
				ast.Inspect(af, func(n ast.Node) bool {
					if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, _ := strconv.Unquote(lit.Value)
						add(from, tablesIn(s, owner))
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

// isGenerated skips sqlc output: it only repeats the .sql files, which are scanned themselves.
func isGenerated(p string) bool {
	b, err := os.ReadFile(p)
	return err == nil && strings.Contains(string(b[:min(len(b), 200)]), "Code generated")
}

func sorted[T any](in []T, key func(T) string) []T {
	out := append([]T(nil), in...)
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

func TestNoCrossModuleSQLCImports(t *testing.T) {
	allowed := map[ImportException]bool{}
	for _, e := range ImportExceptions {
		if e.Why == "" {
			t.Errorf("exception %s -> %s has no reason", e.From, e.To)
		}
		allowed[ImportException{From: e.From, To: e.To}] = true
	}
	used := map[ImportException]bool{}
	for _, v := range importViolations(t, internalDir(), Modules) {
		if allowed[v] {
			used[v] = true
			continue
		}
		t.Errorf("module %q imports the sqlc package of module %q: call %s through a small interface instead (docs/architecture.md)", v.From, v.To, v.To)
	}
	for _, e := range ImportExceptions {
		if !used[ImportException{From: e.From, To: e.To}] {
			t.Errorf("exception %s -> %s is not needed any more: remove it from ImportExceptions", e.From, e.To)
		}
	}
}

func TestNoCrossModuleTableAccess(t *testing.T) {
	allowed := map[TableException]bool{}
	for _, e := range TableExceptions {
		if e.Why == "" {
			t.Errorf("exception %s -> %s has no reason", e.From, e.Table)
		}
		allowed[TableException{From: e.From, Table: e.Table}] = true
	}
	used := map[TableException]bool{}
	for _, v := range tableViolations(t, internalDir(), Modules, TableOwner) {
		if allowed[v] {
			used[v] = true
			continue
		}
		t.Errorf("module %q touches table %q owned by %q: go through %s's interface or an event instead (docs/architecture.md)", v.From, v.Table, TableOwner[v.Table], TableOwner[v.Table])
	}
	for _, e := range TableExceptions {
		if !used[TableException{From: e.From, Table: e.Table}] {
			t.Errorf("exception %s -> %s is not needed any more: remove it from TableExceptions", e.From, e.Table)
		}
	}
}

// Every table a migration creates has an owner, and every module in the list exists on disk and the other way
// round: a new module directory must be added to Modules or it is not checked.
func TestEveryTableAndModuleIsDeclared(t *testing.T) {
	create := regexp.MustCompile(`(?i)create\s+table\s+(?:if\s+not\s+exists\s+)?(?:public\.)?([a-z_][a-z0-9_]*)`)
	files, _ := filepath.Glob(filepath.Join(repoRoot(), "db", "migrations", "*.sql"))
	if len(files) == 0 {
		t.Fatal("no migrations found")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range create.FindAllStringSubmatch(string(b), -1) {
			if _, ok := TableOwner[m[1]]; !ok {
				t.Errorf("%s creates table %q, which has no owner in archtest.TableOwner", filepath.Base(f), m[1])
			}
		}
	}
	for tbl, o := range TableOwner {
		if o != "future" && o != "vendor" && !isModule(o) {
			t.Errorf("table %q is owned by unknown module %q", tbl, o)
		}
	}

	// A directory with sqlc queries is a module that owns data.
	entries, err := os.ReadDir(internalDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(internalDir(), e.Name(), "queries")); err == nil {
			if !isModule(e.Name()) && e.Name() != "db" {
				t.Errorf("internal/%s has sqlc queries but is not in archtest.Modules", e.Name())
			}
		}
	}
	for _, m := range Modules {
		if _, err := os.Stat(filepath.Join(internalDir(), m)); err != nil {
			t.Errorf("module %q listed in archtest.Modules has no directory: %v", m, err)
		}
	}
}

// The checker itself: it must flag a forbidden import and a forbidden table. Run on a throwaway tree so the
// rules are proven to fail, not only to pass.
func TestCheckerFindsViolations(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("alpha/a.go", fmt.Sprintf("package alpha\n\nimport _ %q\n\nconst q = `SELECT 1 FROM beta_things JOIN alpha_things ON true`\n", modulePath+"beta/betadb"))
	write("alpha/queries/Q.sql", "-- name: Q :one\nUPDATE beta_things SET x = 1;\n")
	write("beta/betadb/db.go", "package betadb\n")
	write("beta/b.go", "package beta\n\nimport _ \""+modulePath+"alpha\"\n")
	owner := map[string]string{"alpha_things": "alpha", "beta_things": "beta"}
	mods := []string{"alpha", "beta"}

	imps := importViolations(t, root, mods)
	if len(imps) != 1 || imps[0].From != "alpha" || imps[0].To != "beta" {
		t.Fatalf("imports: %+v", imps)
	}
	tbls := tableViolations(t, root, mods, owner)
	if len(tbls) != 1 || tbls[0].From != "alpha" || tbls[0].Table != "beta_things" {
		t.Fatalf("tables: %+v", tbls)
	}
}

var tickerUse = regexp.MustCompile(`\btime\.(NewTicker|Tick|AfterFunc|NewTimer)\(`)

// A periodic job lives in a registered file, is listed in docs/architecture.md as run by the worker, and nothing the
// API starts uses a ticker.
func TestPeriodicJobsAreRegisteredDocumentedAndRunByTheWorker(t *testing.T) {
	found := map[string]bool{}
	err := filepath.WalkDir(internalDir(), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if tickerUse.Match(b) {
			rel, _ := filepath.Rel(internalDir(), p)
			found[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for f := range found {
		// Sleeping helpers in the notify adapters and the like are not jobs; only registered files are.
		if _, ok := PeriodicJobs[f]; !ok && !strings.HasPrefix(f, "notify/") && !strings.HasPrefix(f, "archtest/") {
			t.Errorf("%s starts a timer or ticker: if it is a periodic job, register it in archtest.PeriodicJobs, run it from cmd/worker and list it in docs/architecture.md", f)
		}
	}
	for f := range PeriodicJobs {
		if !found[f] {
			t.Errorf("archtest.PeriodicJobs lists %s, which starts no timer any more", f)
		}
	}

	doc, err := os.ReadFile(filepath.Join(repoRoot(), "docs", "architecture.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, jobs := range PeriodicJobs {
		for _, job := range jobs {
			ok := false
			for _, line := range strings.Split(string(doc), "\n") {
				if strings.Contains(line, "`"+job+"`") && strings.Contains(line, "worker") && !strings.Contains(line, "| API |") {
					ok = true
				}
			}
			if !ok {
				t.Errorf("docs/architecture.md must list job %s with the worker as its binary", job)
			}
		}
	}

	// cmd/api starts no job and no consumer.
	files, _ := filepath.Glob(filepath.Join(repoRoot(), "apps", "api", "cmd", "api", "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, bad := range []string{"Consumer", ".Tick(", "sip.", "time.NewTicker"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s mentions %q: consumers and jobs run in cmd/worker", filepath.Base(f), bad)
			}
		}
	}
}
