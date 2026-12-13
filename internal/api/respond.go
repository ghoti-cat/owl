package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/protocol/tapo"
	"github.com/ghoti-cat/owl/internal/store"
)

// errorBody is the JSON envelope returned for every API error.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// apiError is an error carrying an HTTP status and a stable machine code.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func newError(status int, code, message string) *apiError {
	return &apiError{status: status, code: code, message: message}
}

func badRequest(message string) *apiError {
	return newError(http.StatusBadRequest, "bad_request", message)
}

func unauthorized(message string) *apiError {
	return newError(http.StatusUnauthorized, "unauthorized", message)
}

func forbidden(message string) *apiError {
	return newError(http.StatusForbidden, "forbidden", message)
}

func notFound(message string) *apiError {
	return newError(http.StatusNotFound, "not_found", message)
}

func tooManyRequests(message string) *apiError {
	return newError(http.StatusTooManyRequests, "rate_limited", message)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write json response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// writeErr maps an error to the JSON error envelope.
func writeErr(w http.ResponseWriter, err error) {
	if ae, ok := errors.AsType[*apiError](err); ok {
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	status, code := classify(err)
	if status == http.StatusInternalServerError {
		if errors.Is(err, context.Canceled) {
			slog.Debug("api request canceled", "error", err)
		} else {
			slog.Error("api request failed", "error", err)
		}
		writeError(w, status, code, "internal server error")
		return
	}
	writeError(w, status, code, err.Error())
}

// classify maps domain errors to HTTP status codes and stable error codes.
func classify(err error) (int, string) {
	table := []struct {
		target error
		status int
		code   string
	}{
		{store.ErrNotFound, http.StatusNotFound, "not_found"},
		{media.ErrCameraNotFound, http.StatusNotFound, "not_found"},
		{store.ErrInvalid, http.StatusBadRequest, "invalid_argument"},
		{auth.ErrPasswordTooShort, http.StatusBadRequest, "password_too_short"},
		{auth.ErrOAuth2Disabled, http.StatusNotFound, "oauth2_disabled"},
		{auth.ErrInvalidOAuth2State, http.StatusBadRequest, "invalid_oauth2_state"},
		{auth.ErrInvalidToken, http.StatusUnauthorized, "invalid_token"},
		{auth.ErrTokenExpired, http.StatusUnauthorized, "token_expired"},
		{store.ErrUnauthorized, http.StatusUnauthorized, "unauthorized"},
		{store.ErrLastAdmin, http.StatusConflict, "last_admin"},
		{store.ErrConflict, http.StatusConflict, "conflict"},
		{media.ErrCameraPrivacy, http.StatusConflict, "camera_privacy"},
		{media.ErrCameraDisabled, http.StatusConflict, "camera_disabled"},
		{media.ErrStreamUnavailable, http.StatusServiceUnavailable, "stream_unavailable"},
		{tapo.ErrUnsupported, http.StatusBadRequest, "unsupported"},
		{tapo.ErrThirdPartyDisabled, http.StatusBadGateway, "tapo_third_party_disabled"},
		{tapo.ErrAuthFailed, http.StatusBadGateway, "tapo_auth_failed"},
	}
	for _, e := range table {
		if errors.Is(err, e.target) {
			return e.status, e.code
		}
	}
	return http.StatusInternalServerError, "internal_error"
}

const maxJSONBodyBytes = 1 << 20

// decodeJSON decodes an optional JSON request body (up to 1 MiB) into v. An
// empty body is accepted and leaves v untouched; oversized bodies and trailing
// non-whitespace data are rejected.
func decodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
	if err != nil {
		return badRequest("read request body: " + err.Error())
	}
	if len(data) > maxJSONBodyBytes {
		return badRequest("JSON body exceeds 1 MiB limit")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return badRequest("invalid JSON body: " + err.Error())
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return badRequest("invalid JSON body: unexpected trailing data")
	}
	return nil
}

func queryInt(r *http.Request, name string) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, badRequest("invalid integer query parameter " + name)
	}
	return n, nil
}

func queryBool(r *http.Request, name string) bool {
	b, err := strconv.ParseBool(strings.TrimSpace(r.URL.Query().Get(name)))
	return err == nil && b
}

func queryTime(r *http.Request, name string) (*time.Time, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, badRequest("invalid RFC3339 timestamp query parameter " + name)
		}
	}
	utc := t.UTC()
	return &utc, nil
}
