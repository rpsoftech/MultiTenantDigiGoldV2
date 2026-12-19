package sqlq

import (
	"testing"
	"testing/fstest"
)

func TestParse(t *testing.T) {
	name, sql, err := Parse("-- name: Get :one\r\nSELECT 1;\r\n")
	if err != nil || name != "Get" || sql != "SELECT 1" {
		t.Fatalf("got %q %q %v", name, sql, err)
	}
	for _, bad := range []string{"", "SELECT 1", "-- name: X\nSELECT 1", "-- name: X :one\n  ;", "-- name: X :one"} {
		if _, _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) should fail", bad)
		}
	}
}

func TestLoad(t *testing.T) {
	fsys := fstest.MapFS{
		"q/a.sql": {Data: []byte("-- name: A :one\nSELECT 1;")},
		"q/b.sql": {Data: []byte("-- name: B :exec\nSELECT 2;")},
	}
	s := Load(fsys, "q")
	if s.Q("A") != "SELECT 1" || s.Q("B") != "SELECT 2" {
		t.Fatalf("got %v", s)
	}
}

func TestLoadPanics(t *testing.T) {
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: expected panic", name)
			}
		}()
		fn()
	}
	expectPanic("duplicate", func() {
		Load(fstest.MapFS{
			"q/a.sql": {Data: []byte("-- name: A :one\nSELECT 1")},
			"q/b.sql": {Data: []byte("-- name: A :one\nSELECT 2")},
		}, "q")
	})
	expectPanic("malformed", func() { Load(fstest.MapFS{"q/a.sql": {Data: []byte("nope")}}, "q") })
	expectPanic("unknown", func() { Set{}.Q("x") })
}
