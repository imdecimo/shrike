package gamebox

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
)

// DockerRuntime drives the local Docker Engine over its HTTP API. Containers
// are non-privileged, drop all capabilities and join a per-event bridge
// network; no host network and no docker socket are ever mounted.
type DockerRuntime struct {
	cli *client.Client
}

func NewDockerRuntime() (*DockerRuntime, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &DockerRuntime{cli: cli}, nil
}

func (d *DockerRuntime) Close() error { return d.cli.Close() }

func (d *DockerRuntime) Ping(ctx context.Context) error {
	_, err := d.cli.Ping(ctx)
	return err
}

func (d *DockerRuntime) EnsureImage(ctx context.Context, name string) (string, error) {
	info, _, err := d.cli.ImageInspectWithRaw(ctx, name)
	if err == nil {
		return info.ID, nil
	}
	if !client.IsErrNotFound(err) {
		return "", err
	}
	rc, err := d.cli.ImagePull(ctx, name, image.PullOptions{})
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	// Draining the pull stream is required for the pull to finish. A registry
	// error is surfaced by the follow-up inspect, not by io.Copy.
	_, _ = io.Copy(io.Discard, rc)
	info, _, err = d.cli.ImageInspectWithRaw(ctx, name)
	if err != nil {
		return "", fmt.Errorf("拉取镜像 %s 失败: %w", name, err)
	}
	return info.ID, nil
}

func eventNetworkName(eventID int64) string {
	return fmt.Sprintf("awd-evt-%d", eventID)
}

func (d *DockerRuntime) EnsureNetwork(ctx context.Context, eventID int64) (string, error) {
	name := eventNetworkName(eventID)
	if _, err := d.cli.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
		return name, nil
	} else if !client.IsErrNotFound(err) {
		return "", err
	}
	if _, err := d.cli.NetworkCreate(ctx, name, network.CreateOptions{
		Driver: "bridge",
		Labels: map[string]string{"awd.event": strconv.FormatInt(eventID, 10)},
	}); err != nil {
		// A concurrent ensure may have created it.
		if _, inspectErr := d.cli.NetworkInspect(ctx, name, network.InspectOptions{}); inspectErr == nil {
			return name, nil
		}
		return "", err
	}
	return name, nil
}

func (d *DockerRuntime) RemoveNetwork(ctx context.Context, eventID int64) error {
	err := d.cli.NetworkRemove(ctx, eventNetworkName(eventID))
	if client.IsErrNotFound(err) {
		return nil
	}
	return err
}

func (d *DockerRuntime) Create(ctx context.Context, spec Spec) (Handle, error) {
	if err := ValidateNetworkName(spec.NetworkName); err != nil {
		return Handle{}, err
	}
	port := nat.Port(fmt.Sprintf("%d/tcp", spec.InternalPort))
	hostPort := ""
	if spec.HostPort > 0 {
		hostPort = strconv.Itoa(int(spec.HostPort))
	}
	pids := spec.PIDsLimit
	cfg := &container.Config{
		Image:        spec.Image,
		Env:          envSlice(spec.Env),
		Labels:       spec.Labels(),
		ExposedPorts: nat.PortSet{port: struct{}{}},
	}
	if len(spec.Command) > 0 {
		cfg.Cmd = spec.Command
	}
	hostCfg := &container.HostConfig{
		PortBindings: nat.PortMap{
			port: []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: hostPort}},
		},
		NetworkMode:   container.NetworkMode(spec.NetworkName),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		Resources: container.Resources{
			NanoCPUs:  int64(math.Round(spec.CPULimit * 1e9)),
			Memory:    spec.MemoryMB << 20,
			PidsLimit: &pids,
		},
	}
	name := spec.ContainerName()
	info, err := d.cli.ContainerInspect(ctx, name)
	switch {
	case err == nil:
		// The name is deterministic per gamebox. A previous create that crashed
		// before its row recorded the container id leaves this name taken; the
		// retry would fail with "name already in use", so reclaim it.
		if rmErr := d.cli.ContainerRemove(ctx, info.ID, container.RemoveOptions{
			Force: true, RemoveVolumes: true,
		}); rmErr != nil && !client.IsErrNotFound(rmErr) {
			return Handle{}, rmErr
		}
	case !client.IsErrNotFound(err):
		return Handle{}, err
	}
	resp, err := d.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, name)
	if err != nil {
		return Handle{}, err
	}
	if err := d.cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		_ = d.cli.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
		return Handle{}, err
	}
	handle := Handle{ContainerID: resp.ID, InternalPort: spec.InternalPort, HostPort: spec.HostPort}
	if spec.HostPort == 0 {
		st, err := d.Inspect(ctx, handle)
		if err != nil {
			return handle, err
		}
		handle.HostPort = st.HostPort
	}
	return handle, nil
}

