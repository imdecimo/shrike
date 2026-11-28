package checker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func scriptChecker(t *testing.T, dir, name, body string) *Script {
	t.Helper()
	writeScript(t, dir, name, body)
	c, err := NewScript(dir, name)
	if err != nil {
		t.Fatalf("NewScript: %v", err)
	}
	return c
}

func TestScriptExitCodes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		body   string
		status Status
	}{
		{"ok", "#!/bin/sh\necho fine\nexit 0\n", StatusOK},
		{"mumble", "#!/bin/sh\necho shaky\nexit 1\n", StatusMumble},
		{"down", "#!/bin/sh\necho gone\nexit 2\n", StatusDown},
		{"error", "#!/bin/sh\necho broken\nexit 3\n", StatusError},
		{"unexpected", "#!/bin/sh\nexit 7\n", StatusError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := scriptChecker(t, dir, tc.name+".sh", tc.body)
			res := c.Check(context.Background(), Input{Timeout: time.Second})
			if res.Status != tc.status {
				t.Fatalf("status = %s, want %s (message %q)", res.Status, tc.status, res.Message)
			}
		})
	}
}

func TestScriptEnvAndMessage(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "env.sh", "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$AWD_HOST\" \"$AWD_PORT\" \"$AWD_FLAG\" \"$AWD_TEAM_NAME\"\n")
	res := c.Check(context.Background(), Input{
		Host: "10.0.0.1", Port: 20001, Flag: "flag{abc}",
		TeamName: "Blue Team", Timeout: time.Second,
	})
	if res.Status != StatusOK {
		t.Fatalf("status = %s, message %q", res.Status, res.Message)
	}
	if res.Message != "10.0.0.1|20001|flag{abc}|Blue Team" {
		t.Fatalf("message = %q", res.Message)
	}
}

func TestScriptTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "hang.sh", "#!/bin/sh\nsleep 30 &\necho $! > \"$(dirname \"$0\")/child.pid\"\nwait\n")
	res := c.Check(context.Background(), Input{Timeout: time.Second})
	if res.Status != StatusDown {
		t.Fatalf("timeout status = %s, want down (message %q)", res.Status, res.Message)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatalf("child pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse pid: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child process %d survived timeout (kill err %v)", pid, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestScriptTruncatesOutput(t *testing.T) {
	dir := t.TempDir()
	c := scriptChecker(t, dir, "loud.sh", "#!/bin/sh\nhead -c 5000 /dev/zero | tr '\\0' 'a'\n")
	res := c.Check(context.Background(), Input{Timeout: time.Second})
	if len(res.Message) > 1100 {
		t.Fatalf("message length = %d, want <= 1100", len(res.Message))
	}
}

func TestScriptRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewScript(dir, "../evil.sh"); err == nil {
		t.Fatalf("traversal path accepted")
	}
}

func TestHTTPChecker(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("service ok"))
	})
	mux.HandleFunc("/bad", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	host := u.Hostname()

	ok := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/health", Method: "GET",
		ExpectedStatus: []int{200}, BodyContains: "ok", TimeoutMS: 1000,
	})
	res := ok.Check(context.Background(), Input{Host: host, Port: port})
	if res.Status != StatusOK {
		t.Fatalf("health status = %s, message %q", res.Status, res.Message)
	}
	bad := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/bad", Method: "GET",
		ExpectedStatus: []int{200}, TimeoutMS: 1000,
	})
	if res := bad.Check(context.Background(), Input{Host: host, Port: port}); res.Status != StatusDown {
		t.Fatalf("bad status = %s, want down", res.Status)
	}
	body := NewHTTP(target.BuiltinHTTP{
		URL: "http://{host}:{port}/health", Method: "GET",
		ExpectedStatus: []int{200}, BodyContains: "missing", TimeoutMS: 1000,
	})
	if res := body.Check(context.Background(), Input{Host: host, Port: port}); res.Status != StatusDown {
		t.Fatalf("body mismatch status = %s, want down", res.Status)
	}
}

func TestLimiterHonorsGlobalAndTargetLimits(t *testing.T) {
	l := NewLimiter(2, 1)
	ctx := context.Background()
	release1, err := l.Acquire(ctx, 1)
	if err != nil {
		t.Fatalf("acquire target 1: %v", err)
	}
	blocked, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(blocked, 1); err == nil {
		t.Fatalf("second per-target acquire should block")
	}
	release2, err := l.Acquire(ctx, 2)
	if err != nil {
		t.Fatalf("acquire target 2: %v", err)
	}
	blocked2, cancel2 := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel2()
	if _, err := l.Acquire(blocked2, 3); err == nil {
		t.Fatalf("third global acquire should block")
	}
	release1()
	release2()
	release3, err := l.Acquire(ctx, 3)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	release3()
}

func TestForTargetRejectsUnknownType(t *testing.T) {
	if _, err := ForTarget(dbTarget("magic"), t.TempDir()); err == nil {
		t.Fatalf("unknown checker type accepted")
	}
}

func dbTarget(checkerType string) db.Target {
	return db.Target{CheckerType: checkerType}
}
