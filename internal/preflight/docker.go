package preflight

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

// DockerProbe runs a live smoke test for one target: it ensures the image and
// event network exist, starts a temporary container, injects a freshly
// generated flag (except for flag_delivery=none), runs the checker and destroys
// the container. A failure on a live container carries its log tail so the
// admin report is actionable.
type DockerProbe struct {
	Runtime      gamebox.Runtime
	Host         string
	CheckerDir   string
	CheckTimeout time.Duration
	PullTimeout  time.Duration
}

func (p DockerProbe) CheckTarget(ctx context.Context, t db.Target) (checks []Check) {
	if p.Runtime == nil {
		return []Check{{Name: "target:" + t.Name + ":docker", OK: false, Message: "Docker 运行时未配置"}}
	}
	if p.Host == "" {
		return []Check{{Name: "target:" + t.Name + ":host", OK: false, Message: "PUBLIC_HOST 未配置"}}
	}
	name := "target:" + t.Name
	pullTimeout := p.PullTimeout
	if pullTimeout <= 0 {
		pullTimeout = 5 * time.Minute
	}
	pullCtx, cancel := context.WithTimeout(ctx, pullTimeout)
	digest, err := p.Runtime.EnsureImage(pullCtx, t.Image)
	cancel()
	if err != nil {
		return []Check{{Name: name + ":image", OK: false, Message: err.Error()}}
	}
	checks = []Check{{Name: name + ":image", OK: true, Message: shortDigest(digest)}}

	network, err := p.Runtime.EnsureNetwork(ctx, t.EventID)
	if err != nil {
		return append(checks, Check{Name: name + ":network", OK: false, Message: err.Error()})
	}
	in := target.FromDB(t)
	// A "none" target deliberately delivers no flag, so the probe generates one
	// only for the delivery modes that use it. Handing a flag to a checker that
	// validates flag handling would report a failure gameplay never produces.
	flag := ""
	if t.FlagDelivery == "file" || t.FlagDelivery == "checker" {
		flag = randomFlag()
	}
	env := in.Env
	if in.SSHEnabled {
		// Images that start sshd expect the same variables the gamebox runtime
		// injects. Preflight still publishes only the service port, so the SSH
		// ports stay zero and the password is throwaway.
		env = make(map[string]string, len(in.Env)+3)
		for key, value := range in.Env {
			env[key] = value
		}
		env["SSH_USER"] = in.SSHUser
		env["SSH_PASSWORD"] = randomHex(12)
		env["SSH_PORT"] = strconv.Itoa(in.SSHPort)
	}
	spec := gamebox.Spec{
		EventID: t.EventID, TargetID: t.ID, Image: t.Image,
		InternalPort: t.InternalPort, HostPort: 0, Env: env,
		CPULimit: in.CPULimit, MemoryMB: int64(t.MemoryMb), PIDsLimit: int64(t.PidsLimit),
		NetworkName: network, Preflight: true,
		Name: fmt.Sprintf("awd-preflight-%d-%s", t.ID, randomHex(4)),
	}
	handle, err := p.Runtime.Create(ctx, spec)
	if err != nil {
		return append(checks, Check{Name: name + ":sandbox", OK: false, Message: err.Error()})
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// Preflight containers are excluded from ListEventContainers, so no
		// reconcile or teardown path will reap a container this remove misses.
		if err := p.Runtime.Remove(cleanup, handle); err != nil && !errors.Is(err, gamebox.ErrNotFound) {
			checks = append(checks, Check{Name: name + ":cleanup", OK: false, Message: err.Error()})
		}
	}()
	state, err := waitRunning(ctx, p.Runtime, handle, 15*time.Second)
	if err != nil {
		return append(checks, Check{Name: name + ":sandbox", OK: false, Message: withLogs(ctx, p.Runtime, handle, err.Error())})
	}
	checks = append(checks, Check{
		Name: name + ":sandbox", OK: true,
		Message: fmt.Sprintf("临时容器 %s 端口 %d", shortID(handle.ContainerID), state.HostPort),
	})

	if t.FlagDelivery == "file" {
		if !t.FlagFilePath.Valid || t.FlagFilePath.String == "" {
			return append(checks, Check{Name: name + ":flag", OK: false, Message: "缺少 flag_file_path"})
		}
		if err := p.Runtime.WriteFile(ctx, handle, t.FlagFilePath.String, []byte(flag+"\n")); err != nil {
			return append(checks, Check{Name: name + ":flag", OK: false, Message: withLogs(ctx, p.Runtime, handle, err.Error())})
		}
		checks = append(checks, Check{Name: name + ":flag", OK: true, Message: "已写入 Flag 文件"})
	}

	chk, err := checker.ForTarget(t, p.CheckerDir)
	if err != nil {
		return append(checks, Check{Name: name + ":checker", OK: false, Message: withLogs(ctx, p.Runtime, handle, err.Error())})
	}
	inInput := checker.Input{
		Host: p.Host, Port: int(state.HostPort), TeamID: 0, TeamName: "preflight",
		TargetName: t.Name, Round: 0, Flag: flag, Timeout: p.checkTimeout(),
	}
	if t.FlagDelivery == "checker" {
		if err := chk.Put(ctx, inInput); err != nil {
			return append(checks, Check{Name: name + ":put", OK: false, Message: withLogs(ctx, p.Runtime, handle, err.Error())})
		}
		checks = append(checks, Check{Name: name + ":put", OK: true, Message: "Checker 已注入 Flag"})
	}
	res := chk.Check(ctx, inInput)
	msg := fmt.Sprintf("%s: %s", res.Status, res.Message)
	if res.Status != checker.StatusOK {
		msg = withLogs(ctx, p.Runtime, handle, msg)
	}
	checks = append(checks, Check{
		Name: name + ":check", OK: res.Status == checker.StatusOK, Message: msg,
	})
	return checks
}

func (p DockerProbe) checkTimeout() time.Duration {
	if p.CheckTimeout > 0 {
		return p.CheckTimeout
	}
	return 10 * time.Second
}

func withLogs(ctx context.Context, rt gamebox.Runtime, handle gamebox.Handle, message string) string {
	logCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := rt.Logs(logCtx, handle, 20)
	if err != nil || strings.TrimSpace(out) == "" {
		return message
	}
	out = strings.TrimSpace(out)
	if len(out) > 1024 {
		out = out[len(out)-1024:]
	}
	return message + "；日志尾部: " + out
}

func waitRunning(ctx context.Context, rt gamebox.Runtime, handle gamebox.Handle, timeout time.Duration) (gamebox.State, error) {
	deadline := time.Now().Add(timeout)
	for {
		state, err := rt.Inspect(ctx, handle)
		if err != nil {
			return state, err
		}
		if state.Running {
			return state, nil
		}
		if state.Status == "exited" || state.Status == "dead" {
			return state, fmt.Errorf("容器已退出（状态 %s，exit %d）", state.Status, state.ExitCode)
		}
		if time.Now().After(deadline) {
			return state, fmt.Errorf("容器在 %s 内未进入运行状态", timeout)
		}
		select {
		case <-ctx.Done():
			return state, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func randomFlag() string {
	return "flag{" + randomHex(16) + "}"
}

func randomHex(n int) string {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw)
}

func shortDigest(digest string) string {
	if len(digest) > 19 {
		return digest[:19]
	}
	return digest
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
