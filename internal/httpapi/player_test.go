package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
	"github.com/decimo/shrike/internal/submission"
)

type playerEnv struct {
	pool     *pgxpool.Pool
	q        *db.Queries
	h        http.Handler
	blueTok  string
	blueCSRF string
	redTok   string
	redCSRF  string
	eventID  int64
	blueFlag string
	redFlag  string
}

func newPlayerEnv(t *testing.T) playerEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19600, End: 19610},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Gameboxes: svc, Flags: keyring, Submissions: submission.NewService(q, keyring),
		Alerts: anticheat.New(q, slog.New(slog.NewTextHandler(io.Discard, nil))),
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds) VALUES ('p','tok','running',300) RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points) VALUES ($1,'web','nginx:latest',80,50) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	blueTok, blueCSRF, blueID := newTestUserSession(t, pool, q, "blue", "user")
	redTok, redCSRF, redID := newTestUserSession(t, pool, q, "red", "user")
	var blueTeam, redTeam int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-p-blue','approved') RETURNING id`,
		eventID).Scan(&blueTeam); err != nil {
		t.Fatalf("insert blue team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-p-red','approved') RETURNING id`,
		eventID).Scan(&redTeam); err != nil {
		t.Fatalf("insert red team: %v", err)
	}
	for _, pair := range []struct {
		teamID int64
		userID int64
	}{{blueTeam, blueID}, {redTeam, redID}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
			pair.teamID, pair.userID, eventID); err != nil {
			t.Fatalf("insert member: %v", err)
		}
	}
	roundRow, err := q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	gen := keyring.Generator("flag")
	flags := make([]string, 0, 2)
	for _, teamID := range []int64{blueTeam, redTeam} {
		plain, hash, cipher, err := gen.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status,current_flag_ciphertext,current_flag_hash,current_flag_round,host_port)
			 VALUES ($1,$2,$3,'running',$4,$5,1,20001)`,
			eventID, teamID, targetID, cipher, hash); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		flags = append(flags, plain)
	}
	return playerEnv{
		pool: pool, q: q, h: h, blueTok: blueTok, blueCSRF: blueCSRF,
		redTok: redTok, redCSRF: redCSRF, eventID: eventID,
		blueFlag: flags[0], redFlag: flags[1],
	}
}

func (e playerEnv) get(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestCurrentEventHidesScreenToken(t *testing.T) {
	e := newPlayerEnv(t)
	// The endpoint is public: schedule and rules are useful before login.
	rec := e.get(t, "/api/events/current", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := body["screen_token"]; ok {
		t.Fatalf("response exposed screen_token: %s", rec.Body.String())
	}
	if id, _ := body["id"].(float64); int64(id) != e.eventID || body["status"] != "running" {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

// errorCode (login_test.go) decodes the {"error":{"code":...}} envelope so
// these tests assert the business reason, not just the HTTP status (400 alone
// covers three cases).
func TestPlayerSubmissionMatrix(t *testing.T) {
	e := newPlayerEnv(t)
	assertSubmitError := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if rec.Code != status {
			t.Fatalf("status = %d, want %d; body = %s", rec.Code, status, rec.Body.String())
		}
		if got := errorCode(t, rec); got != code {
			t.Fatalf("error code = %q, want %q; body = %s", got, code, rec.Body.String())
		}
	}
	// Blue cannot submit its own flag.
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.blueTok, e.blueCSRF, map[string]any{"flag": e.blueFlag})
	assertSubmitError(rec, http.StatusBadRequest, "self")
	// Red submits Blue's flag.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid status = %d body = %s", rec.Code, rec.Body.String())
	}
	// Duplicate.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	assertSubmitError(rec, http.StatusConflict, "duplicate")
	// Invalid format.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
	assertSubmitError(rec, http.StatusBadRequest, "invalid_format")
	// Well-formed but unknown flag.
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF,
		map[string]any{"flag": "flag{00112233445566778899aabbccddeeff}"})
	assertSubmitError(rec, http.StatusBadRequest, "not_found")
	// Only the valid red capture is stored.
	var stored int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM flag_submissions WHERE event_id=$1`, e.eventID).Scan(&stored); err != nil {
		t.Fatalf("count submissions: %v", err)
	}
	if stored != 1 {
		t.Fatalf("stored submissions = %d, want 1", stored)
	}
	// Closed.
	if _, err := e.pool.Exec(context.Background(), `UPDATE events SET status='paused' WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	assertSubmitError(rec, http.StatusConflict, "closed")
}

func TestPlayerSubmissionsList(t *testing.T) {
	e := newPlayerEnv(t)
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = e.get(t, "/api/me/submissions", e.redTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("red submissions status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Submissions []struct {
			RoundSeq       int32  `json:"round_seq"`
			TargetName     string `json:"target_name"`
			VictimTeamName string `json:"victim_team_name"`
			IsValid        bool   `json:"is_valid"`
			Points         int32  `json:"points"`
		} `json:"submissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode red submissions %q: %v", rec.Body.String(), err)
	}
	if len(body.Submissions) != 1 {
		t.Fatalf("red submissions = %d, want 1; body = %s", len(body.Submissions), rec.Body.String())
	}
	got := body.Submissions[0]
	if got.RoundSeq != 1 || got.TargetName != "web" || got.VictimTeamName != "Blue" || !got.IsValid || got.Points != 50 {
		t.Fatalf("red submission = %+v", got)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(e.blueFlag)) {
		t.Fatalf("submissions response leaked flag plaintext")
	}
	rec = e.get(t, "/api/me/submissions", e.blueTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("blue submissions status = %d body = %s", rec.Code, rec.Body.String())
	}
	var empty struct {
		Submissions []json.RawMessage `json:"submissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatalf("decode blue submissions %q: %v", rec.Body.String(), err)
	}
	if len(empty.Submissions) != 0 {
		t.Fatalf("blue submissions = %s, want empty", rec.Body.String())
	}
}

func TestPlayerOwnFlagVisibility(t *testing.T) {
	e := newPlayerEnv(t)
	rec := e.get(t, "/api/me/gameboxes", e.blueTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("blue gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Gameboxes []struct {
			Flag string `json:"flag"`
		} `json:"gameboxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Gameboxes) != 1 {
		t.Fatalf("blue gameboxes = %s, %v", rec.Body.String(), err)
	}
	if body.Gameboxes[0].Flag != e.blueFlag {
		t.Fatalf("blue own flag = %q, want %q", body.Gameboxes[0].Flag, e.blueFlag)
	}
	rec = e.get(t, "/api/me/gameboxes", e.redTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("red gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(e.blueFlag)) {
		t.Fatalf("red response leaked blue flag")
	}
	// Hidden own flag.
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET rules = jsonb_set(rules, '{show_own_flag}', 'false') WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("hide flag: %v", err)
	}
	rec = e.get(t, "/api/me/gameboxes", e.blueTok)
	if bytes.Contains(rec.Body.Bytes(), []byte(e.blueFlag)) {
		t.Fatalf("show_own_flag=false leaked flag")
	}
}

