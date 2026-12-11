package target

import (
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func writeScript(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return path
}

func validScriptInput() Input {
	return Input{
		Name:          "web",
		Image:         "nginx:latest",
		InternalPort:  8080,
		Env:           map[string]string{"FLAG_PATH": "/flag"},
		FlagDelivery:  "file",
		FlagFilePath:  "/flag",
		CheckerType:   "script",
		CheckerPath:   "check.sh",
		CheckerConfig: []byte(`{}`),
		CPULimit:      1,
		MemoryMB:      512,
		PIDsLimit:     256,
		AttackPoints:  50,
		Enabled:       true,
	}
}

func validBuiltinHTTPInput() Input {
	return Input{
		Name:          "api",
		Image:         "app:latest",
		InternalPort:  80,
		FlagDelivery:  "none",
		CheckerType:   "builtin_http",
		CheckerConfig: []byte(`{"url":"http://{host}:{port}/healthz","method":"GET","expected_status":[200],"timeout_ms":2000}`),
		CPULimit:      1,
		MemoryMB:      512,
		PIDsLimit:     256,
		AttackPoints:  50,
		Enabled:       true,
	}
}

func findFieldError(errs []FieldError, field string) bool {
	for _, e := range errs {
		if e.Field == field {
			return true
		}
	}
	return false
}

func TestValidateAcceptsValidTargets(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "check.sh", 0o755)

	if errs := Validate(validScriptInput(), dir); len(errs) != 0 {
		t.Fatalf("valid script target errors = %+v", errs)
	}
	if errs := Validate(validBuiltinHTTPInput(), dir); len(errs) != 0 {
		t.Fatalf("valid builtin_http target errors = %+v", errs)
	}

	none := validScriptInput()
	none.FlagDelivery = "none"
	none.FlagFilePath = ""
	if errs := Validate(none, dir); len(errs) != 0 {
		t.Fatalf("flag delivery none errors = %+v", errs)
	}

	// DefensePoints nil inherits the event rule and must be accepted.
	inherit := validScriptInput()
	inherit.DefensePoints = nil
	if errs := Validate(inherit, dir); len(errs) != 0 {
		t.Fatalf("nil defense points errors = %+v", errs)
	}
}

