package gamebox

import (
	"context"
	"errors"
	"testing"
)

func testSpec() Spec {
	return Spec{
		GameboxID: 1, EventID: 10, TeamID: 20, TargetID: 30,
		Image: "nginx:latest", InternalPort: 80, HostPort: 46000,
		Env: map[string]string{"A": "b"}, CPULimit: 1, MemoryMB: 512, PIDsLimit: 256,
		NetworkName: "awd-evt-10",
	}
}

func TestFakeLifecycle(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	network, err := f.EnsureNetwork(ctx, 10)
	if err != nil || network == "" {
		t.Fatalf("EnsureNetwork = %q, %v", network, err)
	}
	if _, err := f.EnsureImage(ctx, "nginx:latest"); err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	h, err := f.Create(ctx, testSpec())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.ContainerID == "" || h.HostPort != 46000 {
		t.Fatalf("handle = %+v", h)
	}
	st, err := f.Inspect(ctx, h)
	if err != nil || !st.Running || st.Status != "running" {
		t.Fatalf("Inspect = %+v, %v", st, err)
	}
	if err := f.Stop(ctx, h); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st, err = f.Inspect(ctx, h)
	if err != nil || st.Running {
		t.Fatalf("Inspect after stop = %+v, %v", st, err)
	}
	if err := f.Remove(ctx, h); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := f.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Inspect after remove error = %v, want ErrNotFound", err)
	}
}

func TestFakeResetReplacesContainerAndReusesPort(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	spec := testSpec()
	h, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	next, err := f.Reset(ctx, h, spec)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if next.ContainerID == h.ContainerID {
		t.Fatalf("Reset reused container id %q", h.ContainerID)
	}
	if next.HostPort != spec.HostPort {
		t.Fatalf("Reset port = %d, want %d", next.HostPort, spec.HostPort)
	}
	if _, err := f.Inspect(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old container still inspectable: %v", err)
	}
}

func TestFakeRejectsUnsafeNetworkNames(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"", "host", "none", "default", "container:abc", "bridge"} {
		spec := testSpec()
		spec.NetworkName = name
		if _, err := NewFake().Create(ctx, spec); err == nil {
			t.Fatalf("Create accepted network name %q", name)
		}
	}
}

func TestValidateNetworkNameAcceptsEventNetwork(t *testing.T) {
	if err := ValidateNetworkName("awd-evt-42"); err != nil {
		t.Fatalf("ValidateNetworkName = %v", err)
	}
}

func TestFakeCreateAndImageFailures(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.CreateErr = errors.New("docker down")
	if _, err := f.Create(ctx, testSpec()); err == nil {
		t.Fatalf("Create should fail")
	}
	f.CreateErr = nil
	f.ImageErr = errors.New("pull denied")
	if _, err := f.EnsureImage(ctx, "private:latest"); err == nil {
		t.Fatalf("EnsureImage should fail")
	}
}

func TestFakeWriteFileAndList(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	spec := testSpec()
	h, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := f.WriteFile(ctx, h, "/flag", []byte("flag{test}")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := string(f.File(h.ContainerID, "/flag")); got != "flag{test}" {
		t.Fatalf("file = %q", got)
	}
	list, err := f.ListEventContainers(ctx, 10)
	if err != nil || len(list) != 1 || list[0].ID != h.ContainerID {
		t.Fatalf("ListEventContainers = %+v, %v", list, err)
	}
}

func TestFakeCreateReplacesContainerWithSameName(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	spec := testSpec()
	first, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if err := f.WriteFile(ctx, first, "/flag", []byte("flag{old}")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	second, err := f.Create(ctx, spec)
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if second.ContainerID == first.ContainerID {
		t.Fatalf("Create reused container id %q", first.ContainerID)
	}
	if _, err := f.Inspect(ctx, first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old container still inspectable: %v", err)
	}
	if _, ok := f.files[first.ContainerID]; ok {
		t.Fatalf("old container files survived replacement")
	}
	list, err := f.ListEventContainers(ctx, 10)
	if err != nil {
		t.Fatalf("ListEventContainers: %v", err)
	}
	if len(list) != 1 || list[0].ID != second.ContainerID {
		t.Fatalf("ListEventContainers = %+v, want only %q", list, second.ContainerID)
	}
}

func TestFakeListEventContainersExcludesPreflight(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	game, err := f.Create(ctx, testSpec())
	if err != nil {
		t.Fatalf("Create game: %v", err)
	}
	preflight := testSpec()
	preflight.Preflight = true
	preflight.Name = "awd-evt-10-preflight"
	if _, err := f.Create(ctx, preflight); err != nil {
		t.Fatalf("Create preflight: %v", err)
	}
	list, err := f.ListEventContainers(ctx, 10)
	if err != nil {
		t.Fatalf("ListEventContainers: %v", err)
	}
	if len(list) != 1 || list[0].ID != game.ContainerID {
		t.Fatalf("ListEventContainers = %+v, want only %q", list, game.ContainerID)
	}
}
