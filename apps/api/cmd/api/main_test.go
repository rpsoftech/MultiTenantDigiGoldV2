package main

import "testing"

func TestRunFailsWithoutDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if err := run(nil); err == nil {
		t.Fatal("expected config error")
	}
}
