package vendorapp

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The service contract is services/vendor/openapi.yaml. Every route must be in it and every path in it must be a route.
func TestOpenAPIListsEveryRoute(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	var path string
	pathRe, methodRe := regexp.MustCompile(`^  (/\S*):\s*$`), regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
	inPaths := false
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if line == "paths:" {
			inPaths = true
			continue
		}
		if inPaths && line != "" && line[0] != ' ' {
			break
		}
		if m := pathRe.FindStringSubmatch(line); m != nil {
			path = m[1]
		} else if m := methodRe.FindStringSubmatch(line); m != nil && inPaths {
			documented[strings.ToUpper(m[1])+" "+path] = true
		}
	}
	// The real route table, with Fiber's :name parameters written the way the spec writes them.
	app := NewApp(&API{}, &Operator{}, nil)
	routes := map[string]bool{}
	colon := regexp.MustCompile(`:(\w+)`)
	for _, r := range app.GetRoutes(true) {
		if r.Method == "HEAD" || r.Method == "OPTIONS" {
			continue // Fiber answers these for every GET route
		}
		routes[r.Method+" "+colon.ReplaceAllString(strings.TrimSuffix(r.Path, "/"), "{$1}")] = true
	}
	var missing, extra []string
	for r := range routes {
		if !documented[r] {
			missing = append(missing, r)
		}
	}
	for d := range documented {
		if !routes[d] {
			extra = append(extra, d)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(routes) < 10 || len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("routes %d; not in the spec: %v; in the spec without a route: %v", len(routes), missing, extra)
	}
}

type specOp struct{ hasRequestBody, has400 bool }

// specOperations scans openapi.yaml for each operation and whether it has a request body and a 400 response.
func specOperations(t *testing.T) map[string]specOp {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]specOp{}
	pathRe, methodRe := regexp.MustCompile(`^  (/\S*):\s*$`), regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
	var path, cur string
	inPaths := false
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if line == "paths:" {
			inPaths = true
			continue
		}
		if inPaths && line != "" && line[0] != ' ' {
			break
		}
		if m := pathRe.FindStringSubmatch(line); m != nil {
			path, cur = m[1], ""
		} else if m := methodRe.FindStringSubmatch(line); m != nil && inPaths {
			cur = strings.ToUpper(m[1]) + " " + path
			out[cur] = specOp{}
		} else if cur != "" {
			op := out[cur]
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "requestBody:":
				op.hasRequestBody = true
			case strings.HasPrefix(trimmed, `"400":`):
				op.has400 = true
			}
			out[cur] = op
		}
	}
	return out
}
