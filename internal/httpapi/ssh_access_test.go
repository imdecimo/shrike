package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/credential"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

const sshTestPublicHost = "ctf.example.com"

type sshAPIEnv struct {
	pool *pgxpool.Pool
	h    http.Handler

	eventID     int64
	blueBoxID   int64
	redBoxID    int64
	bluePass    string
	redPass     string
	blueSSHPort int32
	redSSHPort  int32

	adminTok, adminCSRF string
	refTok, refCSRF     string
	blueTok             string
	redTok              string
}

func newSSHAPIEnv(t *testing.T) sshAPIEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	keyring, err := credential.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19800, End: 19820},
		Concurrency: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Credentials: keyring,
	})
	h := New(Deps{
		Cfg:  config.Config{AppEnv: "development", PublicHost: sshTestPublicHost},
		Pool: pool, Queries: q, Gameboxes: svc,
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token, status) VALUES ('ssh-api', 'tok', 'running') RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port, enabled, ssh_enabled, ssh_port, ssh_user)
		 VALUES ($1, 'web', 'nginx:latest', 80, true, true, 22, 'ctf') RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}

	blueTok, _, blueID := newTestUserSession(t, pool, q, "blue", "user")
	redTok, _, redID := newTestUserSession(t, pool, q, "red", "user")
	adminTok, adminCSRF, _ := newTestUserSession(t, pool, q, "admin", "platform_admin")
	refTok, refCSRF, refID := newTestUserSession(t, pool, q, "ref", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO event_staff (event_id, user_id, role) VALUES ($1,$2,'referee')`, eventID, refID); err != nil {
		t.Fatalf("insert referee: %v", err)
	}

	teams := map[string]int64{}
	for _, pair := range []struct {
		name   string
		userID int64
		invite string
	}{{"Blue", blueID, "inv-blue"}, {"Red", redID, "inv-red"}} {
		var teamID int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, pair.name, pair.invite).Scan(&teamID); err != nil {
			t.Fatalf("insert team %s: %v", pair.name, err)
		}
		teams[pair.name] = teamID
		if _, err := pool.Exec(ctx,
			`INSERT INTO team_members (team_id, user_id, event_id, role) VALUES ($1,$2,$3,'captain')`,
			teamID, pair.userID, eventID); err != nil {
			t.Fatalf("insert member %s: %v", pair.name, err)
		}
	}
	if _, err := svc.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	env := sshAPIEnv{
		pool: pool, h: h, eventID: eventID,
		adminTok: adminTok, adminCSRF: adminCSRF,
		refTok: refTok, refCSRF: refCSRF,
		blueTok: blueTok, redTok: redTok,
	}
	for _, team := range []struct {
		name     string
		teamID   int64
		boxID    *int64
		password *string
		sshPort  *int32
	}{{"Blue", teams["Blue"], &env.blueBoxID, &env.bluePass, &env.blueSSHPort},
		{"Red", teams["Red"], &env.redBoxID, &env.redPass, &env.redSSHPort}} {
		var containerID string
		if err := pool.QueryRow(ctx,
			`SELECT id, container_id, ssh_host_port FROM gameboxes WHERE event_id=$1 AND team_id=$2`,
			eventID, team.teamID).Scan(team.boxID, &containerID, team.sshPort); err != nil {
			t.Fatalf("load %s gamebox: %v", team.name, err)
		}
		spec, ok := fake.SpecFor(containerID)
		if !ok {
			t.Fatalf("fake has no spec for %s/%s", team.name, containerID)
		}
		*team.password = spec.Env["SSH_PASSWORD"]
		if *team.password == "" {
			t.Fatalf("%s gamebox has no SSH password", team.name)
		}
	}
	return env
}

func (e sshAPIEnv) getJSON(t *testing.T, path, token string, out any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d body = %s", path, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %s: %v body = %s", path, err, rec.Body.String())
	}
	return rec
}

type sshPayload struct {
	Host     string `json:"host"`
	Port     int32  `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type myGameboxBody struct {
	Gameboxes []struct {
		ID  int64       `json:"id"`
		SSH *sshPayload `json:"ssh"`
	} `json:"gameboxes"`
}

type adminGameboxBody struct {
	Gameboxes []struct {
		ID     int64       `json:"id"`
		Status string      `json:"status"`
		SSH    *sshPayload `json:"ssh"`
	} `json:"gameboxes"`
}

func TestPlayerSeesOwnSSHOnly(t *testing.T) {
	e := newSSHAPIEnv(t)
	var blue myGameboxBody
	rec := e.getJSON(t, "/api/me/gameboxes", e.blueTok, &blue)
	if len(blue.Gameboxes) != 1 || blue.Gameboxes[0].ID != e.blueBoxID {
		t.Fatalf("blue gameboxes = %+v, want just %d", blue.Gameboxes, e.blueBoxID)
	}
	ssh := blue.Gameboxes[0].SSH
	if ssh == nil {
		t.Fatalf("blue gamebox has no ssh: %s", rec.Body.String())
	}
	if ssh.Host != sshTestPublicHost || ssh.Port != e.blueSSHPort || ssh.Username != "ctf" || ssh.Password != e.bluePass {
		t.Fatalf("blue ssh = %+v, want host %s port %d user ctf", ssh, sshTestPublicHost, e.blueSSHPort)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(e.redPass)) {
		t.Fatal("blue response leaked the red password")
	}

	var red myGameboxBody
	rec = e.getJSON(t, "/api/me/gameboxes", e.redTok, &red)
	if len(red.Gameboxes) != 1 || red.Gameboxes[0].ID != e.redBoxID {
		t.Fatalf("red gameboxes = %+v, want just %d", red.Gameboxes, e.redBoxID)
	}
	if red.Gameboxes[0].SSH == nil || red.Gameboxes[0].SSH.Password != e.redPass ||
		red.Gameboxes[0].SSH.Port != e.redSSHPort {
		t.Fatalf("red ssh = %+v, want its own password and port", red.Gameboxes[0].SSH)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(e.bluePass)) {
		t.Fatal("red response leaked the blue password")
	}
}

func TestAdminSeesSSHButRefereeDoesNot(t *testing.T) {
	e := newSSHAPIEnv(t)
	path := eventPath(e.eventID) + "/gameboxes"

	var admin adminGameboxBody
	rec := e.getJSON(t, path, e.adminTok, &admin)
	if len(admin.Gameboxes) != 2 {
		t.Fatalf("admin gameboxes = %d, want 2", len(admin.Gameboxes))
	}
	want := map[int64]string{e.blueBoxID: e.bluePass, e.redBoxID: e.redPass}
	for _, box := range admin.Gameboxes {
		if box.SSH == nil || box.SSH.Password != want[box.ID] {
			t.Fatalf("admin box %d ssh = %+v, want password %q", box.ID, box.SSH, want[box.ID])
		}
		if box.SSH.Port == 0 || box.SSH.Username != "ctf" {
			t.Fatalf("admin box %d ssh = %+v", box.ID, box.SSH)
		}
	}

	var referee adminGameboxBody
	rec = e.getJSON(t, path, e.refTok, &referee)
	if len(referee.Gameboxes) != 2 {
		t.Fatalf("referee gameboxes = %d, want 2", len(referee.Gameboxes))
	}
	for _, box := range referee.Gameboxes {
		if box.SSH != nil {
			t.Fatalf("referee box %d exposed ssh: %s", box.ID, rec.Body.String())
		}
	}
	if strings.Contains(rec.Body.String(), e.bluePass) || strings.Contains(rec.Body.String(), e.redPass) {
		t.Fatal("referee response leaked a password")
	}
}

func TestSSHHiddenWhenGameboxNotRunning(t *testing.T) {
	e := newSSHAPIEnv(t)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='stopped' WHERE id=$1`, e.blueBoxID); err != nil {
		t.Fatalf("mark stopped: %v", err)
	}

	var blue myGameboxBody
	rec := e.getJSON(t, "/api/me/gameboxes", e.blueTok, &blue)
	if len(blue.Gameboxes) != 1 || blue.Gameboxes[0].SSH != nil {
		t.Fatalf("stopped player gamebox = %+v, want no ssh: %s", blue.Gameboxes, rec.Body.String())
	}

	var admin adminGameboxBody
	e.getJSON(t, eventPath(e.eventID)+"/gameboxes", e.adminTok, &admin)
	for _, box := range admin.Gameboxes {
		switch box.ID {
		case e.blueBoxID:
			if box.SSH != nil {
				t.Fatalf("stopped box exposed ssh: %+v", box.SSH)
			}
		case e.redBoxID:
			if box.SSH == nil {
				t.Fatalf("running box lost its ssh")
			}
		}
	}
}

func TestResetSSHPortsVisibleOnlyToAdmins(t *testing.T) {
	result := gamebox.ResetResult{SSHHostPort: 2222, SSHPortChanged: true}
	for _, tc := range []struct {
		role    eventRole
		visible bool
	}{
		{eventRoleNone, false},
		{eventRoleReferee, false},
		{eventRoleAdmin, true},
		{eventRolePlatformRoot, true},
	} {
		got := maskSSHPorts(result, tc.role)
		if (got.SSHHostPort != 0) != tc.visible || got.SSHPortChanged != tc.visible {
			t.Errorf("role %q: masked result = %+v, want visible=%v", tc.role, got, tc.visible)
		}
	}
}

func TestRefereeResetHidesSSHPortsAndAudit(t *testing.T) {
	e := newSSHAPIEnv(t)
	resetPath := "/api/admin/gameboxes/" + strconv.FormatInt(e.blueBoxID, 10) + "/reset"

	// Referee reset: the response must not carry SSH port keys at all.
	rec := postJSONCSRF(t, e.h, resetPath, e.refTok, e.refCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	for _, key := range []string{"ssh_host_port", "ssh_port_changed"} {
		if strings.Contains(rec.Body.String(), key) {
			t.Fatalf("referee reset response contains %q: %s", key, rec.Body.String())
		}
	}

	// Force the admin reset to rotate the SSH port so both keys are non-zero.
	var oldSSHPort int32
	if err := e.pool.QueryRow(context.Background(),
		`SELECT ssh_host_port FROM gameboxes WHERE id=$1`, e.blueBoxID).Scan(&oldSSHPort); err != nil {
		t.Fatalf("load ssh port: %v", err)
	}
	if oldSSHPort == 0 {
		t.Fatal("gamebox has no SSH port before admin reset")
	}
	ln, err := net.Listen("tcp", "0.0.0.0:"+strconv.Itoa(int(oldSSHPort)))
	if err != nil {
		t.Skipf("cannot occupy SSH port %d: %v", oldSSHPort, err)
	}
	defer func() { _ = ln.Close() }()

	rec = postJSONCSRF(t, e.h, resetPath, e.adminTok, e.adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	var admin struct {
		SSHHostPort    *int32 `json:"ssh_host_port"`
		SSHPortChanged *bool  `json:"ssh_port_changed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &admin); err != nil {
		t.Fatalf("decode admin reset: %v body = %s", err, rec.Body.String())
	}
	if admin.SSHHostPort == nil || admin.SSHPortChanged == nil || !*admin.SSHPortChanged {
		t.Fatalf("admin reset = %s, want ssh_host_port and ssh_port_changed", rec.Body.String())
	}
	if *admin.SSHHostPort == oldSSHPort {
		t.Fatalf("admin reset SSH port unchanged at %d", oldSSHPort)
	}

	// The service-level reset audit must never carry SSH metadata.
	var audited, leaked int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE action='gamebox.reset'`).Scan(&audited); err != nil {
		t.Fatalf("count reset audits: %v", err)
	}
	if audited == 0 {
		t.Fatal("no gamebox.reset audit rows")
	}
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE action='gamebox.reset'
		   AND (detail::text ILIKE '%ssh%' OR detail::text ILIKE '%password%')`).Scan(&leaked); err != nil {
		t.Fatalf("count leaked audits: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("%d gamebox.reset audit rows contain SSH metadata", leaked)
	}
}

// TestGameboxViewCarriesNoCredentials guards the realtime broadcast path: the
// shared view must never grow SSH fields.
func TestGameboxViewCarriesNoCredentials(t *testing.T) {
	raw, err := json.Marshal(gamebox.GameboxView{ID: 1, Status: "running", HostPort: int32Ptr(20000)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body := strings.ToLower(string(raw))
	for _, forbidden := range []string{"ssh", "password", "ciphertext"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GameboxView JSON contains %q: %s", forbidden, raw)
		}
	}
}

func int32Ptr(v int32) *int32 { return &v }
