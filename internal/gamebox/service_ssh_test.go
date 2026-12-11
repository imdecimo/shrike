package gamebox

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/storetest"
)

func seedSSHTarget(t *testing.T, pool *pgxpool.Pool, eventID int64, enabled bool) int64 {
	t.Helper()
	var sshPort any
	if enabled {
		sshPort = 22
	}
	var targetID int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled, ssh_enabled, ssh_port, ssh_user)
		 VALUES ($1, 'sshd', 'ubuntu:latest', 80, true, $2, $3, 'ctf') RETURNING id`,
		eventID, enabled, sshPort).Scan(&targetID); err != nil {
		t.Fatalf("insert ssh target: %v", err)
	}
	return targetID
}

// seedSSHServiceEvent creates an event whose only target has SSH enabled.
func seedSSHServiceEvent(t *testing.T, pool *pgxpool.Pool, status string) (eventID, targetID int64) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO events (name, screen_token, status) VALUES ('m2ssh', gen_random_uuid()::text, $1) RETURNING id`,
		status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	return eventID, seedSSHTarget(t, pool, eventID, true)
}

func TestProvisionInjectsSSHCredentials(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19300, End: 19310})
	box := provisionOneBox(t, svc, eventID)

	spec, ok := fake.SpecFor(box.ContainerID)
	if !ok {
		t.Fatalf("fake has no spec for %s", box.ContainerID)
	}
	if spec.SSHInternalPort != 22 {
		t.Fatalf("SSHInternalPort = %d, want 22", spec.SSHInternalPort)
	}
	if spec.SSHHostPort < 19300 || spec.SSHHostPort > 19310 {
		t.Fatalf("SSHHostPort = %d, want a port from the pool", spec.SSHHostPort)
	}
	if spec.SSHHostPort == spec.HostPort {
		t.Fatalf("service and SSH share host port %d", spec.HostPort)
	}
	password := spec.Env["SSH_PASSWORD"]
	if len(password) != 24 {
		t.Fatalf("SSH_PASSWORD = %q, want 24 chars", password)
	}
	if spec.Env["SSH_USER"] != "ctf" {
		t.Fatalf("SSH_USER = %q, want ctf", spec.Env["SSH_USER"])
	}
	if spec.Env["SSH_PORT"] != "22" {
		t.Fatalf("SSH_PORT = %q, want 22", spec.Env["SSH_PORT"])
	}

	var sshHostPort *int32
	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_host_port, ssh_password_ciphertext FROM gameboxes WHERE id=$1`,
		box.ID).Scan(&sshHostPort, &ciphertext); err != nil {
		t.Fatalf("load gamebox ssh columns: %v", err)
	}
	if sshHostPort == nil || *sshHostPort != spec.SSHHostPort {
		t.Fatalf("ssh_host_port = %v, want %d", sshHostPort, spec.SSHHostPort)
	}
	got, err := testCredentials.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("decrypt stored ciphertext: %v", err)
	}
	if got != password {
		t.Fatalf("stored password = %q, want container env password %q", got, password)
	}
}

func TestProvisionWithoutSSHHasNoCredential(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19320, End: 19330})
	box := provisionOneBox(t, svc, eventID)

	spec, ok := fake.SpecFor(box.ContainerID)
	if !ok {
		t.Fatalf("fake has no spec for %s", box.ContainerID)
	}
	if spec.SSHInternalPort != 0 || spec.SSHHostPort != 0 {
		t.Fatalf("ssh ports = %d/%d, want 0/0", spec.SSHInternalPort, spec.SSHHostPort)
	}
	for _, key := range []string{"SSH_USER", "SSH_PASSWORD", "SSH_PORT"} {
		if _, ok := spec.Env[key]; ok {
			t.Fatalf("env %s set on a target without SSH", key)
		}
	}

	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_password_ciphertext FROM gameboxes WHERE id=$1`, box.ID).Scan(&ciphertext); err != nil {
		t.Fatalf("load gamebox ssh ciphertext: %v", err)
	}
	if ciphertext != nil {
		t.Fatalf("ssh_password_ciphertext = %x, want NULL", ciphertext)
	}
}

