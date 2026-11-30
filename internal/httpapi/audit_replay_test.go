package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestAuditReplayResetAdjustRecompute(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19700, End: 19710},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	engine := round.New(round.Config{Pool: pool, Gameboxes: svc, CheckerDir: t.TempDir(), PublicHost: "127.0.0.1"})
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q, Gameboxes: svc, Rounds: engine})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('replay','screen-rp','paused') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	adminTok, adminCSRF, adminID := newTestUserSession(t, pool, q, "root-rp", "platform_admin")
	var teamID, targetID, roundID, gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-rp','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'settled',now()-interval '10 minutes',now()-interval '5 minutes') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}

	rec := postJSONCSRF(t, h, "/api/admin/gameboxes/"+itoa(gameboxID)+"/reset", adminTok, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, "/api/admin/score-adjustments", adminTok, adminCSRF, map[string]any{
		"event_id": eventID, "team_id": teamID, "round_id": roundID, "points": 5, "reason": "复盘",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("adjust = %d: %s", rec.Code, rec.Body.String())
	}
	rec = postJSONCSRF(t, h, "/api/admin/events/"+itoa(eventID)+"/rounds/1/recompute", adminTok, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recompute = %d: %s", rec.Code, rec.Body.String())
	}

	req, _ := http.NewRequest(http.MethodGet, "/api/admin/audit?event_id="+itoa(eventID), nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: adminTok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct {
		Entries []auditEntryView `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	actions := make([]string, 0, len(body.Entries))
	for _, entry := range body.Entries {
		actions = append(actions, entry.Action)
	}
	for _, want := range []string{"gamebox.reset_requested", "score.adjusted", "round.recomputed"} {
		found := false
		for _, action := range actions {
			if action == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s in %v", want, actions)
		}
	}
	for _, entry := range body.Entries {
		if entry.ActorUserID == nil || *entry.ActorUserID != adminID {
			t.Fatalf("entry without actor: %+v", entry)
		}
	}

	// The replayed rows must also carry the detail keys the replay guide relies on.
	decodeDetail := func(entry auditEntryView, dst any) {
		t.Helper()
		if err := json.Unmarshal(entry.Detail, dst); err != nil {
			t.Fatalf("decode %s detail %s: %v", entry.Action, entry.Detail, err)
		}
	}
	var resetRequested, adjusted, recomputed, serviceReset bool
	for _, entry := range body.Entries {
		switch entry.Action {
		case "gamebox.reset_requested":
			resetRequested = true
			var detail struct {
				GameboxID *int64 `json:"gamebox_id"`
				Self      *bool  `json:"self"`
			}
			decodeDetail(entry, &detail)
			if detail.Self == nil || *detail.Self {
				t.Fatalf("reset_requested self = %v, want false", detail.Self)
			}
			if detail.GameboxID == nil || *detail.GameboxID != gameboxID {
				t.Fatalf("reset_requested gamebox_id = %v, want %d", detail.GameboxID, gameboxID)
			}
		case "score.adjusted":
			adjusted = true
			var detail struct {
				Points *int32 `json:"points"`
				Reason string `json:"reason"`
			}
			decodeDetail(entry, &detail)
			if detail.Points == nil || *detail.Points != 5 {
				t.Fatalf("score.adjusted points = %v, want 5", detail.Points)
			}
			if detail.Reason != "复盘" {
				t.Fatalf("score.adjusted reason = %q, want %q", detail.Reason, "复盘")
			}
		case "round.recomputed":
			recomputed = true
			var detail struct {
				FromSeq *int64 `json:"from_seq"`
			}
			decodeDetail(entry, &detail)
			if detail.FromSeq == nil || *detail.FromSeq != 1 {
				t.Fatalf("round.recomputed from_seq = %v, want 1", detail.FromSeq)
			}
		case "gamebox.reset":
			// The service-level row is written inside gamebox.Service.Reset; it is
			// only attributable because the handler passes the actor down.
			if entry.ActorUserID != nil && *entry.ActorUserID == adminID {
				serviceReset = true
			}
		}
	}
	if !resetRequested || !adjusted || !recomputed {
		t.Fatalf("missing detail rows: reset_requested=%t adjusted=%t recomputed=%t", resetRequested, adjusted, recomputed)
	}
	if !serviceReset {
		t.Fatalf("missing attributable gamebox.reset row for actor %d", adminID)
	}
}
