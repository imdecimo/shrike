package gamebox

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var ErrNotFound = errors.New("gamebox: 容器不存在")

const labelPreflight = "awd.preflight"

// ValidateNetworkName keeps a caller-supplied Spec from escaping the per-event
// bridge. Every gamebox creation path joins the name returned by EnsureNetwork,
// so only awd-evt-* networks are legitimate; host, none, default and
// container:* would bypass the event's isolation entirely.
func ValidateNetworkName(name string) error {
	switch {
	case name == "":
		return errors.New("gamebox: 网络名称不能为空")
	case name == "host", name == "none", name == "default":
		return fmt.Errorf("gamebox: 禁止使用网络 %q", name)
	case strings.HasPrefix(name, "container:"):
		return fmt.Errorf("gamebox: 禁止共享容器网络 %q", name)
	case !strings.HasPrefix(name, "awd-evt-"):
		return fmt.Errorf("gamebox: 网络名称必须以 awd-evt- 开头: %q", name)
	}
	return nil
}

type Spec struct {
	GameboxID    int64
	EventID      int64
	TeamID       int64
	TargetID     int64
	Image        string
	InternalPort int32
	HostPort     int32 // 0 means Docker-assigned; used by preflight
	// SSHInternalPort is the port sshd listens on inside the container; 0 when
	// the target does not enable SSH. SSHHostPort is the published host port
	// and stays 0 until the SSH port is allocated.
	SSHInternalPort int32
	SSHHostPort     int32
	Env             map[string]string
	CPULimit        float64
	MemoryMB        int64
	PIDsLimit       int64
	NetworkName     string
	Name            string
	Command         []string
	Preflight       bool
}

func (s Spec) ContainerName() string {
	if s.Name != "" {
		return s.Name
	}
	return fmt.Sprintf("awd-evt-%d-t%d-tg%d", s.EventID, s.TeamID, s.TargetID)
}

func (s Spec) Labels() map[string]string {
	labels := map[string]string{
		"awd.event":  fmt.Sprintf("%d", s.EventID),
		"awd.team":   fmt.Sprintf("%d", s.TeamID),
		"awd.target": fmt.Sprintf("%d", s.TargetID),
	}
	if s.GameboxID > 0 {
		labels["awd.gamebox"] = fmt.Sprintf("%d", s.GameboxID)
	}
	if s.Preflight {
		labels[labelPreflight] = "true"
	}
	return labels
}

type Handle struct {
	ContainerID  string
	InternalPort int32
	HostPort     int32
	// SSHInternalPort/SSHHostPort mirror Spec and are 0 when the target does
	// not publish SSH.
	SSHInternalPort int32
	SSHHostPort     int32
}

type State struct {
	ContainerID string
	Running     bool
	Status      string
	ExitCode    int
	HostPort    int32
	SSHHostPort int32
}

type ContainerRef struct {
	ID    string
	Name  string
	State string
}

// Orchestrator is the design-spec contract. Reset takes Spec because a real
// reset recreates the container (image, port, limits); restarting the old
// container would not undo a compromise.
type Orchestrator interface {
	Create(ctx context.Context, spec Spec) (Handle, error)
	Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error)
	Stop(ctx context.Context, handle Handle) error
	Remove(ctx context.Context, handle Handle) error
	Inspect(ctx context.Context, handle Handle) (State, error)
}

type Runtime interface {
	Orchestrator
	EnsureImage(ctx context.Context, image string) (digest string, err error)
	EnsureNetwork(ctx context.Context, eventID int64) (name string, err error)
	RemoveNetwork(ctx context.Context, eventID int64) error
	WriteFile(ctx context.Context, handle Handle, path string, content []byte) error
	ListEventContainers(ctx context.Context, eventID int64) ([]ContainerRef, error)
	Logs(ctx context.Context, handle Handle, tail int) (string, error)
}
