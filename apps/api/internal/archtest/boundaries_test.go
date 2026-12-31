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

// sqlWords marks a string as SQL. Inside one, every known table name counts as used, wherever it stands: after FROM
// or JOIN, in a comma list, after TRUNCATE or LOCK, or in double quotes.
var sqlWords = regexp.MustCompile(`(?i)\b(select|insert\s+into|update|delete\s+from|truncate|lock\s+table|from|join)\b`)

// sqlComment removes -- comments: they talk about tables without touching them.
var sqlComment = regexp.MustCompile(`--[^\n]*`)

var identifier = regexp.MustCompile(`[a-z_][a-z0-9_]*`)

// qualified matches a schema-qualified name (changelog.entries). Tables outside public are known by that name.
var qualified = regexp.MustCompile(`[a-z_][a-z0-9_]*\.[a-z_][a-z0-9_]*`)

// tablesIn returns the known tables a piece of SQL names.
func tablesIn(sql string, known map[string]string) map[string]bool {
	out := map[string]bool{}
	if !sqlWords.MatchString(sql) {
		return out
	}
	lower := strings.ToLower(sql)
	for _, id := range identifier.FindAllString(lower, -1) {
		if _, ok := known[id]; ok {
			out[id] = true
		}
	}
	for _, id := range qualified.FindAllString(lower, -1) {
		if _, ok := known[id]; ok {
			out[id] = true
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
				add(from, tablesIn(sqlComment.ReplaceAllString(string(b), ""), owner))
			case strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && !isGenerated(p):
				af, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
				if err != nil {
					return err
				}
				ast.Inspect(af, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.BinaryExpr:
						// "SELECT ... " + "FROM t": the pieces are one statement.
						if x.Op == token.ADD {
							if s, ok := constString(x); ok {
								add(from, tablesIn(s, owner))
								return false
							}
						}
					case *ast.BasicLit:
						if x.Kind == token.STRING {
							s, _ := strconv.Unquote(x.Value)
							add(from, tablesIn(s, owner))
						}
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

// constString joins the string literals of a concatenation. ok is false when a part is not a literal.
func constString(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, ok1 := constString(x.X)
		r, ok2 := constString(x.Y)
		return l + r, ok1 && ok2
	case *ast.ParenExpr:
		return constString(x.X)
	}
	return "", false
}

// isGenerated skips sqlc output: it only repeats the .sql files, which are scanned themselves.
func isGenerated(p string) bool {
	b, err := os.ReadFile(p)
	return err == nil && strings.Contains(string(b[:min(len(b), 200)]), "Code generated")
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
	// A table outside public is named with its schema (changelog.entries). A name built at run time inside a function
	// (changelog.%I) is not a table of the migration and does not match.
	create := regexp.MustCompile(`(?i)create\s+table\s+(?:if\s+not\s+exists\s+)?(?:([a-z_][a-z0-9_]*)\.)?([a-z_][a-z0-9_]*)[\s(]`)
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
			name := strings.ToLower(m[2])
			if schema := strings.ToLower(m[1]); schema != "" && schema != "public" {
				name = schema + "." + name
			}
			if _, ok := TableOwner[name]; !ok {
				t.Errorf("%s creates table %q, which has no owner in archtest.TableOwner", filepath.Base(f), name)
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
	// Comma joins, double quoted names, TRUNCATE and a statement split over a concatenation are all caught.
	write("alpha/d.go", strings.Join([]string{
		"package alpha",
		"",
		"const a = `SELECT * FROM alpha_things a, \"beta_two\" b`",
		"const b = \"TRUNCATE \" + \"beta_three\"",
		"const c = \"UPDATE \" +",
		"\t\"beta_four SET x = 1\"",
		"",
	}, "\n"))
	write("alpha/queries/Comment.sql", "-- name: C :one\n-- talks about beta_five from afar\nSELECT 1;\n")
	owner := map[string]string{"alpha_things": "alpha", "beta_things": "beta", "beta_two": "beta", "beta_three": "beta",
		"beta_four": "beta", "beta_five": "beta"}
	mods := []string{"alpha", "beta"}

	imps := importViolations(t, root, mods)
	if len(imps) != 1 || imps[0].From != "alpha" || imps[0].To != "beta" {
		t.Fatalf("imports: %+v", imps)
	}
	got := map[string]bool{}
	for _, v := range tableViolations(t, root, mods, owner) {
		if v.From != "alpha" {
			t.Errorf("unexpected violation %+v", v)
		}
		got[v.Table] = true
	}
	for _, want := range []string{"beta_things", "beta_two", "beta_three", "beta_four"} {
		if !got[want] {
			t.Errorf("table %s not caught: %v", want, got)
		}
	}
	if got["beta_five"] {
		t.Error("a SQL comment counted as a table access")
	}
}

var tickerUse = regexp.MustCompile(`\btime\.(NewTicker|Tick|After|AfterFunc|NewTimer)\(`)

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

	// The API starts no job and no consumer: nothing in cmd/api, internal/server or the API half of wiring uses a timer,
	// a Consumer or the SIP service, and cmd/worker builds and serves the worker.
	apiFiles, _ := filepath.Glob(filepath.Join(repoRoot(), "apps", "api", "cmd", "api", "*.go"))
	apiFiles = append(apiFiles, filepath.Join(internalDir(), "server", "server.go"))
	for _, f := range apiFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if tickerUse.MatchString(src) || strings.Contains(src, "events.Consumer") || strings.Contains(src, "NewWorker") ||
			strings.Contains(src, "/internal/sip\"") {
			t.Errorf("%s starts a job or a consumer: they run in cmd/worker", filepath.Base(f))
		}
	}
	worker, err := os.ReadFile(filepath.Join(repoRoot(), "apps", "api", "cmd", "worker", "main.go"))
	if err != nil || !strings.Contains(string(worker), "NewWorker") || !strings.Contains(string(worker), ".Serve(") {
		t.Errorf("cmd/worker must build the worker and serve it (%v)", err)
	}
	// Serve starts each registered job.
	serve, err := os.ReadFile(filepath.Join(internalDir(), "wiring", "worker.go"))
	if err != nil {
		t.Fatal(err)
	}
	for job, call := range map[string]string{
		"events.consume":       "Consumer.Run(",
		"sip.scheduler":        "SIP.Run(",
		"changelog.partitions": "Partitions.Run(",
		"changelog.ship":       "Shipper.Run(",
	} {
		if !strings.Contains(string(serve), call) {
			t.Errorf("wiring/worker.go does not start %s (%s)", job, call)
		}
	}
}
