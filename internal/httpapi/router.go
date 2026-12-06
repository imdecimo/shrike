package httpapi

import (
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
	"github.com/decimo/shrike/internal/webui"
)

type Deps struct {
	Cfg         config.Config
	Logger      *slog.Logger
	Pool        *pgxpool.Pool
	Queries     *db.Queries
	WebFS       fs.FS
	Preflight   preflight.Runner
	Gameboxes   *gamebox.Service
	Submissions *submission.Service
	Alerts      *anticheat.Service
	Rounds      *round.Engine
	Flags       *flag.Keyring
	Hub         *realtime.Hub
}

func New(deps Deps) http.Handler {
	h := newHandlers(deps)
	if deps.Hub != nil {
		deps.Hub.SetSnapshot(h.snapshot)
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(withRequestTimeouts)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if deps.Pool == nil || deps.Pool.Ping(r.Context()) != nil {
			writeError(w, http.StatusServiceUnavailable, "db_unavailable", "数据库不可用")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	r.Handle("/uploads/*", uploadsHandler(deps.Cfg.UploadDir))

	r.Route("/api", func(r chi.Router) {
		r.Use(h.loadSession)
		r.Use(h.checkOrigin)
		r.Use(h.csrfProtect)

		r.Get("/version", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"version": "m0"})
		})

		r.Get("/ws", h.ws)
		r.Get("/screen/{token}", h.screenEvent)

		r.Get("/setup/status", h.setupStatus)
		r.Post("/setup", h.setup)

		r.Get("/auth/me", h.requireSession(h.me))
		r.Post("/auth/register", h.register)
		r.Post("/auth/password", h.requireSession(h.changePassword))
		r.Post("/auth/login", h.login)
		r.Post("/auth/logout", h.requireSession(h.logout))

		r.Post("/account/avatar", h.requireSession(h.uploadAvatar))
		r.Delete("/account/avatar", h.requireSession(h.deleteAvatar))

		r.Post("/teams", h.requireSession(h.createTeam))
		r.Post("/teams/join", h.requireSession(h.joinTeam))
		r.Get("/teams/{id}", h.requireSession(h.getTeam))
		r.Patch("/teams/{id}", h.requireSession(h.updateTeam))
		r.Get("/teams/{id}/members", h.requireSession(h.listTeamMembers))
		r.Delete("/teams/{id}/members/{userID}", h.requireSession(h.removeTeamMember))

		r.Get("/events/current", h.currentEvent)
		r.Get("/player/event", h.playerEvent)
		r.Get("/player/team", h.requireSession(h.myTeam))
		r.Get("/events/{id}/scoreboard", h.scoreboard)
		r.Get("/events/{id}/bulletins", h.listPublicBulletins)
		r.Get("/events/{id}/scores/history", h.scoreHistory)
		r.Post("/submissions", h.requireSession(h.submitFlag))
		r.Post("/submissions/batch", h.requireSession(h.submitFlags))
		r.Get("/me/gameboxes", h.requireSession(h.myGameboxes))
		r.Post("/me/gameboxes/{id}/reset", h.requireSession(h.selfResetGamebox))
		r.Get("/me/submissions", h.requireSession(h.mySubmissions))

		r.Route("/admin", func(r chi.Router) {
			r.Get("/users", h.requireAdmin(h.adminListUsers))
			r.Post("/users", h.requireAdmin(h.adminCreateUser))
			r.Patch("/users/{id}", h.requireAdmin(h.adminUpdateUser))
			r.Post("/users/{id}/reset-password", h.requireAdmin(h.adminResetPassword))
			r.Get("/audit", h.requireSession(h.auditLog))

			// Flat paths avoid chi's trailing-slash mismatch. Event-scoped role
			// checks live in the handlers; only creation/deletion are platform-only.
			r.Get("/events", h.requireSession(h.listEvents))
			r.Post("/events", h.requireAdmin(h.createEvent))
			r.Get("/events/{id}", h.requireSession(h.getEvent))
			r.Patch("/events/{id}", h.requireSession(h.updateEvent))
			r.Get("/events/{id}/overview", h.requireSession(h.eventOverview))
			r.Get("/events/{id}/audit", h.requireSession(h.eventAudit))
			r.Delete("/events/{id}", h.requireAdmin(h.deleteEvent))
			r.Post("/events/{id}/preflight", h.requireSession(h.runPreflight))
			r.Post("/events/{id}/transition", h.requireSession(h.transitionEvent))
			r.Get("/events/{id}/staff", h.requireSession(h.listEventStaff))
			r.Post("/events/{id}/staff", h.requireAdmin(h.addEventStaff))
			r.Delete("/events/{id}/staff/{userID}", h.requireAdmin(h.removeEventStaff))
			r.Get("/events/{id}/teams", h.requireSession(h.listEventTeams))
			r.Post("/events/{id}/teams/import", h.requireSession(h.importTeams))
			r.Patch("/events/{id}/teams/{teamID}", h.requireSession(h.updateTeamStatus))
			r.Get("/events/{id}/targets", h.requireSession(h.listTargets))
			r.Post("/events/{id}/targets", h.requireSession(h.createTarget))
			r.Patch("/events/{id}/targets/{targetID}", h.requireSession(h.updateTarget))
			r.Delete("/events/{id}/targets/{targetID}", h.requireSession(h.deleteTarget))
			r.Get("/events/{id}/rounds", h.requireSession(h.adminRounds))
			r.Get("/events/{id}/rounds/{seq}/adjustments", h.requireSession(h.roundAdjustments))
			r.Post("/events/{id}/rounds/{seq}/recompute", h.requireSession(h.recomputeRound))
			r.Post("/score-adjustments", h.requireSession(h.scoreAdjustment))
			r.Get("/events/{id}/gameboxes", h.requireSession(h.listGameboxes))
			r.Post("/events/{id}/gameboxes/provision", h.requireSession(h.provisionGameboxes))
			r.Post("/events/{id}/gameboxes/reconcile", h.requireSession(h.reconcileGameboxes))
			r.Post("/gameboxes/{id}/reset", h.requireSession(h.resetGamebox))
			r.Get("/events/{id}/alerts", h.requireSession(h.listAlerts))
			r.Get("/events/{id}/bulletins", h.requireSession(h.listAdminBulletins))
			r.Post("/events/{id}/bulletins", h.requireSession(h.createBulletin))
			r.Patch("/events/{id}/bulletins/{bulletinID}", h.requireSession(h.updateBulletin))
			r.Delete("/events/{id}/bulletins/{bulletinID}", h.requireSession(h.deleteBulletin))
			r.Post("/events/{id}/bulletins/{bulletinID}/publish", h.requireSession(h.publishBulletinHandler))
			r.Get("/events/{id}/export/scores.csv", h.requireSession(h.exportScores))
			r.Get("/events/{id}/export/submissions.csv", h.requireSession(h.exportSubmissions))
			r.Get("/events/{id}/export/audit.csv", h.requireSession(h.exportAuditCSV))
		})
	})

	webHandler := webui.Handler()
	if deps.WebFS != nil {
		webHandler = webui.New(deps.WebFS)
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		webHandler.ServeHTTP(w, r)
	})

	return r
}

// withRequestTimeouts keeps the short default for ordinary APIs while giving
// Docker-heavy work (preflight smoke checks, lifecycle transitions, gamebox
// reconcile and reset) the longer budget it needs.
func withRequestTimeouts(next http.Handler) http.Handler {
	fast := middleware.Timeout(30 * time.Second)(next)
	long := middleware.Timeout(10 * time.Minute)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// WebSocket 连接的生命周期由客户端和 ping/pong 管理，不能套请求超时。
		if r.URL.Path == "/api/ws" {
			next.ServeHTTP(w, r)
			return
		}
		if isLongRunningAPI(r.URL.Path) {
			long.ServeHTTP(w, r)
			return
		}
		fast.ServeHTTP(w, r)
	})
}

func isLongRunningAPI(path string) bool {
	return strings.HasSuffix(path, "/preflight") || strings.HasSuffix(path, "/transition") ||
		strings.HasSuffix(path, "/reconcile") || strings.HasSuffix(path, "/reset") ||
		strings.HasSuffix(path, "/recompute")
}
