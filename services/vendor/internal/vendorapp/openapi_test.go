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
	// Spec path parameters are named like the router's.
	routes := map[string]bool{}
	for _, r := range (&API{}).Routes() {
		routes[r.Pattern] = true
	}
	for _, r := range (&Operator{}).Routes() {
		routes[r.Pattern] = true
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