func TestSubmissionRateLimit(t *testing.T) {
	e := newPlayerEnv(t)
	for i := 0; i < 10; i++ {
		rec := postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d status = %d", i, rec.Code)
		}
	}
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": "nope"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("11th status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// alertSubject returns the sole anti-cheat alert subject for a rule.
func (e playerEnv) alertSubject(t *testing.T, rule string) string {
	t.Helper()
	var subject string
	if err := e.pool.QueryRow(context.Background(),
		`SELECT subject FROM anti_cheat_alerts WHERE event_id=$1 AND rule=$2`,
		e.eventID, rule).Scan(&subject); err != nil {
		t.Fatalf("alert %s: %v", rule, err)
	}
	return subject
}

func TestPlayerSubmissionEvaluatesAntiCheat(t *testing.T) {
	e := newPlayerEnv(t)
	// Both captures come from the same client address; the second one makes
	// the submitting IP a cluster of two teams.
	rec := postJSONCSRF(t, e.h, "/api/submissions", e.blueTok, e.blueCSRF, map[string]any{"flag": e.redFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("blue status = %d body = %s", rec.Code, rec.Body.String())
	}
	// The captured gamebox is internal to the anti-cheat rules.
	if bytes.Contains(rec.Body.Bytes(), []byte("victim_gamebox_id")) {
		t.Fatalf("submit response exposed the victim gamebox: %s", rec.Body.String())
	}
	rec = postJSONCSRF(t, e.h, "/api/submissions", e.redTok, e.redCSRF, map[string]any{"flag": e.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("red status = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := e.alertSubject(t, "ip_cluster"); got != "ip:192.0.2.1" {
		t.Fatalf("ip_cluster subject = %q", got)
	}
}

func TestPlayerBatchSubmissionEvaluatesAntiCheat(t *testing.T) {
	e := newPlayerEnv(t)
	rec := postJSONCSRF(t, e.h, "/api/submissions/batch", e.blueTok, e.blueCSRF,
		map[string]any{"flags": []string{e.redFlag}})
	if rec.Code != http.StatusOK {
		t.Fatalf("blue batch status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, e.h, "/api/submissions/batch", e.redTok, e.redCSRF,
		map[string]any{"flags": []string{e.blueFlag}})
	if rec.Code != http.StatusOK {
		t.Fatalf("red batch status = %d body = %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("victim")) {
		t.Fatalf("batch response exposed the victim gamebox: %s", rec.Body.String())
	}
	if got := e.alertSubject(t, "ip_cluster"); got != "ip:192.0.2.1" {
		t.Fatalf("ip_cluster subject = %q", got)
	}
}

type submitterCredentials struct {
	token string
	csrf  string
}

// sharedFlagSubmitters returns Blue plus one approved captain team per name.
// Every credential can capture the same foreign flag; all requests share the
// test client address, so the ip_cluster rule may fire too — the shared-flag
// tests assert only the shared_flag subject.
func sharedFlagSubmitters(t *testing.T, e playerEnv, names ...string) []submitterCredentials {
	t.Helper()
	ctx := context.Background()
	submitters := []submitterCredentials{{e.blueTok, e.blueCSRF}}
	for _, name := range names {
		token, csrf, userID := newTestUserSession(t, e.pool, e.q, name, "user")
		var teamID int64
		if err := e.pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			e.eventID, name, "inv-p-"+name).Scan(&teamID); err != nil {
			t.Fatalf("insert %s team: %v", name, err)
		}
		if _, err := e.pool.Exec(ctx,
			`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
			teamID, userID, e.eventID); err != nil {
			t.Fatalf("insert %s member: %v", name, err)
		}
		submitters = append(submitters, submitterCredentials{token, csrf})
	}
	return submitters
}

func (e playerEnv) redGameboxID(t *testing.T) int64 {
	t.Helper()
	var redBoxID int64
	if err := e.pool.QueryRow(context.Background(),
		`SELECT g.id FROM gameboxes g JOIN teams t ON t.id=g.team_id WHERE g.event_id=$1 AND t.name='Red'`,
		e.eventID).Scan(&redBoxID); err != nil {
		t.Fatalf("red gamebox: %v", err)
	}
	return redBoxID
}

func (e playerEnv) sharedFlagSubjects(t *testing.T) []string {
	t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT subject FROM anti_cheat_alerts WHERE event_id=$1 AND rule='shared_flag'`, e.eventID)
	if err != nil {
		t.Fatalf("query alerts: %v", err)
	}
	defer rows.Close()
	var subjects []string
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			t.Fatalf("scan alert: %v", err)
		}
		subjects = append(subjects, subject)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("alerts: %v", err)
	}
	return subjects
}

func assertSharedFlagSubject(t *testing.T, subjects []string, redBoxID int64) {
	t.Helper()
	want := fmt.Sprintf("flag:1:%d", redBoxID)
	if len(subjects) != 1 || subjects[0] != want {
		t.Fatalf("shared_flag subjects = %v, want [%s]", subjects, want)
	}
}

func TestPlayerSubmissionSharedFlagAlert(t *testing.T) {
	e := newPlayerEnv(t)
	// Blue, Green and Yellow capture Red's flag in quick succession.
	for i, s := range sharedFlagSubmitters(t, e, "Green", "Yellow") {
		rec := postJSONCSRF(t, e.h, "/api/submissions", s.token, s.csrf, map[string]any{"flag": e.redFlag})
		if rec.Code != http.StatusCreated {
			t.Fatalf("submit %d status = %d body = %s", i, rec.Code, rec.Body.String())
		}
	}
	assertSharedFlagSubject(t, e.sharedFlagSubjects(t), e.redGameboxID(t))
}

func TestPlayerBatchSubmissionSharedFlagAlert(t *testing.T) {
	e := newPlayerEnv(t)
	// The batch path maps each accepted item onto EvaluateSubmission; the same
	// three teams through /api/submissions/batch must produce the same alert.
	for i, s := range sharedFlagSubmitters(t, e, "Green", "Yellow") {
		rec := postJSONCSRF(t, e.h, "/api/submissions/batch", s.token, s.csrf,
			map[string]any{"flags": []string{e.redFlag}})
		if rec.Code != http.StatusOK {
			t.Fatalf("batch %d status = %d body = %s", i, rec.Code, rec.Body.String())
		}
		var body struct {
			Results []batchSubmissionResult `json:"results"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("batch %d decode: %v", i, err)
		}
		if len(body.Results) != 1 || !body.Results[0].Accepted {
			t.Fatalf("batch %d results = %+v, want one accepted flag", i, body.Results)
		}
	}
	assertSharedFlagSubject(t, e.sharedFlagSubjects(t), e.redGameboxID(t))
}
