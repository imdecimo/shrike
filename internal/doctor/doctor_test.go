package doctor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckDockerFailsForMissingSocket(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/shrike-doctor.sock")
	if err := checkDocker(context.Background()); err == nil {
		t.Fatalf("missing docker socket should fail")
	}
}

func TestValidatePortRange(t *testing.T) {
	if err := validatePortRange(20000, 30000); err != nil {
		t.Fatalf("valid range rejected: %v", err)
	}
	cases := [][2]int{{0, 100}, {30000, 20000}, {1024, 1024}, {1000, 70000}}
	for _, c := range cases {
		if err := validatePortRange(c[0], c[1]); err == nil {
			t.Fatalf("range %d-%d should fail", c[0], c[1])
		}
	}
}

func TestMigrationState(t *testing.T) {
	if err := migrationState(5, 5, false); err != nil {
		t.Fatalf("equal: %v", err)
	}
	if err := migrationState(4, 5, false); err == nil {
		t.Fatalf("behind should fail")
	}
	if err := migrationState(5, 5, true); err == nil {
		t.Fatalf("dirty should fail")
	}
}

func TestBackupDirWritable(t *testing.T) {
	dir := t.TempDir()
	if err := checkBackupDir(dir); err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	if err := checkBackupDir(filepath.Join(dir, "missing", "nested")); err == nil {
		t.Fatalf("missing parent should fail")
	}
}

func TestCheckDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := checkDirectory(dir); err != nil {
		t.Fatalf("existing dir rejected: %v", err)
	}
	if err := checkDirectory(filepath.Join(dir, "missing")); err == nil {
		t.Fatalf("missing dir should fail")
	}
	f := filepath.Join(dir, "file")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkDirectory(f); err == nil {
		t.Fatalf("file path should fail")
	}
}
