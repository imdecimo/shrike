package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
	if err := migrationState(6, 5, false); err == nil {
		t.Fatalf("version ahead of binary should fail")
	}
}

func TestBackupDirWritable(t *testing.T) {
	dir := t.TempDir()
	if err := checkBackupDir(""); err != nil {
		t.Fatalf("unset BACKUP_DIR should be skipped: %v", err)
	}
	if err := checkBackupDir(dir); err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	target := filepath.Join(dir, "backups")
	if err := checkBackupDir(target); err != nil {
		t.Fatalf("missing dir with writable parent: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("missing dir must not be created: %v", err)
	}
	if err := checkBackupDir(filepath.Join(dir, "missing", "nested")); err == nil {
		t.Fatalf("missing parent should fail")
	}
}

func TestBackupDirUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	err := checkBackupDir(locked)
	if err == nil {
		t.Fatalf("read-only dir should fail")
	}
	if !strings.Contains(err.Error(), locked) || !strings.Contains(err.Error(), "不可写（探测") {
		t.Fatalf("error should name path and probe: %v", err)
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
