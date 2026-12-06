package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/avatar"
	"github.com/decimo/shrike/internal/store/db"
)

func avatarURL(path pgtype.Text) any {
	if !path.Valid || path.String == "" {
		return nil
	}
	return "/uploads/" + path.String
}

func (h *Handlers) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, avatar.MaxUploadBytes+(1<<20))
	if err := r.ParseMultipartForm(avatar.MaxUploadBytes + (1 << 20)); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片不能超过 2MB")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少图片文件")
		return
	}
	defer file.Close()
	rel, err := avatar.Save(h.cfg.UploadDir, file)
	switch {
	case errors.Is(err, avatar.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片不能超过 2MB")
		return
	case errors.Is(err, avatar.ErrUnsupported):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "只支持 PNG 或 JPEG")
		return
	case errors.Is(err, avatar.ErrDimensions):
		writeError(w, http.StatusBadRequest, "bad_dimensions", "图片边长需在 32–1024 之间")
		return
	case err != nil:
		h.log.Error("save avatar failed", "error", err, "user_id", su.UserID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	old, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		_ = avatar.Remove(h.cfg.UploadDir, rel)
		writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
		return
	}
	if err := h.q.UpdateUserAvatar(r.Context(), db.UpdateUserAvatarParams{ID: su.UserID, AvatarPath: pgtype.Text{String: rel, Valid: true}}); err != nil {
		h.log.Error("update avatar failed", "error", err, "user_id", su.UserID)
		_ = avatar.Remove(h.cfg.UploadDir, rel)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if old.AvatarPath.Valid && old.AvatarPath.String != "" {
		if err := avatar.Remove(h.cfg.UploadDir, old.AvatarPath.String); err != nil {
			h.log.Warn("remove old avatar failed", "error", err, "user_id", su.UserID)
		}
	}
	h.audit(r, &su.UserID, "account.avatar.updated", "user", strconv.FormatInt(su.UserID, 10), map[string]string{"path": rel})
	writeJSON(w, http.StatusCreated, map[string]string{"avatar_url": "/uploads/" + rel})
}

func (h *Handlers) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	user, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
		return
	}
	if err := h.q.UpdateUserAvatar(r.Context(), db.UpdateUserAvatarParams{ID: su.UserID, AvatarPath: pgtype.Text{}}); err != nil {
		h.log.Error("clear avatar failed", "error", err, "user_id", su.UserID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if user.AvatarPath.Valid && user.AvatarPath.String != "" {
		if err := avatar.Remove(h.cfg.UploadDir, user.AvatarPath.String); err != nil {
			h.log.Warn("remove avatar file failed", "error", err, "user_id", su.UserID)
		}
	}
	h.audit(r, &su.UserID, "account.avatar.deleted", "user", strconv.FormatInt(su.UserID, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

// uploadsHandler serves the upload directory read-only. Paths ending in "/"
// (the FileServer's directory-listing form) are rejected so filenames never
// appear in a generated index.
func uploadsHandler(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/uploads/" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.StripPrefix("/uploads/", fs).ServeHTTP(w, r)
	})
}
