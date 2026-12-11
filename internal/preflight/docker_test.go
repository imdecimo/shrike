package preflight

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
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

type specRecorder struct {
	*gamebox.Fake
	specs []gamebox.Spec
}

func (r *specRecorder) Create(ctx context.Context, spec gamebox.Spec) (gamebox.Handle, error) {
	r.specs = append(r.specs, spec)
	return r.Fake.Create(ctx, spec)
}

func TestDockerProbeInjectsSSHEnv(t *testing.T) {
	dir := t.TempDir()
	writeChecker(t, dir, "#!/bin/sh\nexit 0\n")

	t.Run("enabled target", func(t *testing.T) {
		tg := probeTarget(dir)
		tg.SshEnabled = true
		tg.SshPort = pgtype.Int4{Int32: 22, Valid: true}
		tg.SshUser = "ctf"
		rec := &specRecorder{Fake: gamebox.NewFake()}
		p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
		for _, c := range p.CheckTarget(context.Background(), tg) {
			if !c.OK {
				t.Fatalf("probe check failed: %+v", c)
			}
		}
		if len(rec.specs) != 1 {
			t.Fatalf("created specs = %d, want 1", len(rec.specs))
		}
		spec := rec.specs[0]
		if spec.Env["SSH_USER"] != "ctf" {
			t.Fatalf("SSH_USER = %q, want ctf", spec.Env["SSH_USER"])
		}
		if password := spec.Env["SSH_PASSWORD"]; len(password) != 24 {
			t.Fatalf("SSH_PASSWORD = %q, want 24 chars", password)
		}
		if spec.Env["SSH_PORT"] != "22" {
			t.Fatalf("SSH_PORT = %q, want 22", spec.Env["SSH_PORT"])
		}
		if spec.SSHInternalPort != 0 || spec.SSHHostPort != 0 {
			t.Fatalf("preflight SSH ports = %d/%d, want 0/0", spec.SSHInternalPort, spec.SSHHostPort)
		}
	})

	t.Run("disabled target", func(t *testing.T) {
		rec := &specRecorder{Fake: gamebox.NewFake()}
		p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
		for _, c := range p.CheckTarget(context.Background(), probeTarget(dir)) {
			if !c.OK {
				t.Fatalf("probe check failed: %+v", c)
			}
		}
		if len(rec.specs) != 1 {
			t.Fatalf("created specs = %d, want 1", len(rec.specs))
		}
		for _, key := range []string{"SSH_USER", "SSH_PASSWORD", "SSH_PORT"} {
			if _, ok := rec.specs[0].Env[key]; ok {
				t.Fatalf("SSH-disabled target has env %s", key)
			}
		}
	})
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

// probeRecorder wraps a gamebox.Fake and records the operations the probe
// depends on: log output, file writes and container removal.
type probeRecorder struct {
	*gamebox.Fake

	logText   string
	removeErr error

	removeCalls int
	written     map[string][]byte
}

func newProbeRecorder() *probeRecorder {
	return &probeRecorder{Fake: gamebox.NewFake(), written: map[string][]byte{}}
}

func (r *probeRecorder) Logs(context.Context, gamebox.Handle, int) (string, error) {
	return r.logText, nil
}

func (r *probeRecorder) WriteFile(ctx context.Context, h gamebox.Handle, path string, content []byte) error {
	r.written[path] = append([]byte(nil), content...)
	return r.Fake.WriteFile(ctx, h, path, content)
}

func (r *probeRecorder) Remove(ctx context.Context, h gamebox.Handle) error {
	r.removeCalls++
	if r.removeErr != nil {
		return r.removeErr
	}
	return r.Fake.Remove(ctx, h)
}

func writeChecker(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(body), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
}

func noneDeliveryTarget() db.Target {
	tg := probeTarget("")
	tg.FlagDelivery = "none"
	tg.FlagFilePath = pgtype.Text{}
	return tg
}

func hasCheck(checks []Check, name string) bool {
	for _, c := range checks {
		if c.Name == name {
			return true
		}
	}
	return false
}

func TestDockerProbeIncludesLogTailOnCheckerDown(t *testing.T) {
	dir := t.TempDir()
	writeChecker(t, dir, "#!/bin/sh\nexit 2\n")
	rec := newProbeRecorder()
	rec.logText = "container exploded"
	p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.OK {
		t.Fatalf("checks = %+v, want failing check", checks)
	}
	if !strings.Contains(last.Message, rec.logText) {
		t.Fatalf("message = %q, want log tail %q", last.Message, rec.logText)
	}
}

func TestDockerProbeWritesFlagFile(t *testing.T) {
	dir := t.TempDir()
	writeChecker(t, dir, "#!/bin/sh\nexit 0\n")
	rec := newProbeRecorder()
	p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	content, ok := rec.written["/flag"]
	if !ok || len(content) == 0 {
		t.Fatalf("flag file not written: %v", rec.written)
	}
	if !hasCheck(checks, "target:web:flag") {
		t.Fatalf("checks = %+v, want :flag check", checks)
	}
	for _, c := range checks {
		if c.Name == "target:web:flag" && !c.OK {
			t.Fatalf("flag check = %+v, want ok", c)
		}
	}
}

func TestDockerProbeRemovesTempContainer(t *testing.T) {
	cases := []struct {
		name   string
		script string
	}{
		{"success", "#!/bin/sh\nexit 0\n"},
		{"checker down", "#!/bin/sh\nexit 2\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeChecker(t, dir, tc.script)
			rec := newProbeRecorder()
			p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
			p.CheckTarget(context.Background(), probeTarget(dir))
			if rec.removeCalls != 1 {
				t.Fatalf("Remove calls = %d, want 1", rec.removeCalls)
			}
		})
	}
}

func TestDockerProbeReportsCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	writeChecker(t, dir, "#!/bin/sh\nexit 0\n")
	rec := newProbeRecorder()
	rec.removeErr = errors.New("remove failed")
	p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	last := checks[len(checks)-1]
	if last.Name != "target:web:cleanup" || last.OK {
		t.Fatalf("checks = %+v, want failing cleanup check", checks)
	}
	if !strings.Contains(last.Message, "remove failed") {
		t.Fatalf("cleanup message = %q, want the remove error", last.Message)
	}
	if rec.removeCalls != 1 {
		t.Fatalf("Remove calls = %d, want 1", rec.removeCalls)
	}
}

func TestDockerProbeIgnoresCleanupNotFound(t *testing.T) {
	dir := t.TempDir()
	writeChecker(t, dir, "#!/bin/sh\nexit 0\n")
	rec := newProbeRecorder()
	rec.removeErr = gamebox.ErrNotFound
	p := DockerProbe{Runtime: rec, Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
	checks := p.CheckTarget(context.Background(), probeTarget(dir))
	if hasCheck(checks, "target:web:cleanup") {
		t.Fatalf("checks = %+v, ErrNotFound cleanup must not be reported", checks)
	}
}

func TestDockerProbeGuards(t *testing.T) {
	t.Run("nil runtime", func(t *testing.T) {
		p := DockerProbe{Host: "127.0.0.1"}
		checks := p.CheckTarget(context.Background(), probeTarget(""))
		if len(checks) != 1 || checks[0].OK || checks[0].Name != "target:web:docker" {
			t.Fatalf("checks = %+v, want one failing docker check", checks)
		}
	})
	t.Run("empty host", func(t *testing.T) {
		p := DockerProbe{Runtime: gamebox.NewFake()}
		checks := p.CheckTarget(context.Background(), probeTarget(""))
		if len(checks) != 1 || checks[0].OK || checks[0].Name != "target:web:host" {
			t.Fatalf("checks = %+v, want one failing host check", checks)
		}
	})
}

func TestDockerProbeNoneDeliverySendsEmptyFlag(t *testing.T) {
	t.Run("empty flag passes", func(t *testing.T) {
		dir := t.TempDir()
		writeChecker(t, dir, "#!/bin/sh\nprintf '%s' \"$AWD_FLAG\" > \"$(dirname \"$0\")/flag.log\"\n[ -z \"$AWD_FLAG\" ] || exit 3\nexit 0\n")
		p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
		checks := p.CheckTarget(context.Background(), noneDeliveryTarget())
		last := checks[len(checks)-1]
		if !last.OK {
			t.Fatalf("checks = %+v, want ok when AWD_FLAG is empty", checks)
		}
		flag, err := os.ReadFile(filepath.Join(dir, "flag.log"))
		if err != nil {
			t.Fatalf("read flag log: %v", err)
		}
		if string(flag) != "" {
			t.Fatalf("AWD_FLAG = %q, want empty", flag)
		}
	})
	t.Run("checker requiring flag fails", func(t *testing.T) {
		dir := t.TempDir()
		writeChecker(t, dir, "#!/bin/sh\n[ -n \"$AWD_FLAG\" ] || exit 2\nexit 0\n")
		p := DockerProbe{Runtime: gamebox.NewFake(), Host: "127.0.0.1", CheckerDir: dir, CheckTimeout: time.Second}
		checks := p.CheckTarget(context.Background(), noneDeliveryTarget())
		last := checks[len(checks)-1]
		if last.OK {
			t.Fatalf("checks = %+v, want failure when AWD_FLAG is empty", checks)
		}
	})
}

type countingProbe struct {
	calls int
}

func (p *countingProbe) CheckTarget(context.Context, db.Target) []Check {
	p.calls++
	return nil
}

func TestRunnerSkipsProbeWhenValidationFails(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "Skip Probing")
	insertPreflightTarget(t, pool, eventID, "web", true)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	probe := &countingProbe{}
	runner := Runner{
		Queries: q, PublicHost: "127.0.0.1",
		ValidateTarget: func(db.Target) []FieldError {
			return []FieldError{{Field: "image", Message: "镜像不能为空"}}
		},
		Probe: probe,
	}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if probe.calls != 0 {
		t.Fatalf("probe called %d times for an invalid target", probe.calls)
	}
	if AllOK(checks) {
		t.Fatalf("invalid target must fail preflight, got %+v", checks)
	}
}
