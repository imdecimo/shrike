package gamebox

import (
	"context"
	"fmt"
	"sync"
)

// Fake is an in-memory Runtime for service and handler tests. Containers are
// identified by a counter, not by Docker, so tests never need a daemon.
type Fake struct {
	mu         sync.Mutex
	next       int
	images     map[string]string
	networks   map[int64]string
	boxes      map[string]State
	specs      map[string]Spec
	files      map[string]map[string][]byte
	CreateErr  error
	ImageErr   error
	NetworkErr error
	CreateCall int
}

func NewFake() *Fake {
	return &Fake{
		images:   map[string]string{},
		networks: map[int64]string{},
		boxes:    map[string]State{},
		specs:    map[string]Spec{},
		files:    map[string]map[string][]byte{},
	}
}

func (f *Fake) EnsureImage(_ context.Context, image string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ImageErr != nil {
		return "", f.ImageErr
	}
	if digest, ok := f.images[image]; ok {
		return digest, nil
	}
	digest := "sha256:fake-" + image
	f.images[image] = digest
	return digest, nil
}

func (f *Fake) EnsureNetwork(_ context.Context, eventID int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NetworkErr != nil {
		return "", f.NetworkErr
	}
	name := fmt.Sprintf("awd-evt-%d", eventID)
	f.networks[eventID] = name
	return name, nil
}

func (f *Fake) RemoveNetwork(_ context.Context, eventID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.networks, eventID)
	return nil
}

func (f *Fake) Create(_ context.Context, spec Spec) (Handle, error) {
	if err := ValidateNetworkName(spec.NetworkName); err != nil {
		return Handle{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CreateErr != nil {
		return Handle{}, f.CreateErr
	}
	f.next++
	f.CreateCall++
	id := fmt.Sprintf("fake-%d", f.next)
	name := spec.ContainerName()
	for existingID, existing := range f.specs {
		if existing.ContainerName() == name {
			delete(f.boxes, existingID)
			delete(f.specs, existingID)
			delete(f.files, existingID)
		}
	}
	hostPort := spec.HostPort
	if hostPort == 0 {
		hostPort = int32(40000 + f.next)
	}
	sshHostPort := int32(0)
	if spec.SSHInternalPort > 0 {
		sshHostPort = spec.SSHHostPort
		if sshHostPort == 0 {
			sshHostPort = int32(45000 + f.next)
		}
	}
	f.boxes[id] = State{
		ContainerID: id, Running: true, Status: "running",
		HostPort: hostPort, SSHHostPort: sshHostPort,
	}
	f.specs[id] = spec
	return Handle{
		ContainerID: id, InternalPort: spec.InternalPort, HostPort: hostPort,
		SSHInternalPort: spec.SSHInternalPort, SSHHostPort: sshHostPort,
	}, nil
}

func (f *Fake) Reset(ctx context.Context, handle Handle, spec Spec) (Handle, error) {
	if _, err := f.Inspect(ctx, handle); err != nil {
		return Handle{}, err
	}
	if err := f.Remove(ctx, handle); err != nil {
		return Handle{}, err
	}
	return f.Create(ctx, spec)
}

func (f *Fake) Stop(_ context.Context, handle Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[handle.ContainerID]
	if !ok {
		return ErrNotFound
	}
	st.Running = false
	st.Status = "exited"
	f.boxes[handle.ContainerID] = st
	return nil
}

func (f *Fake) Remove(_ context.Context, handle Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.boxes[handle.ContainerID]; !ok {
		return ErrNotFound
	}
	delete(f.boxes, handle.ContainerID)
	delete(f.specs, handle.ContainerID)
	delete(f.files, handle.ContainerID)
	return nil
}

func (f *Fake) Inspect(_ context.Context, handle Handle) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[handle.ContainerID]
	if !ok {
		return State{}, ErrNotFound
	}
	return st, nil
}

func (f *Fake) WriteFile(_ context.Context, handle Handle, path string, content []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.boxes[handle.ContainerID]; !ok {
		return ErrNotFound
	}
	if f.files[handle.ContainerID] == nil {
		f.files[handle.ContainerID] = map[string][]byte{}
	}
	cp := append([]byte(nil), content...)
	f.files[handle.ContainerID][path] = cp
	return nil
}

func (f *Fake) ListEventContainers(_ context.Context, eventID int64) ([]ContainerRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ContainerRef
	for id, st := range f.boxes {
		spec, ok := f.specs[id]
		if !ok || spec.EventID != eventID || spec.Preflight {
			continue
		}
		out = append(out, ContainerRef{ID: id, Name: spec.ContainerName(), State: st.Status})
	}
	return out, nil
}

func (f *Fake) Logs(_ context.Context, _ Handle, _ int) (string, error) {
	return "", nil
}

func (f *Fake) File(containerID, path string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.files[containerID][path]...)
}

// SpecFor returns the spec the fake captured for a container. Tests use it to
// inspect what would have been handed to Docker.
func (f *Fake) SpecFor(containerID string) (Spec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	spec, ok := f.specs[containerID]
	return spec, ok
}

func (f *Fake) SetHostPort(containerID string, port int32) error {
	return f.SetPorts(containerID, port, 0)
}

func (f *Fake) SetSSHHostPort(containerID string, port int32) error {
	return f.SetPorts(containerID, 0, port)
}

func (f *Fake) SetPorts(containerID string, hostPort, sshHostPort int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.boxes[containerID]
	if !ok {
		return ErrNotFound
	}
	if hostPort > 0 {
		st.HostPort = hostPort
	}
	if sshHostPort > 0 {
		st.SSHHostPort = sshHostPort
	}
	f.boxes[containerID] = st
	return nil
}

func (f *Fake) RemoveContainer(containerID string) error {
	return f.Remove(context.Background(), Handle{ContainerID: containerID})
}

func (f *Fake) CreateCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.CreateCall
}

var _ Runtime = (*Fake)(nil)
