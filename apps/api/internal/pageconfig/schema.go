package pageconfig

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// SchemaVersion is the config document format this server accepts.
const SchemaVersion = 1

// MaxBytes bounds a stored document.
const MaxBytes = 64 * 1024

// The rules mirror packages/config-schema/src/validate.ts. Both run the cases in
// packages/config-schema/testdata/cases.json, so a change to one that is not made to the other fails a test.
var variants = map[string][]string{
	"header":     {"classic", "centered", "minimal"},
	"hero":       {"banner", "split", "plain"},
	"footer":     {"columns", "simple"},
	"balance":    {"card", "compact"},
	"passbook":   {"list", "table"},
	"buy":        {"stacked", "split"},
	"sip":        {"card", "plain"},
	"withdrawal": {"steps", "plain"},
}

var (
	metals      = []string{"gold", "silver"}
	payoutTypes = []string{"cash", "coin", "ornament_rebate"}
	colour      = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	safeHref    = regexp.MustCompile(`(?i)^(https?:|mailto:|tel:)`)
	safeMedia   = regexp.MustCompile(`(?i)^https?:`)
)

// ValidationError lists everything wrong with a document.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string { return "invalid config: " + strings.Join(e.Problems, "; ") }

type checker struct{ problems []string }

func (c *checker) fail(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

// Validate checks a config document against the current schema.
func Validate(raw []byte) error {
	if len(raw) > MaxBytes {
		return &ValidationError{[]string{fmt.Sprintf("config is larger than %d bytes", MaxBytes)}}
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return &ValidationError{[]string{"config must be an object"}}
	}
	c := &checker{}
	if v, ok := doc["schemaVersion"].(float64); !ok || v != SchemaVersion {
		c.fail("schemaVersion must be %d", SchemaVersion)
	}
	c.theme(doc["theme"])
	c.pages(doc["pages"])
	if len(c.problems) > 0 {
		return &ValidationError{c.problems}
	}
	return nil
}

func (c *checker) theme(v any) {
	theme, ok := v.(map[string]any)
	if !ok {
		c.fail("theme must be an object")
		return
	}
	for _, k := range []string{"primaryColor", "backgroundColor", "textColor"} {
		if s, ok := theme[k].(string); !ok || !colour.MatchString(s) {
			c.fail("theme.%s must be a #rrggbb color", k)
		}
	}
}

func (c *checker) pages(v any) {
	pages, ok := v.(map[string]any)
	if !ok {
		c.fail("pages must be an object")
		return
	}
	if _, ok := pages["home"]; !ok {
		c.fail("pages.home is required")
	}
	names := make([]string, 0, len(pages))
	for name := range pages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		page, _ := pages[name].(map[string]any)
		sections, ok := page["sections"].([]any)
		if !ok {
			c.fail("pages.%s.sections must be an array", name)
			continue
		}
		for i, s := range sections {
			c.section(s, fmt.Sprintf("pages.%s.sections[%d]", name, i))
		}
		if hidden, ok := page["hidden"]; ok {
			c.hidden(hidden, fmt.Sprintf("pages.%s.hidden", name))
		}
	}
}

// hidden checks the sections the owner hid like shown ones, so showing one again cannot make the config invalid.
func (c *checker) hidden(v any, path string) {
	list, ok := v.([]any)
	if !ok {
		c.fail("%s must be an array", path)
		return
	}
	for i, item := range list {
		entry, _ := item.(map[string]any)
		if at, ok := entry["at"].(float64); !ok || at < 0 || at != math.Trunc(at) {
			c.fail("%s[%d] needs a place (at) and a section", path, i)
			continue
		}
		c.section(entry["section"], fmt.Sprintf("%s[%d].section", path, i))
	}
}

func (c *checker) section(v any, path string) {
	s, ok := v.(map[string]any)
	if !ok {
		c.fail("%s must be an object", path)
		return
	}
	kind, _ := s["type"].(string)
	allowed, known := variants[kind]
	if !known {
		c.fail("%s.type is unknown", path)
		return
	}
	if variant, ok := s["variant"].(string); !ok || !slices.Contains(allowed, variant) {
		c.fail("%s.variant must be one of %s", path, strings.Join(allowed, ", "))
	}
	props, ok := s["props"].(map[string]any)
	if !ok {
		c.fail("%s.props must be an object", path)
		return
	}
	path += ".props"
	switch kind {
	case "header":
		c.required(props, "brandName", path)
		c.media(props, "logoUrl", path)
		c.links(props["links"], path+".links")
	case "hero":
		c.required(props, "titleKey", path)
		c.media(props, "imageUrl", path)
		if cta, ok := props["cta"]; ok {
			c.links([]any{cta}, path+".cta")
		}
	case "footer":
		c.required(props, "noteKey", path)
		c.links(props["links"], path+".links")
	default: // customer screens
		c.required(props, "titleKey", path)
		if kind == "buy" || kind == "sip" || kind == "withdrawal" {
			c.enumList(props["metals"], metals, path+".metals")
		}
		if kind == "withdrawal" {
			c.enumList(props["payoutTypes"], payoutTypes, path+".payoutTypes")
		}
	}
}

func (c *checker) required(props map[string]any, key, path string) {
	if s, ok := props[key].(string); !ok || s == "" {
		c.fail("%s.%s is required", path, key)
	}
}

// leavesSite is true for a value a browser could read as naming another host from what looks like a site path: "//" or
// "/\\". Tabs and line breaks are refused too, because URL parsing removes them ("/\t/" becomes "//").
func leavesSite(v string) bool {
	return strings.HasPrefix(v, "//") || strings.HasPrefix(v, `/\`) || strings.ContainsAny(v, "\t\n\r")
}

func (c *checker) media(props map[string]any, key, path string) {
	v, present := props[key]
	if !present {
		return
	}
	s, ok := v.(string)
	s = strings.TrimSpace(s)
	if !ok || leavesSite(s) || !(strings.HasPrefix(s, "/") || safeMedia.MatchString(s)) {
		c.fail("%s.%s must be a site path or http(s) url", path, key)
	}
}

func (c *checker) links(v any, path string) {
	links, ok := v.([]any)
	if !ok {
		c.fail("%s must be an array", path)
		return
	}
	for i, l := range links {
		link, _ := l.(map[string]any)
		_, okLabel := link["labelKey"].(string)
		href, okHref := link["href"].(string)
		if !okLabel || !okHref {
			c.fail("%s[%d] needs labelKey and href", path, i)
			continue
		}
		h := strings.TrimSpace(href)
		if leavesSite(h) || !(strings.HasPrefix(h, "/") || strings.HasPrefix(h, "#") || safeHref.MatchString(h)) {
			c.fail("%s[%d].href is not allowed", path, i)
		}
	}
}

func (c *checker) enumList(v any, allowed []string, path string) {
	list, ok := v.([]any)
	ok = ok && len(list) > 0
	for _, item := range list {
		s, isString := item.(string)
		ok = ok && isString && slices.Contains(allowed, s)
	}
	if !ok {
		c.fail("%s must be a non-empty list of %s", path, strings.Join(allowed, ", "))
	}
}
