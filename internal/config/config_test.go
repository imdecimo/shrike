package config

import (
	"strings"
	"testing"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func validEnv() map[string]string {
	return map[string]string{
		"APP_ENV":          "development",
		"SECRET_KEY":       "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":     "postgres://shrike:shrike@localhost:5432/shrike?sslmode=disable",
		"PUBLIC_BASE_URL":  "http://localhost:5173",
		"PORT_RANGE_START": "20000",
		"PORT_RANGE_END":   "30000",
	}
}

func TestLoadValid(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.CookieSecure {
		t.Fatalf("development cookie must not be secure")
	}
	if c.PortRangeStart != 20000 || c.PortRangeEnd != 30000 {
		t.Fatalf("unexpected port range: %d-%d", c.PortRangeStart, c.PortRangeEnd)
	}
}

func TestLoadPublicHost(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.PublicHost != "" {
		t.Fatalf("PublicHost default = %q, want empty", c.PublicHost)
	}

	t.Setenv("PUBLIC_HOST", "awd.example.com")
	c, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.PublicHost != "awd.example.com" {
		t.Fatalf("PublicHost = %q, want awd.example.com", c.PublicHost)
	}
}

func TestLoadProductionCookieSecure(t *testing.T) {
	setEnv(t, map[string]string{
		"APP_ENV":         "production",
		"SECRET_KEY":      "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":    "postgres://shrike:shrike@localhost:5432/shrike?sslmode=disable",
		"PUBLIC_BASE_URL": "https://ctf.example.com",
	})
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !c.CookieSecure {
		t.Fatalf("production cookie must be secure")
	}
}

func TestLoadCookieSecureOverride(t *testing.T) {
	setEnv(t, map[string]string{
		"APP_ENV":         "production",
		"COOKIE_SECURE":   "false",
		"SECRET_KEY":      "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":    "postgres://shrike:shrike@localhost:5432/shrike?sslmode=disable",
		"PUBLIC_BASE_URL": "http://192.168.239.92",
	})
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.CookieSecure {
		t.Fatalf("COOKIE_SECURE=false must override the production default")
	}

	env := validEnv()
	env["COOKIE_SECURE"] = "true"
	setEnv(t, env)
	c, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !c.CookieSecure {
		t.Fatalf("COOKIE_SECURE=true must override the development default")
	}
}

func TestLoadAllowsEmptyBootstrapToken(t *testing.T) {
	env := validEnv()
	env["ADMIN_BOOTSTRAP_TOKEN"] = ""
	setEnv(t, env)
	if _, err := Load(); err != nil {
		t.Fatalf("Load() with empty ADMIN_BOOTSTRAP_TOKEN error = %v (main enforces it only when no admin exists)", err)
	}
}

func TestLoadAllowsNonPlaceholderSecrets(t *testing.T) {
	env := validEnv()
	env["SECRET_KEY"] = "8c1d0f6a2b4e7d9c0a3f5e8b1d4c7a0e"
	env["ADMIN_BOOTSTRAP_TOKEN"] = "9f3a7c1e5b8d2f4a6c0e3b7d1f5a9c2e"
	setEnv(t, env)
	if _, err := Load(); err != nil {
		t.Fatalf("Load() with generated-looking secrets error = %v", err)
	}
}

func TestLoadWorkerConcurrency(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.WorkerConcurrency != 4 || c.GameboxConcurrency != 4 {
		t.Fatalf("defaults = %d/%d, want 4/4", c.WorkerConcurrency, c.GameboxConcurrency)
	}
	t.Setenv("WORKER_CONCURRENCY", "0")
	if _, err := Load(); err == nil {
		t.Fatalf("WORKER_CONCURRENCY=0 should fail")
	}
	t.Setenv("WORKER_CONCURRENCY", "4")
	t.Setenv("GAMEBOX_CONCURRENCY", "33")
	if _, err := Load(); err == nil {
		t.Fatalf("GAMEBOX_CONCURRENCY=33 should fail")
	}
}

func TestLoadCheckWorkerConcurrency(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.CheckWorkerConcurrency != 16 {
		t.Fatalf("default check worker concurrency = %d, want 16", c.CheckWorkerConcurrency)
	}
	t.Setenv("CHECK_WORKER_CONCURRENCY", "0")
	if _, err := Load(); err == nil {
		t.Fatalf("CHECK_WORKER_CONCURRENCY=0 should fail")
	}
	t.Setenv("CHECK_WORKER_CONCURRENCY", "65")
	if _, err := Load(); err == nil {
		t.Fatalf("CHECK_WORKER_CONCURRENCY=65 should fail")
	}
	t.Setenv("CHECK_WORKER_CONCURRENCY", "64")
	if _, err := Load(); err != nil {
		t.Fatalf("CHECK_WORKER_CONCURRENCY=64 error = %v", err)
	}
}

func TestLoadSettleTimeout(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.SettleTimeoutSeconds != 60 {
		t.Fatalf("default settle timeout = %d, want 60", c.SettleTimeoutSeconds)
	}
	t.Setenv("SETTLE_TIMEOUT_SECONDS", "4")
	if _, err := Load(); err == nil {
		t.Fatalf("SETTLE_TIMEOUT_SECONDS=4 should fail")
	}
	t.Setenv("SETTLE_TIMEOUT_SECONDS", "601")
	if _, err := Load(); err == nil {
		t.Fatalf("SETTLE_TIMEOUT_SECONDS=601 should fail")
	}
}

func TestLoadRejectsBadInput(t *testing.T) {
	cases := map[string]struct {
		override map[string]string
		want     string
	}{
		"short secret":       {map[string]string{"SECRET_KEY": "short"}, "SECRET_KEY"},
		"secret placeholder": {map[string]string{"SECRET_KEY": "replace-with-at-least-32-random-bytes"}, "SECRET_KEY"},
		"token placeholder":  {map[string]string{"ADMIN_BOOTSTRAP_TOKEN": "replace-with-one-time-token"}, "ADMIN_BOOTSTRAP_TOKEN"},
		"bad url":            {map[string]string{"PUBLIC_BASE_URL": ":::"}, "PUBLIC_BASE_URL"},
		"relative url":       {map[string]string{"PUBLIC_BASE_URL": "/api"}, "PUBLIC_BASE_URL"},
		"bad port":           {map[string]string{"PORT_RANGE_START": "30000", "PORT_RANGE_END": "20000"}, "PORT_RANGE"},
		"bad port int":       {map[string]string{"PORT_RANGE_END": "not-a-number"}, "PORT_RANGE_END must be an integer"},
		"bad trust px":       {map[string]string{"TRUST_PROXY": "maybe"}, "TRUST_PROXY"},
		"bad cookie secure":  {map[string]string{"COOKIE_SECURE": "maybe"}, "COOKIE_SECURE"},
		"bad app env":        {map[string]string{"APP_ENV": "staging"}, "APP_ENV"},
		"missing db url":     {map[string]string{"DATABASE_URL": ""}, "DATABASE_URL"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := validEnv()
			for k, v := range tc.override {
				env[k] = v
			}
			setEnv(t, env)
			_, err := Load()
			if err == nil {
				t.Fatalf("Load() expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestGameboxRuntimeValidation(t *testing.T) {
	env := validEnv()
	env["GAMEBOX_RUNTIME"] = "fake"
	setEnv(t, env)
	cfg, err := Load()
	if err != nil || cfg.GameboxRuntime != "fake" {
		t.Fatalf("fake: cfg=%+v err=%v", cfg, err)
	}
	env["GAMEBOX_RUNTIME"] = "bogus"
	setEnv(t, env)
	if _, err := Load(); err == nil {
		t.Fatalf("bogus runtime should fail")
	}
	env["GAMEBOX_RUNTIME"] = ""
	setEnv(t, env)
	if cfg, err := Load(); err != nil || cfg.GameboxRuntime != "docker" {
		t.Fatalf("default: cfg=%+v err=%v", cfg, err)
	}
}
