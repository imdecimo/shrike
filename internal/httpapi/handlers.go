package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
)

const sessionCookieName = "shrike_session"

type Handlers struct {
	cfg  config.Config
	log  *slog.Logger
	pool *pgxpool.Pool
	q    *db.Queries

	preflight preflight.Runner
	gameboxes *gamebox.Service
	rounds    *round.Engine

	submissions   *submission.Service
	flags         *flag.Keyring
	submitLimiter *keyedLimiter

	loginLimiter *keyedLimiter
	dummyHash    string

	// 登录限流的两个维度：按 IP 与按 IP + 用户名。字段化是为了让测试能把令牌桶
	// 固定成确定值，不必依赖 argon2 的实际耗时刚好落在补充速率之内。
	loginPerIPRate   rate.Limit
	loginPerIPBurst  int
	loginPerKeyRate  rate.Limit
	loginPerKeyBurst int
}

func newHandlers(deps Deps) *Handlers {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	// 未知用户的登录也要付出一次 argon2 校验的代价，否则响应时间会泄露账号是否存在。
	dummy, err := auth.HashPassword("dummy-password-for-timing-equalization")
	if err != nil {
		logger.Error("dummy password hash for login timing equalization failed", "error", err)
	}
	// Deps.Preflight is authoritative when set; otherwise fill in from the
	// common deps so handlers built in tests still resolve configuration.
	pf := deps.Preflight
	if pf.Queries == nil {
		pf.Queries = deps.Queries
	}
	if pf.PublicHost == "" {
		pf.PublicHost = deps.Cfg.PublicHost
	}
	if pf.CheckerDir == "" {
		pf.CheckerDir = deps.Cfg.CheckerDir
	}
	cfg := deps.Cfg
	if cfg.CheckerDir == "" {
		cfg.CheckerDir = pf.CheckerDir
	}
	return &Handlers{
		cfg: cfg, log: logger, pool: deps.Pool, q: deps.Queries,
		preflight:     pf,
		gameboxes:     deps.Gameboxes,
		rounds:        deps.Rounds,
		submissions:   deps.Submissions,
		flags:         deps.Flags,
		submitLimiter: newKeyedLimiter(),
		loginLimiter:  newKeyedLimiter(), dummyHash: dummy,
		loginPerIPRate:   rate.Limit(loginIPAttemptsPerMinute / 60.0),
		loginPerIPBurst:  loginIPAttemptsPerMinute,
		loginPerKeyRate:  rate.Limit(loginAttemptsPerMinute / 60.0),
		loginPerKeyBurst: loginAttemptsPerMinute,
	}
}

type SessionUser struct {
	UserID    int64
	Username  string
	Role      string
	Disabled  bool
	SessionID []byte
	CSRFToken string
}

type ctxKey int

const sessionKey ctxKey = iota

func sessionFrom(ctx context.Context) (SessionUser, bool) {
	v, ok := ctx.Value(sessionKey).(SessionUser)
	return v, ok
}

// clientIP 返回请求的真实来源地址，供限流键与会话/审计记录使用。
// 只有显式信任反向代理时才读 X-Forwarded-For，且只取最右侧的合法地址：
// 那是边缘代理追加的一跳，左侧的值全部可由客户端伪造。X-Real-IP 与
// True-Client-IP 在任何配置下都不采信，它们不由我们的 Caddy 写入。
func (h *Handlers) clientIP(r *http.Request) string {
	if h.cfg.TrustProxy {
		if ip := rightmostForwardedIP(r.Header.Values("X-Forwarded-For")); ip != "" {
			return ip
		}
	}
	return remoteIP(r)
}

func rightmostForwardedIP(values []string) string {
	for i := len(values) - 1; i >= 0; i-- {
		parts := strings.Split(values[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			candidate := strings.TrimSpace(parts[j])
			if candidate == "" {
				continue
			}
			if ip := net.ParseIP(candidate); ip != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handlers) audit(r *http.Request, actor *int64, action, targetType, targetID string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		h.log.Warn("audit detail marshal failed", "action", action, "error", err)
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	if err := h.q.InsertAuditLog(r.Context(), db.InsertAuditLogParams{
		ActorUserID: actorID,
		Action:      action,
		TargetType:  pgtype.Text{String: targetType, Valid: targetType != ""},
		TargetID:    pgtype.Text{String: targetID, Valid: targetID != ""},
		Detail:      raw,
		Ip:          h.clientIP(r),
	}); err != nil {
		h.log.Error("audit log insert failed", "action", action, "error", err)
	}
}

// auditEvent records a write against one event. Audit failures are logged but
// never fail the request: the user's change already happened at that point.
func (h *Handlers) auditEvent(r *http.Request, actor *int64, eventID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		h.log.Warn("event audit detail marshal failed", "action", action, "error", err)
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	if err := h.q.InsertEventAuditLog(r.Context(), db.InsertEventAuditLogParams{
		ActorUserID: actorID,
		EventID:     pgtype.Int8{Int64: eventID, Valid: eventID > 0},
		Action:      action,
		TargetType:  pgtype.Text{String: "event", Valid: true},
		TargetID:    pgtype.Text{String: strconv.FormatInt(eventID, 10), Valid: eventID > 0},
		Detail:      raw,
		Ip:          h.clientIP(r),
	}); err != nil {
		h.log.Error("event audit insert failed", "action", action, "event_id", eventID, "error", err)
	}
}
