package api

import (
	"fmt"
	"net/http"

	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/store"
)

type createUserRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Role        string `json:"role"`
}

type updateUserRequest struct {
	DisplayName *string `json:"display_name"`
	Email       *string `json:"email"`
	Role        *string `json:"role"`
	Disabled    *bool   `json:"disabled"`
	Password    *string `json:"password"`
}

type createAPIKeyRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type createAPIKeyResponse struct {
	Key    store.APIKey `json:"key"`
	RawKey string       `json:"raw_key"`
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
	return nil
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req createUserRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		return err
	}
	user, err := s.store.CreateUser(r.Context(), store.CreateUserInput{
		Username:     req.Username,
		DisplayName:  req.DisplayName,
		Email:        req.Email,
		Role:         req.Role,
		AuthProvider: store.ProviderLocal,
		PasswordHash: hash,
	})
	if err != nil {
		return err
	}
	s.NotifyUpdate(TopicUsers)
	s.auditLog(r.Context(), id.principal, "user.create", "user", user.ID, "succeeded", user.Username)
	writeJSON(w, http.StatusCreated, user)
	return nil
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	targetID := r.PathValue("id")
	var req updateUserRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	upd := store.UpdateUserInput{
		DisplayName: req.DisplayName,
		Email:       req.Email,
		Role:        req.Role,
		Disabled:    req.Disabled,
	}
	if req.Password != nil && *req.Password != "" {
		hash, err := auth.HashPassword(*req.Password)
		if err != nil {
			return err
		}
		upd.PasswordHash = &hash
	}

	user, err := s.store.UpdateUser(r.Context(), targetID, upd)
	if err != nil {
		return err
	}
	s.NotifyUpdate(TopicUsers)
	s.auditLog(r.Context(), id.principal, "user.update", "user", user.ID, "succeeded", user.Username)
	writeJSON(w, http.StatusOK, user)
	return nil
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	targetID := r.PathValue("id")
	if err := s.store.DeleteUser(r.Context(), targetID); err != nil {
		return err
	}
	s.NotifyUpdate(TopicUsers)
	s.auditLog(r.Context(), id.principal, "user.delete", "user", targetID, "succeeded", "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	keys, err := s.store.ListAPIKeys(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
	return nil
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req createAPIKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	key, rawKey, err := s.store.CreateAPIKey(r.Context(), req.Name, req.Role)
	if err != nil {
		return err
	}
	s.NotifyUpdate(TopicKeys)
	s.auditLog(r.Context(), id.principal, "key.create", "api_key", key.ID, "succeeded", key.Name)
	writeJSON(w, http.StatusCreated, createAPIKeyResponse{
		Key:    key,
		RawKey: rawKey,
	})
	return nil
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	targetID := r.PathValue("id")
	if err := s.store.DeleteAPIKey(r.Context(), targetID); err != nil {
		return err
	}
	s.NotifyUpdate(TopicKeys)
	s.auditLog(r.Context(), id.principal, "key.delete", "api_key", targetID, "succeeded", "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListLogs(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	logs, err := s.store.ListLogs(r.Context(), store.LogFilter{
		Action: q.Get("action"),
		Status: q.Get("status"),
		Query:  q.Get("q"),
		Limit:  limit,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
	return nil
}

func (s *Server) handleGetSystemSettings(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	settings, err := s.getEffectiveSettings(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, settings)
	return nil
}

func (s *Server) handleUpdateSystemSettings(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req store.SystemSettingsUpdate
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	updated, err := s.store.UpdateSystemSettings(r.Context(), s.defaultSystemSettings(), req)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf(
		"min_free_bytes=%d min_free_percent=%g max_storage_bytes=%d default_retention_days=%d event_snapshot_min_interval_sec=%d",
		updated.MinFreeBytes,
		updated.MinFreePercent,
		updated.MaxStorageBytes,
		updated.DefaultRetentionDays,
		updated.EventSnapshotMinIntervalSec,
	)
	s.NotifyUpdate(TopicSettings, TopicStorage, TopicOverview)
	s.auditLog(r.Context(), id.principal, "system.settings_update", "system", "settings", "succeeded", detail)
	s.TriggerAutoPrune()
	writeJSON(w, http.StatusOK, updated)
	return nil
}
