package preflight

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func newPreflightEvent(t *testing.T, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO events (name, screen_token) VALUES ($1, 'screen-token') RETURNING id`, name).Scan(&id); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	return id
}

func insertPreflightTarget(t *testing.T, pool *pgxpool.Pool, eventID int64, name string, enabled bool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled) VALUES ($1, $2, 'nginx:latest', 8080, $3)`,
		eventID, name, enabled); err != nil {
		t.Fatalf("insert target: %v", err)
	}
}

func insertPreflightTeam(t *testing.T, pool *pgxpool.Pool, eventID int64, name, inviteCode, status string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1, $2, $3, $4)`,
		eventID, name, inviteCode, status); err != nil {
		t.Fatalf("insert team: %v", err)
	}
}

func findCheck(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, checks)
	return Check{}
}

func TestRunReportsMissingTargetsAndTeams(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")

	runner := Runner{Queries: q, PublicHost: "127.0.0.1"}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if AllOK(checks) {
		t.Fatalf("expected failed preflight without targets and teams, got %+v", checks)
	}
	if got := findCheck(t, checks, "public_host"); !got.OK {
		t.Fatalf("public_host check = %+v, want ok", got)
	}
	if got := findCheck(t, checks, "targets"); got.OK {
		t.Fatalf("targets check = %+v, want not ok", got)
	}
	if got := findCheck(t, checks, "teams"); got.OK {
		t.Fatalf("teams check = %+v, want not ok", got)
	}
}

func TestRunPassesWithTargetAndApprovedTeam(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")
	insertPreflightTarget(t, pool, eventID, "web", true)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{
		Queries: q, PublicHost: "ctf.example.com",
		ValidateTarget: func(db.Target) []FieldError { return nil },
	}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !AllOK(checks) {
		t.Fatalf("expected passing preflight, got %+v", checks)
	}
	if got := findCheck(t, checks, "target:web"); !got.OK || got.Message != "ok" {
		t.Fatalf("target:web check = %+v, want ok", got)
	}
	if got := findCheck(t, checks, "teams"); !got.OK {
		t.Fatalf("teams check = %+v, want ok", got)
	}
}

func TestRunWarnsWhenTargetDeliversNoFlag(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled, flag_delivery)
		 VALUES ($1, 'quiet', 'nginx:latest', 8080, true, 'none')`, eventID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled, flag_delivery)
		 VALUES ($1, 'off', 'nginx:latest', 8080, false, 'none')`, eventID); err != nil {
		t.Fatalf("insert disabled target: %v", err)
	}
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{Queries: q, PublicHost: "ctf.example.com"}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// A missing flag is only a warning: the report still passes.
	if !AllOK(checks) {
		t.Fatalf("flag_delivery=none must not fail preflight, got %+v", checks)
	}
	got := findCheck(t, checks, "target:quiet:flag_delivery")
	if !got.OK || !got.Warning {
		t.Fatalf("target:quiet:flag_delivery check = %+v, want ok warning", got)
	}
	if !strings.Contains(got.Message, "未交付") {
		t.Fatalf("warning message = %q, want it to mention undelivered flags", got.Message)
	}
	// Disabled targets are skipped entirely, warning included.
	for _, c := range checks {
		if strings.HasPrefix(c.Name, "target:off") {
			t.Fatalf("disabled target must not be checked, got %+v", checks)
		}
	}
}

func TestRunReportsTargetValidationErrors(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")
	insertPreflightTarget(t, pool, eventID, "web", true)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{
		Queries: q, PublicHost: "ctf.example.com",
		ValidateTarget: func(db.Target) []FieldError {
			return []FieldError{{Field: "image", Message: "镜像不能为空"}}
		},
	}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if AllOK(checks) {
		t.Fatalf("expected failed preflight, got %+v", checks)
	}
	got := findCheck(t, checks, "target:web")
	if got.OK || !strings.Contains(got.Message, "image") {
		t.Fatalf("target:web check = %+v, want image field error", got)
	}
}

func TestRunSkipsValidationWithoutValidator(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")
	insertPreflightTarget(t, pool, eventID, "web", true)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	// Task 3 wires a nil validator; Task 7 injects the real one. Nil must mean
	// "skip target validation", not "fail every target".
	runner := Runner{Queries: q, PublicHost: "ctf.example.com"}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !AllOK(checks) {
		t.Fatalf("nil validator must not fail targets, got %+v", checks)
	}
}

func TestRunRequiresPublicHost(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")

	runner := Runner{Queries: q}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := findCheck(t, checks, "public_host"); got.OK {
		t.Fatalf("public_host check = %+v, want not ok", got)
	}
}

func TestRunSkipsDisabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "M1 Event")
	insertPreflightTarget(t, pool, eventID, "disabled", false)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{Queries: q, PublicHost: "ctf.example.com"}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, c := range checks {
		if c.Name == "target:disabled" {
			t.Fatalf("disabled target must not be checked, got %+v", checks)
		}
	}
}

func TestRunRejectsArchivedEvent(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "Archived")
	if _, err := pool.Exec(context.Background(), `UPDATE events SET status='archived' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("archive event: %v", err)
	}

	runner := Runner{Queries: q, PublicHost: "ctf.example.com"}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if AllOK(checks) {
		t.Fatalf("archived event must fail preflight, got %+v", checks)
	}
	if got := findCheck(t, checks, "event_status"); got.OK {
		t.Fatalf("event_status check = %+v, want not ok", got)
	}
}

