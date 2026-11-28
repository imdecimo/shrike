package preflight

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
)

func probeTarget(dir string) db.Target {
	return db.Target{
		ID: 1, EventID: 2, Name: "web", Image: "nginx:latest",
		InternalPort: 80, FlagDelivery: "file",
		FlagFilePath: pgtype.Text{String: "/flag", Valid: true},
		CheckerType:  "script",
		CheckerPath:  pgtype.Text{String: "check.sh", Valid: true},
		MemoryMb:     64, PidsLimit: 64, Enabled: true,
	}
}

func TestDockerProbeRunsSandboxAndChecker(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$1\" >> \"$(dirname \"$0\")/calls.log\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	fake := gamebox.NewFake()
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("probe check failed: %+v", c)
		}
	}
	if len(checks) < 3 {
		t.Fatalf("checks = %+v, want image/sandbox/check", checks)
	}
	log, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if err != nil {
		t.Fatalf("read calls log: %v", err)
	}
	if string(log) != "check\n" {
		t.Fatalf("checker calls = %q, want check", log)
	}
}

func TestDockerProbeInjectsFlagForCheckerDelivery(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$1\" >> \"$(dirname \"$0\")/calls.log\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	tg := probeTarget(dir)
	tg.FlagDelivery = "checker"
	tg.FlagFilePath = pgtype.Text{}
	p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), tg)
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("probe check failed: %+v", c)
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "calls.log"))
	if string(log) != "put\ncheck\n" {
		t.Fatalf("checker calls = %q, want put then check", log)
	}
}

func TestDockerProbeReportsImageFailure(t *testing.T) {
	fake := gamebox.NewFake()
	fake.ImageErr = errors.New("pull denied")
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: t.TempDir(), CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(""))
	if len(checks) != 1 || checks[0].OK {
		t.Fatalf("checks = %+v, want one failing image check", checks)
	}
}

func TestDockerProbeReportsContainerFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	fake := gamebox.NewFake()
	fake.CreateErr = errors.New("port unavailable")
	p := DockerProbe{Runtime: fake, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.OK {
		t.Fatalf("checks = %+v, want failing sandbox", checks)
	}
}

func TestDockerProbeReportsCheckerDown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.OK {
		t.Fatalf("checks = %+v, want failing check", checks)
	}
}
