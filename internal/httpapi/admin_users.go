package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/store"
	"github.com/decimo/shrike/internal/store/db"
)

// 只有 username 唯一约束才能说明用户名被占用；其它 23505（例如未来新增的唯一索引）
// 不应被误报成用户名冲突。
func isUsernameTaken(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_username_key"
}

type adminUserRow struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	AvatarURL any       `json:"avatar_url"`
	CreatedAt time.Time `json:"created_at"`
}

type adminCreateUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (h *Handlers) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req adminCreateUserRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if req.Role != "user" && req.Role != "platform_admin" {
		writeError(w, http.StatusBadRequest, "invalid_role", "角色不合法")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := validateUsername(req.Username); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_username", msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		h.log.Error("hash password for admin-created user failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	user, err := h.q.CreateUser(r.Context(), db.CreateUserParams{
		Username: req.Username, PasswordHash: hash, GlobalRole: req.Role,
	})
	if err != nil {
		if isUsernameTaken(err) {
			writeError(w, http.StatusConflict, "username_taken", "用户名已被占用")
			return
		}
		h.log.Error("admin create user failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.created", "user", strconv.FormatInt(user.ID, 10),
		map[string]string{"username": user.Username, "role": user.GlobalRole})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}

func (h *Handlers) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "用户 ID 不合法")
		return
	}
	var req struct {
		Disabled *bool `json:"disabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.Disabled == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	user, err := store.SetUserDisabledSafe(r.Context(), h.pool, id, *req.Disabled)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrLastAdmin):
			writeError(w, http.StatusConflict, "last_admin", "不能禁用最后一个平台管理员")
		case errors.Is(err, pgx.ErrNoRows):
			writeError(w, http.StatusNotFound, "user_not_found", "用户不存在")
		default:
			h.log.Error("admin update user failed", "error", err, "user_id", id)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		}
		return
	}
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.disabled_changed", "user", strconv.FormatInt(id, 10),
		map[string]any{"disabled": user.Disabled})
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{"id": user.ID, "disabled": user.Disabled},
	})
}

func (h *Handlers) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "用户 ID 不合法")
		return
	}
	var req struct {
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	// 先确认目标存在：UpdatePassword 对不存在的 ID 是静默 no-op，
	// 否则重置一个不存在的用户会返回 200 并留下误导性的审计记录。
	if _, err := h.q.GetUserByID(r.Context(), id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user_not_found", "用户不存在")
			return
		}
		h.log.Error("admin reset password lookup failed", "error", err, "user_id", id)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		h.log.Error("hash reset password failed", "error", err, "user_id", id)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdatePassword(r.Context(), db.UpdatePasswordParams{ID: id, PasswordHash: hash}); err != nil {
		h.log.Error("admin reset password failed", "error", err, "user_id", id)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.DeleteUserSessions(r.Context(), id); err != nil {
		// 旧密码已经失效，不能让客户端误以为重置失败而重试；但必须记录，
		// 否则目标用户“重置后仍在线”的状态会无从追查。
		h.log.Error("delete sessions after admin password reset failed", "error", err, "user_id", id)
	}
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.password_reset", "user", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handlers) adminListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := h.q.ListUsers(r.Context())
	if err != nil {
		h.log.Error("admin list users failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]adminUserRow, 0, len(rows))
	for _, row := range rows {
		var created time.Time
		if row.CreatedAt.Valid {
			created = row.CreatedAt.Time
		}
		out = append(out, adminUserRow{
			ID: row.ID, Username: row.Username, Role: row.GlobalRole,
			Disabled: row.Disabled, AvatarURL: avatarURL(row.AvatarPath), CreatedAt: created,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}