func TestValidateRejectsInvalidTargets(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "check.sh", 0o755)
	writeScript(t, dir, "not-executable.sh", 0o644)

	outsideDir := t.TempDir()
	outsideScript := writeScript(t, outsideDir, "evil.sh", 0o755)
	if err := os.Symlink(outsideScript, filepath.Join(dir, "linked.sh")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	tests := []struct {
		name  string
		mut   func(*Input)
		field string
	}{
		{"missing name", func(in *Input) { in.Name = "  " }, "name"},
		{"long name", func(in *Input) { in.Name = strings.Repeat("a", 65) }, "name"},
		{"missing image", func(in *Input) { in.Image = "" }, "image"},
		{"long image", func(in *Input) { in.Image = strings.Repeat("i", 256) }, "image"},
		{"port zero", func(in *Input) { in.InternalPort = 0 }, "internal_port"},
		{"port too high", func(in *Input) { in.InternalPort = 70000 }, "internal_port"},
		{"bad env key", func(in *Input) { in.Env = map[string]string{"1BAD": "x"} }, "env"},
		{"long env value", func(in *Input) { in.Env = map[string]string{"OK": strings.Repeat("x", 1025)} }, "env"},
		{"bad flag delivery", func(in *Input) { in.FlagDelivery = "tape" }, "flag_delivery"},
		{"file delivery without path", func(in *Input) { in.FlagFilePath = "" }, "flag_file_path"},
		{"file delivery relative path", func(in *Input) { in.FlagFilePath = "flag" }, "flag_file_path"},
		{"checker delivery with builtin http", func(in *Input) {
			in.FlagDelivery = "checker"
			in.CheckerType = "builtin_http"
			in.CheckerConfig = []byte(`{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":1000}`)
		}, "checker_type"},
		{"bad checker type", func(in *Input) { in.CheckerType = "magic" }, "checker_type"},
		{"traversal checker path", func(in *Input) { in.CheckerPath = "../evil.sh" }, "checker_path"},
		{"nested traversal checker path", func(in *Input) { in.CheckerPath = "sub/../../evil.sh" }, "checker_path"},
		{"absolute checker path", func(in *Input) { in.CheckerPath = outsideScript }, "checker_path"},
		{"missing checker script", func(in *Input) { in.CheckerPath = "nope.sh" }, "checker_path"},
		{"non executable checker", func(in *Input) { in.CheckerPath = "not-executable.sh" }, "checker_path"},
		{"symlink escape", func(in *Input) { in.CheckerPath = "linked.sh" }, "checker_path"},
		{"builtin missing host", func(in *Input) {
			in.FlagDelivery = "none"
			in.FlagFilePath = ""
			in.CheckerType = "builtin_http"
			in.CheckerConfig = []byte(`{"url":"http://target:{port}/","method":"GET","expected_status":[200],"timeout_ms":1000}`)
		}, "checker_config"},
		{"builtin missing port", func(in *Input) {
			in.FlagDelivery = "none"
			in.FlagFilePath = ""
			in.CheckerType = "builtin_http"
			in.CheckerConfig = []byte(`{"url":"http://{host}/","method":"GET","expected_status":[200],"timeout_ms":1000}`)
		}, "checker_config"},
		{"builtin bad method", func(in *Input) {
			in.FlagDelivery = "none"
			in.FlagFilePath = ""
			in.CheckerType = "builtin_http"
			in.CheckerConfig = []byte(`{"url":"http://{host}:{port}/","method":"DELETE","expected_status":[200],"timeout_ms":1000}`)
		}, "checker_config"},
		{"builtin empty statuses", func(in *Input) {
			in.FlagDelivery = "none"
			in.FlagFilePath = ""
			in.CheckerType = "builtin_http"
			in.CheckerConfig = []byte(`{"url":"http://{host}:{port}/","method":"GET","expected_status":[],"timeout_ms":1000}`)
		}, "checker_config"},
		{"cpu too low", func(in *Input) { in.CPULimit = 0 }, "cpu_limit"},
		{"cpu too high", func(in *Input) { in.CPULimit = 9 }, "cpu_limit"},
		{"memory too low", func(in *Input) { in.MemoryMB = 8 }, "memory_mb"},
		{"memory too high", func(in *Input) { in.MemoryMB = 9000 }, "memory_mb"},
		{"pids too low", func(in *Input) { in.PIDsLimit = 4 }, "pids_limit"},
		{"pids too high", func(in *Input) { in.PIDsLimit = 9999 }, "pids_limit"},
		{"negative attack points", func(in *Input) { in.AttackPoints = -1 }, "attack_points"},
		{"attack points too high", func(in *Input) { in.AttackPoints = 1001 }, "attack_points"},
		{"defense points too high", func(in *Input) { v := 1001; in.DefensePoints = &v }, "defense_points"},
		{"negative order", func(in *Input) { in.OrderIndex = -1 }, "order_index"},
		{"order overflow", func(in *Input) { in.OrderIndex = math.MaxInt32 + 1 }, "order_index"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validScriptInput()
			tc.mut(&in)
			errs := Validate(in, dir)
			if len(errs) == 0 {
				t.Fatalf("expected validation error for %s", tc.field)
			}
			if !findFieldError(errs, tc.field) {
				t.Fatalf("errors = %+v, want field %s", errs, tc.field)
			}
		})
	}
}

func numeric(t *testing.T, value int64, exp int32) pgtype.Numeric {
	t.Helper()
	return pgtype.Numeric{Int: big.NewInt(value), Exp: exp, Valid: true}
}

