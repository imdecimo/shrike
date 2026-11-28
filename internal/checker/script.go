package checker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/decimo/shrike/internal/target"
)

// Script runs an external checker script. Each run gets its own process
// group and an empty temp dir as cwd, and is killed as a group on timeout.
type Script struct {
	path string
}

// NewScript resolves rel relative to checkerDir and returns a runner for it.
func NewScript(checkerDir, rel string) (*Script, error) {
	resolved, err := target.ResolveCheckerScript(checkerDir, rel)
	if err != nil {
		return nil, err
	}
	return &Script{path: resolved}, nil
}

func (s *Script) Check(ctx context.Context, in Input) Result {
	return s.run(ctx, "check", in)
}

func (s *Script) Put(ctx context.Context, in Input) error {
	res := s.run(ctx, "put", in)
	if res.Status != StatusOK {
		return fmt.Errorf("%s: %s", res.Status, res.Message)
	}
	return nil
}

func (s *Script) run(parent context.Context, sub string, in Input) Result {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	work, err := os.MkdirTemp("", "shrike-checker-")
	if err != nil {
		return Result{Status: StatusError, Message: "创建临时目录失败"}
	}
	defer func() { _ = os.RemoveAll(work) }()

	cmd := exec.CommandContext(ctx, s.path, sub)
	cmd.Dir = work
	cmd.Env = checkerEnv(in, work, timeout)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	stdout := &limitedBuffer{limit: 1024}
	stderr := &limitedBuffer{limit: 8 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	err = cmd.Run()
	res := Result{
		LatencyMS: time.Since(start).Milliseconds(),
		Stderr:    stderr.String(),
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Status = StatusDown
		res.Message = "检查超时"
		return res
	}
	if parent.Err() != nil {
		res.Status = StatusError
		res.Message = "检查被取消"
		return res
	}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		res.Status = StatusOK
		res.Message = "ok"
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
		switch exitErr.ExitCode() {
		case 1:
			res.Status = StatusMumble
			res.Message = "mumble"
		case 2:
			res.Status = StatusDown
			res.Message = "down"
		case 3:
			res.Status = StatusError
			res.Message = "checker error"
		default:
			res.Status = StatusError
			res.Message = fmt.Sprintf("checker 异常退出（exit %d）", exitErr.ExitCode())
		}
	default:
		res.Status = StatusError
		res.Message = "启动 Checker 失败"
	}

	if msg := firstLine(stdout.String()); msg != "" {
		res.Message = msg
	}
	return res
}

// checkerEnv builds the minimal whitelisted environment of a checker run.
func checkerEnv(in Input, work string, timeout time.Duration) []string {
	env := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + work,
		"TMPDIR=" + work,
		"AWD_HOST=" + in.Host,
		"AWD_PORT=" + strconv.Itoa(in.Port),
		"AWD_TEAM_ID=" + strconv.FormatInt(in.TeamID, 10),
		"AWD_TEAM_NAME=" + in.TeamName,
		"AWD_TARGET=" + in.TargetName,
		"AWD_ROUND=" + strconv.Itoa(in.Round),
		"AWD_FLAG=" + in.Flag,
		"AWD_TIMEOUT_MS=" + strconv.FormatInt(timeout.Milliseconds(), 10),
	}
	return env
}

func firstLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, '\n'); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimSpace(raw)
	if len(raw) > 1024 {
		raw = raw[:1024]
	}
	raw = strings.ToValidUTF8(raw, "�")
	if !utf8.ValidString(raw) {
		return ""
	}
	return raw
}

// limitedBuffer keeps at most limit bytes and marks the overflow.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() >= b.limit {
		b.truncated = true
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if len(p) > remain {
		_, _ = b.buf.Write(p[:remain])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	if b.truncated {
		return b.buf.String() + "…"
	}
	return b.buf.String()
}
