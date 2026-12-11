package gamebox

import (
	"slices"
	"testing"
)

func TestSSHCapabilitiesOnlyForSSHBoxes(t *testing.T) {
	want := []string{
		"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETUID", "SETGID",
		"SYS_CHROOT", "KILL", "NET_BIND_SERVICE",
	}
	got := capabilitiesFor(Spec{InternalPort: 80, SSHInternalPort: 22})
	if !slices.Equal(got, want) {
		t.Fatalf("SSH capabilities = %v, want %v", got, want)
	}
	if !slices.Contains(got, "SYS_CHROOT") {
		t.Fatal("ssh capabilities must include SYS_CHROOT")
	}
	if slices.Contains(got, "SYS_ADMIN") {
		t.Fatal("ssh capabilities must not include SYS_ADMIN")
	}

	if caps := capabilitiesFor(Spec{InternalPort: 80}); caps != nil {
		t.Fatalf("non-SSH capabilities = %v, want nil", caps)
	}

	got[0] = "MUTATED"
	if fresh := capabilitiesFor(Spec{SSHInternalPort: 22}); fresh[0] != "CHOWN" {
		t.Fatalf("capabilitiesFor returned shared storage: %v", fresh)
	}
}
