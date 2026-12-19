package main

import (
	"testing"
	"time"
)

func TestParseMaxAge(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"30", 30 * time.Second, false},
		{" 45 ", 45 * time.Second, false},
		{"1", time.Second, false},
		{"", 0, true},
		{"0", 0, true},
		{"-5", 0, true},
		{"abc", 0, true},
		{"30s", 0, true},
		{"1.5", 0, true},
	}
	for _, c := range cases {
		got, err := parseMaxAge(c.in)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("parseMaxAge(%q) = %v, %v", c.in, got, err)
		}
	}
}

func TestParseBool(t *testing.T) {
	cases := []struct {
		in      string
		want    bool
		wantErr bool
	}{
		{"", false, false}, {"true", true, false}, {"1", true, false}, {"false", false, false}, {"0", false, false},
		{"yes please", false, true}, {"maybe", false, true},
	}
	for _, c := range cases {
		got, err := parseBool("TRUST_PROXY", c.in)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("parseBool(%q) = %v, %v", c.in, got, err)
		}
	}
}
