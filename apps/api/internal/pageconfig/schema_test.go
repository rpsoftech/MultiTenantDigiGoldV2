package pageconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The same file is run by packages/config-schema, so both sides agree on what a valid config is.
func TestSharedCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "packages", "config-schema", "testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string          `json:"name"`
		Valid  bool            `json:"valid"`
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if err := Validate(c.Config); (err == nil) != c.Valid {
				t.Fatalf("valid = %v, want %v (%v)", err == nil, c.Valid, err)
			}
		})
	}
}

func TestDefaultConfig(t *testing.T) {
	name := `Ravi "Gold" \ Sons </script>`
	raw := DefaultConfig(name)
	if err := Validate(raw); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pages map[string]struct {
			Sections []struct {
				Props struct {
					BrandName string `json:"brandName"`
				} `json:"props"`
			} `json:"sections"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, page := range []string{"home", "vault", "buy", "sip", "withdraw"} {
		if got := doc.Pages[page].Sections[0].Props.BrandName; got != name {
			t.Fatalf("%s brand = %q", page, got)
		}
	}
	if err := Validate(DefaultConfig("  ")); err != nil {
		t.Fatalf("a tenant with a blank name still gets a valid default: %v", err)
	}
}

// Names every object has in the browser are unknown here too.
func TestObjectPropertyNamesAreUnknown(t *testing.T) {
	const doc = `{"schemaVersion":1,"theme":{"primaryColor":"#000000","backgroundColor":"#ffffff","textColor":"#222222"},"pages":{"home":{"sections":[{"type":"%s","variant":"%s","props":{"noteKey":"n","links":[]}}]}}}`
	for _, name := range []string{"toString", "constructor", "__proto__", "hasOwnProperty"} {
		for _, c := range []struct{ kind, variant, want string }{
			{name, "x", "pages.home.sections[0].type is unknown"},
			{"footer", name, "pages.home.sections[0].variant must be one of columns, simple"},
		} {
			err := Validate(fmt.Appendf(nil, doc, c.kind, c.variant))
			var invalid *ValidationError
			if !errors.As(err, &invalid) || !slices.Equal(invalid.Problems, []string{c.want}) {
				t.Fatalf("type %s variant %s: %v", c.kind, c.variant, err)
			}
		}
	}
}

func TestTooLarge(t *testing.T) {
	err := Validate([]byte(`{"x":"` + strings.Repeat("a", MaxBytes) + `"}`))
	var invalid *ValidationError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "larger than") {
		t.Fatal(err)
	}
}