func TestAllOK(t *testing.T) {
	if !AllOK(nil) {
		t.Fatal("AllOK(nil) must be true")
	}
	if !AllOK([]Check{{Name: "a", OK: true}, {Name: "b", OK: true}}) {
		t.Fatal("AllOK(all true) must be true")
	}
	if AllOK([]Check{{Name: "a", OK: true}, {Name: "b", OK: false}}) {
		t.Fatal("AllOK(with false) must be false")
	}
}

func TestRunFailsWithOnlyDisabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "Only Disabled")
	insertPreflightTarget(t, pool, eventID, "off", false)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{Queries: q, PublicHost: "ctf.example.com",
		ValidateTarget: func(db.Target) []FieldError { return nil }}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := findCheck(t, checks, "targets")
	if got.OK {
		t.Fatalf("targets check = %+v, want failure with zero enabled targets", got)
	}
	if !strings.Contains(got.Message, "启用") {
		t.Fatalf("targets message = %q, want it to mention enabled targets", got.Message)
	}
}

type stubProbe struct {
	checks []Check
}

func (s stubProbe) CheckTarget(context.Context, db.Target) []Check { return s.checks }

func TestRunnerIncludesProbeChecks(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('probe', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1,'web','nginx:latest',80)`,
		eventID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,'Blue','inv','approved')`,
		eventID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	runner := Runner{
		Queries: q, PublicHost: "127.0.0.1",
		ValidateTarget: func(db.Target) []FieldError { return nil },
		Probe: stubProbe{checks: []Check{
			{Name: "target:web:image", OK: true, Message: "sha256:fake"},
			{Name: "target:web:check", OK: false, Message: "down"},
		}},
	}
	checks, err := runner.Run(ctx, eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if AllOK(checks) {
		t.Fatalf("report should fail because probe check is down: %+v", checks)
	}
	seen := map[string]bool{}
	for _, c := range checks {
		seen[c.Name] = true
	}
	if !seen["target:web:image"] || !seen["target:web:check"] {
		t.Fatalf("probe checks missing: %v", seen)
	}
}

func TestRunValidatesOnlyEnabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	eventID := newPreflightEvent(t, pool, "Enabled Only")
	insertPreflightTarget(t, pool, eventID, "good", true)
	insertPreflightTarget(t, pool, eventID, "bad", true)
	insertPreflightTarget(t, pool, eventID, "off", false)
	insertPreflightTeam(t, pool, eventID, "team1", "invite-1", "approved")

	runner := Runner{
		Queries: q, PublicHost: "ctf.example.com",
		ValidateTarget: func(row db.Target) []FieldError {
			if row.Name == "off" {
				t.Errorf("disabled target %q must not be validated", row.Name)
			}
			if row.Name == "bad" {
				return []FieldError{{Field: "image", Message: "镜像不能为空"}}
			}
			return nil
		},
	}
	checks, err := runner.Run(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := findCheck(t, checks, "targets"); !got.OK {
		t.Fatalf("targets check = %+v, want ok with two enabled targets", got)
	}
	if got := findCheck(t, checks, "target:good"); !got.OK {
		t.Fatalf("target:good check = %+v, want ok", got)
	}
	if got := findCheck(t, checks, "target:bad"); got.OK || !strings.Contains(got.Message, "image") {
		t.Fatalf("target:bad check = %+v, want field error", got)
	}
	for _, c := range checks {
		if c.Name == "target:off" {
			t.Fatalf("disabled target must not be validated, got %+v", checks)
		}
	}
	if AllOK(checks) {
		t.Fatalf("preflight with an invalid enabled target must fail, got %+v", checks)
	}
}
