package store

import "testing"

func TestMigrationsVersion(t *testing.T) {
	version, err := MigrationsVersion()
	if err != nil {
		t.Fatalf("MigrationsVersion: %v", err)
	}
	if version < 5 {
		t.Fatalf("version = %d, want >= 5", version)
	}
}
