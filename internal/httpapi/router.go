package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
)

type Deps struct {
	Cfg     config.Config
	Logger  *slog.Logger
	Pool    *pgxpool.Pool
	Queries *db.Queries
}

func New(deps Deps) http.Handler {
	h := newHandlers(deps)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	if deps.Cfg.TrustProxy {
		r.Use(middleware.RealIP)
	}
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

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

	r.Route("/api", func(r chi.Router) {
		r.Use(h.loadSession)
		r.Use(h.checkOrigin)
		r.Use(h.csrfProtect)

		r.Get("/version", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"version": "m0"})
		})

		r.Get("/setup/status", h.setupStatus)
		r.Post("/setup", h.setup)

		r.Get("/auth/me", h.requireSession(h.me))
		r.Post("/auth/register", h.register)
		r.Post("/auth/password", h.requireSession(h.changePassword))
		r.Post("/auth/login", h.login)
		r.Post("/auth/logout", h.requireSession(h.logout))

		r.Route("/admin", func(r chi.Router) {
			r.Post("/users", h.requireAdmin(h.adminCreateUser))
			r.Patch("/users/{id}", h.requireAdmin(h.adminUpdateUser))
			r.Post("/users/{id}/reset-password", h.requireAdmin(h.adminResetPassword))
		})
	})

	return r
}
