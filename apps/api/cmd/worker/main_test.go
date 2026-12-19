package main

import "testing"

func TestRunFailsWithoutDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if err := run(); err == nil {
		t.Fatal("expected config error")
	}
}
