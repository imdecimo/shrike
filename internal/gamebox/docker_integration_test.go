package gamebox

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestDockerLifecycleIntegration(t *testing.T) {
	if os.Getenv("TEST_DOCKER") == "" {
		t.Skip("TEST_DOCKER not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rt, err := NewDockerRuntime()
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer func() { _ = rt.Close() }()
	if err := rt.Ping(ctx); err != nil {
		t.Skipf("docker engine unavailable: %v", err)
	}
	imageName := os.Getenv("TEST_DOCKER_IMAGE")
	if imageName == "" {
		imageName = "busybox:1.36"
	}
	if _, err := rt.EnsureImage(ctx, imageName); err != nil {
		t.Skipf("test image unavailable: %v", err)
	}

	eventID := time.Now().UnixNano()
	network, err := rt.EnsureNetwork(ctx, eventID)
	if err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	t.Cleanup(func() {
		_ = rt.RemoveNetwork(context.Background(), eventID)
	})

	spec := Spec{
		EventID: eventID, TeamID: 1, TargetID: 1, GameboxID: 1,
		Image: imageName, InternalPort: 80, HostPort: 0,
		Env: map[string]string{"PREFLIGHT": "1"}, CPULimit: 0.5,
		MemoryMB: 64, PIDsLimit: 64, NetworkName: network,
		Command: []string{"sleep", "600"}, Preflight: true,
	}
	h, err := rt.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() { _ = rt.Remove(context.Background(), h) }()
	st, err := rt.Inspect(ctx, h)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !st.Running || st.HostPort == 0 {
		t.Fatalf("state = %+v, want running with host port", st)
	}
	if _, err := rt.Logs(ctx, h, 10); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if err := rt.WriteFile(ctx, h, "/tmp/flag", []byte("flag{test}")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := rt.Stop(ctx, h); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st, err = rt.Inspect(ctx, h)
	if err != nil || st.Running {
		t.Fatalf("after stop = %+v, %v", st, err)
	}
	if err := rt.Remove(ctx, h); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := rt.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after remove = %v, want ErrNotFound", err)
	}
}
