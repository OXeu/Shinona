package httpauth

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/imagedata"
)

const adminPageSize = 25

func (h *Handler) accountRoutes(mux httpserver.Routes, post func(http.Handler) http.Handler) {
	accountPost := func(handler http.HandlerFunc) http.Handler { return post(h.RequireUser(handler)) }
	mux.Handle("POST /auth/account/profile", accountPost(h.profile))
	mux.Handle("GET /auth/account/avatar/{owner}/{version}", h.RequireUser(http.HandlerFunc(h.avatar)))
	mux.Handle("GET /auth/admin/users", h.RequireUser(http.HandlerFunc(h.accounts)))
	mux.Handle("POST /auth/admin/users/{id}/access", accountPost(h.changeAccess))
	mux.Handle("POST /auth/admin/users/{id}/delete", accountPost(h.deleteAccount))
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name         string
		Avatar       string
		RemoveAvatar bool
	}
	limit := base64.StdEncoding.EncodedLen(auth.MaxAvatarBytes)
	if !accountInput(w, r, &input, int64(limit)+4096) {
		return
	}
	change := auth.ProfileChange{Name: input.Name}
	switch {
	case input.RemoveAvatar && input.Avatar != "":
		h.accountError(w, auth.ErrAvatar)
		return
	case input.RemoveAvatar:
		change.Avatar = &auth.Avatar{}
	case input.Avatar != "":
		image, mediaType := imagedata.Decode(input.Avatar, auth.MaxAvatarBytes)
		if image == nil {
			h.accountError(w, auth.ErrAvatar)
			return
		}
		change.Avatar = &auth.Avatar{MediaType: mediaType, Data: image}
	}
	user, err := h.service.UpdateProfile(r.Context(), change)
	if err != nil {
		h.accountError(w, err)
		return
	}
	h.respond(w, &user)
}

func (h *Handler) avatar(w http.ResponseWriter, r *http.Request) {
	avatar, err := h.service.Avatar(r.Context(), r.PathValue("owner"), r.PathValue("version"))
	if err != nil {
		h.accountError(w, err)
		return
	}
	w.Header().Set("Content-Type", avatar.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if _, err := w.Write(avatar.Data); err != nil {
		h.logger.Debug("write account avatar", "error", err)
	}
}

func (h *Handler) accounts(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	search, offset := query.Get("search"), 0
	if raw := query.Get("offset"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 31)
		if err != nil {
			httpserver.WriteError(w, http.StatusBadRequest, "AUTH_INVALID_REQUEST", "Invalid account list offset.")
			return
		}
		offset = int(parsed)
	}
	if len(search) > 256 {
		httpserver.WriteError(w, http.StatusBadRequest, "AUTH_INVALID_REQUEST", "Account search is too long.")
		return
	}
	page, err := h.service.ListAccounts(r.Context(), search, offset, adminPageSize)
	if err != nil {
		h.accountError(w, err)
		return
	}
	users := make([]userResponse, 0, len(page.Users))
	for _, user := range page.Users {
		users = append(users, publicUser(user))
	}
	h.writeJSON(w, struct {
		Users []userResponse `json:"users"`
		Total int64          `json:"total"`
		Limit int            `json:"limit"`
	}{users, page.Total, adminPageSize})
}

func (h *Handler) changeAccess(w http.ResponseWriter, r *http.Request) {
	var input auth.AccountAccess
	if !accountInput(w, r, &input, 4096) {
		return
	}
	if (input.Admin == nil) == (input.Disabled == nil) {
		httpserver.WriteError(w, http.StatusBadRequest, "AUTH_INVALID_REQUEST", "Change one account access setting at a time.")
		return
	}
	user, err := h.service.SetAccountAccess(r.Context(), r.PathValue("id"), input)
	if err != nil {
		h.accountError(w, err)
		return
	}
	h.writeJSON(w, publicUser(user))
}

func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if !accountInput(w, r, &struct{}{}, 4096) {
		return
	}
	target := r.PathValue("id")
	if err := h.service.DeleteAccount(r.Context(), target); err != nil {
		h.accountError(w, err)
		return
	}
	if after := h.config().AccountDeleted; after != nil {
		after(target)
	}
	w.WriteHeader(http.StatusNoContent)
}

func accountInput(w http.ResponseWriter, r *http.Request, input any, size int64) bool {
	if err := httpserver.DecodeStrictJSON(w, r, size, input); err == nil {
		return true
	}
	httpserver.WriteError(w, http.StatusBadRequest, "AUTH_INVALID_REQUEST", "Invalid account request.")
	return false
}

func (h *Handler) accountError(w http.ResponseWriter, err error) {
	var code string
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, auth.ErrName):
		code = "ACCOUNT_INVALID_NAME"
	case errors.Is(err, auth.ErrAvatar):
		code = "ACCOUNT_INVALID_AVATAR"
	case errors.Is(err, auth.ErrAdminRequired):
		code, status = "ADMIN_REQUIRED", http.StatusForbidden
	case errors.Is(err, auth.ErrAdminSelf):
		code, status = "ACCOUNT_ADMIN_SELF", http.StatusForbidden
	case errors.Is(err, auth.ErrAccountMissing):
		code, status = "ACCOUNT_NOT_FOUND", http.StatusNotFound
	default:
		h.failure(w, err)
		return
	}
	httpserver.WriteError(w, status, code, err.Error())
}