func (d *DockerRuntime) Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error) {
	if err := d.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
		return Handle{}, err
	}
	return d.Create(ctx, spec)
}

func (d *DockerRuntime) Stop(ctx context.Context, handle Handle) error {
	timeout := 10
	err := d.cli.ContainerStop(ctx, handle.ContainerID, container.StopOptions{Timeout: &timeout})
	if client.IsErrNotFound(err) {
		return ErrNotFound
	}
	return err
}

func (d *DockerRuntime) Remove(ctx context.Context, handle Handle) error {
	err := d.cli.ContainerRemove(ctx, handle.ContainerID, container.RemoveOptions{
		Force: true, RemoveVolumes: true,
	})
	if client.IsErrNotFound(err) {
		return ErrNotFound
	}
	return err
}

func (d *DockerRuntime) Inspect(ctx context.Context, handle Handle) (State, error) {
	info, err := d.cli.ContainerInspect(ctx, handle.ContainerID)
	if err != nil {
		if client.IsErrNotFound(err) {
			return State{}, ErrNotFound
		}
		return State{}, err
	}
	st := State{ContainerID: info.ID}
	if info.State != nil {
		st.Running = info.State.Running
		st.Status = info.State.Status
		st.ExitCode = info.State.ExitCode
	}
	if handle.InternalPort > 0 && info.NetworkSettings != nil {
		port := nat.Port(fmt.Sprintf("%d/tcp", handle.InternalPort))
		if bindings := info.NetworkSettings.Ports[port]; len(bindings) > 0 {
			if p, err := strconv.Atoi(bindings[0].HostPort); err == nil {
				st.HostPort = int32(p)
			}
		}
	}
	return st, nil
}

func (d *DockerRuntime) WriteFile(ctx context.Context, handle Handle, target string, content []byte) error {
	cleaned := path.Clean(target)
	if !strings.HasPrefix(cleaned, "/") || cleaned == "/" {
		return fmt.Errorf("容器内路径必须是绝对文件路径: %q", target)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if dir := path.Dir(cleaned); dir != "/" {
		cur := ""
		for _, part := range strings.Split(strings.TrimPrefix(dir, "/"), "/") {
			if part == "" {
				continue
			}
			cur += "/" + part
			if err := tw.WriteHeader(&tar.Header{
				Name: strings.TrimPrefix(cur, "/"), Mode: 0o755, Typeflag: tar.TypeDir,
			}); err != nil {
				return err
			}
		}
	}
	if err := tw.WriteHeader(&tar.Header{
		Name: strings.TrimPrefix(cleaned, "/"), Mode: 0o644,
		Size: int64(len(content)), Typeflag: tar.TypeReg,
	}); err != nil {
		return err
	}
	if _, err := tw.Write(content); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return d.cli.CopyToContainer(ctx, handle.ContainerID, "/", &buf, container.CopyToContainerOptions{})
}

func (d *DockerRuntime) ListEventContainers(ctx context.Context, eventID int64) ([]ContainerRef, error) {
	list, err := d.cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", fmt.Sprintf("awd.event=%d", eventID))),
	})
	if err != nil {
		return nil, err
	}
	out := make([]ContainerRef, 0, len(list))
	for _, c := range list {
		// Preflight probes carry the event label but are not gameboxes; they
		// must never surface as reconcile orphans.
		if c.Labels[labelPreflight] == "true" {
			continue
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, ContainerRef{ID: c.ID, Name: name, State: c.State})
	}
	return out, nil
}

func (d *DockerRuntime) Logs(ctx context.Context, handle Handle, tail int) (string, error) {
	if tail <= 0 {
		tail = 20
	}
	rc, err := d.cli.ContainerLogs(ctx, handle.ContainerID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, io.LimitReader(rc, 8<<10)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func envSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

var _ Runtime = (*DockerRuntime)(nil)