func TestResetRotatesSSHPassword(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19340, End: 19350})
	before := provisionOneBox(t, svc, eventID)
	firstSpec, _ := fake.SpecFor(before.ContainerID)
	first := firstSpec.Env["SSH_PASSWORD"]
	if first == "" {
		t.Fatal("first provision has no SSH_PASSWORD")
	}

	res, err := svc.Reset(context.Background(), before.ID, nil)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	secondSpec, ok := fake.SpecFor(res.ContainerID)
	if !ok {
		t.Fatalf("fake has no spec for %s", res.ContainerID)
	}
	second := secondSpec.Env["SSH_PASSWORD"]
	if second == "" {
		t.Fatal("reset provision has no SSH_PASSWORD")
	}
	if second == first {
		t.Fatal("reset reused the old SSH password")
	}

	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_password_ciphertext FROM gameboxes WHERE id=$1`, before.ID).Scan(&ciphertext); err != nil {
		t.Fatalf("load gamebox ssh ciphertext: %v", err)
	}
	got, err := testCredentials.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("decrypt stored ciphertext: %v", err)
	}
	if got != second {
		t.Fatalf("stored password = %q, want rotated password %q", got, second)
	}
}

func TestProvisionKeepsPasswordForAlreadyRunningContainer(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19380, End: 19390})
	box := provisionOneBox(t, svc, eventID)
	before, _ := fake.SpecFor(box.ContainerID)

	created, err := svc.provisionOne(context.Background(), box.ID)
	if err != nil {
		t.Fatalf("provisionOne on a running box: %v", err)
	}
	if created {
		t.Fatal("provisionOne recreated an already running container")
	}
	after, ok := fake.SpecFor(box.ContainerID)
	if !ok {
		t.Fatalf("fake has no spec for %s", box.ContainerID)
	}
	if after.Env["SSH_PASSWORD"] != before.Env["SSH_PASSWORD"] {
		t.Fatalf("SSH_PASSWORD changed: %q -> %q", before.Env["SSH_PASSWORD"], after.Env["SSH_PASSWORD"])
	}

	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_password_ciphertext FROM gameboxes WHERE id=$1`, box.ID).Scan(&ciphertext); err != nil {
		t.Fatalf("load gamebox ssh ciphertext: %v", err)
	}
	got, err := testCredentials.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("decrypt stored ciphertext: %v", err)
	}
	if got != before.Env["SSH_PASSWORD"] {
		t.Fatalf("stored password = %q, want %q", got, before.Env["SSH_PASSWORD"])
	}
}

func TestSSHCredentialForRunningBox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19520, End: 19530})
	box := provisionOneBox(t, svc, eventID)
	spec, _ := fake.SpecFor(box.ContainerID)

	cred, err := svc.SSHCredential(context.Background(), box.ID)
	if err != nil {
		t.Fatalf("SSHCredential: %v", err)
	}
	if cred.Username != "ctf" || cred.Password != spec.Env["SSH_PASSWORD"] {
		t.Fatalf("credential = %+v, want user ctf and the container password", cred)
	}
	if cred.Port != spec.SSHHostPort || cred.Port == 0 {
		t.Fatalf("credential port = %d, spec ssh port = %d", cred.Port, spec.SSHHostPort)
	}
}

func TestSSHCredentialUnavailableWhenNotRunning(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	svc := newTestService(pool, NewFake(), PortPool{Start: 19540, End: 19550})
	box := provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='stopped' WHERE id=$1`, box.ID); err != nil {
		t.Fatalf("mark stopped: %v", err)
	}
	if _, err := svc.SSHCredential(context.Background(), box.ID); !errors.Is(err, ErrSSHUnavailable) {
		t.Fatalf("SSHCredential err = %v, want ErrSSHUnavailable", err)
	}
}

func TestSSHCredentialUnavailableWithoutSSHTarget(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	svc := newTestService(pool, NewFake(), PortPool{Start: 19560, End: 19570})
	box := provisionOneBox(t, svc, eventID)
	if _, err := svc.SSHCredential(context.Background(), box.ID); !errors.Is(err, ErrSSHUnavailable) {
		t.Fatalf("SSHCredential err = %v, want ErrSSHUnavailable", err)
	}
}

func TestSSHCredentialDecryptFailureIsReported(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	svc := newTestService(pool, NewFake(), PortPool{Start: 19580, End: 19590})
	box := provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET ssh_password_ciphertext='broken' WHERE id=$1`, box.ID); err != nil {
		t.Fatalf("corrupt ciphertext: %v", err)
	}
	_, err := svc.SSHCredential(context.Background(), box.ID)
	if err == nil || errors.Is(err, ErrSSHUnavailable) {
		t.Fatalf("SSHCredential err = %v, want a decrypt failure", err)
	}
}

func TestProvisionCreateFailureLeavesNoSSHCiphertext(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	fake.CreateErr = errors.New("docker create failed")
	svc := newTestService(pool, fake, PortPool{Start: 19360, End: 19370})
	if _, err := svc.Provision(context.Background(), eventID); err == nil {
		t.Fatal("Provision must fail when Create fails")
	}

	var status string
	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT status, ssh_password_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).
		Scan(&status, &ciphertext); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	if status != "error" {
		t.Fatalf("status = %q, want error", status)
	}
	if ciphertext != nil {
		t.Fatalf("failed create persisted ssh_password_ciphertext = %x", ciphertext)
	}
}