func TestValidateSSH(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "check.sh", 0o755)

	base := validScriptInput()
	base.SSHUser = "root"
	base.SSHEnabled = true
	base.SSHPort = 0
	if errs := Validate(base, dir); len(errs) != 0 {
		t.Fatalf("enabled without port should default to 22: %+v", errs)
	}
	base.SSHPort = base.InternalPort
	if errs := Validate(base, dir); !findFieldError(errs, "ssh_port") {
		t.Fatalf("ssh port equal internal port must fail: %+v", errs)
	}
	base.SSHPort = 22
	base.SSHUser = "bad user"
	if errs := Validate(base, dir); !findFieldError(errs, "ssh_user") {
		t.Fatalf("invalid ssh user must fail: %+v", errs)
	}
	base.SSHUser = "root"
	base.SSHEnabled = false
	base.SSHPort = 22
	if errs := Validate(base, dir); len(errs) != 0 {
		t.Fatalf("disabled ssh should ignore port: %+v", errs)
	}

	if got := NormalizeSSH(base); got.SSHPort != 0 {
		t.Fatalf("disabled ssh normalizes port = %d, want 0", got.SSHPort)
	}
	base.SSHEnabled = true
	base.SSHPort = 0
	if got := NormalizeSSH(base); got.SSHPort != 22 {
		t.Fatalf("enabled ssh normalizes port = %d, want 22", got.SSHPort)
	}
}

func TestValidateDBMapsRowFields(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "check.sh", 0o755)
	defense := int32(15)

	row := db.Target{
		Name:          "web",
		Image:         "nginx:latest",
		InternalPort:  8080,
		Env:           []byte(`{"FLAG_PATH":"/flag"}`),
		FlagDelivery:  "file",
		FlagFilePath:  pgtype.Text{String: "/flag", Valid: true},
		CheckerType:   "script",
		CheckerPath:   pgtype.Text{String: "check.sh", Valid: true},
		CheckerConfig: []byte(`{}`),
		CpuLimit:      numeric(t, 150, -2),
		MemoryMb:      512,
		PidsLimit:     256,
		AttackPoints:  50,
		DefensePoints: pgtype.Int4{Int32: defense, Valid: true},
		Enabled:       true,
	}
	if errs := ValidateDB(row, dir); len(errs) != 0 {
		t.Fatalf("valid row errors = %+v", errs)
	}

	// A row that bypassed API validation must still surface its problems.
	row.CpuLimit = numeric(t, 9, 0)
	row.Env = []byte(`{"1BAD":"x"}`)
	row.CheckerPath = pgtype.Text{String: "../evil.sh", Valid: true}
	errs := ValidateDB(row, dir)
	for _, field := range []string{"cpu_limit", "env", "checker_path"} {
		if !findFieldError(errs, field) {
			t.Fatalf("errors = %+v, want field %s", errs, field)
		}
	}
}

func TestParseBuiltinHTTP(t *testing.T) {
	cfg, err := ParseBuiltinHTTP([]byte(`{"url":"https://{host}:{port}/health","method":"post","expected_status":[200,204],"body_contains":"ok","timeout_ms":500,"tls_skip_verify":true}`))
	if err != nil {
		t.Fatalf("ParseBuiltinHTTP: %v", err)
	}
	if cfg.Method != "POST" {
		t.Fatalf("method = %q, want POST", cfg.Method)
	}
	if len(cfg.ExpectedStatus) != 2 || !cfg.TLSSkipVerify || cfg.BodyContains != "ok" {
		t.Fatalf("parsed config = %+v", cfg)
	}

	tests := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"bad json", `{`},
		{"unknown field", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":1000,"extra":1}`},
		{"missing scheme", `{"url":"{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":1000}`},
		{"missing host", `{"url":"http://x:{port}/","method":"GET","expected_status":[200],"timeout_ms":1000}`},
		{"missing port", `{"url":"http://{host}/","method":"GET","expected_status":[200],"timeout_ms":1000}`},
		{"missing method", `{"url":"http://{host}:{port}/","expected_status":[200],"timeout_ms":1000}`},
		{"bad method", `{"url":"http://{host}:{port}/","method":"PATCH","expected_status":[200],"timeout_ms":1000}`},
		{"no statuses", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[],"timeout_ms":1000}`},
		{"too many statuses", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200,201,202,203,204,205,206,207,208,209,210],"timeout_ms":1000}`},
		{"status out of range", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[99],"timeout_ms":1000}`},
		{"timeout too low", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":50}`},
		{"timeout too high", `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":60001}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseBuiltinHTTP([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s", tc.raw)
			}
		})
	}
}
