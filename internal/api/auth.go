package api

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/store"
)

type authProvidersResponse struct {
	LocalEnabled bool                `json:"local_enabled"`
	OAuth2       oauth2ProviderState `json:"oauth2"`
}

type oauth2ProviderState struct {
	Enabled      bool   `json:"enabled"`
	ProviderName string `json:"provider_name"`
	LoginURL     string `json:"login_url"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Token     string        `json:"token"`
	ExpiresAt time.Time     `json:"expires_at"`
	Principal AuthPrincipal `json:"principal"`
}

type streamTokenResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *Server) handleAuthProviders(w http.ResponseWriter, _ *http.Request) {
	enabled := s.oauth2 != nil && s.oauth2.Enabled()
	providerName := "OAuth2"
	if s.oauth2 != nil {
		providerName = s.oauth2.ProviderName()
	}
	writeJSON(w, http.StatusOK, authProvidersResponse{
		LocalEnabled: true,
		OAuth2: oauth2ProviderState{
			Enabled:      enabled,
			ProviderName: providerName,
			LoginURL:     "/api/v1/auth/oauth2/start",
		},
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.allowLogin(r) {
		w.Header().Set("Retry-After", "1")
		writeErr(w, tooManyRequests("too many login attempts; please try again later"))
		return
	}
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeErr(w, badRequest("username and password are required"))
		return
	}

	user, err := s.store.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.auditLog(r.Context(), AuthPrincipal{Username: req.Username}, "auth.login", "user", req.Username, "failed", "unknown user")
			writeErr(w, unauthorized("invalid username or password"))
			return
		}
		writeErr(w, err)
		return
	}
	if user.AuthProvider != store.ProviderLocal || !auth.VerifyPassword(req.Password, user.PasswordHash) {
		s.auditLog(r.Context(), AuthPrincipal{ID: user.ID, Username: user.Username}, "auth.login", "user", user.ID, "failed", "invalid credentials")
		writeErr(w, unauthorized("invalid username or password"))
		return
	}
	if user.Disabled {
		s.auditLog(r.Context(), AuthPrincipal{ID: user.ID, Username: user.Username}, "auth.login", "user", user.ID, "failed", "account disabled")
		writeErr(w, unauthorized("account is disabled"))
		return
	}

	sess, rawToken, err := s.store.CreateSession(r.Context(), user.ID, s.cfg.Auth.SessionTTL())
	if err != nil {
		writeErr(w, err)
		return
	}
	_ = s.store.TouchUserLastLogin(r.Context(), user.ID)
	setSessionCookie(w, r, rawToken, sess.ExpiresAt)

	principal := principalFromUser(user)
	s.auditLog(r.Context(), principal, "auth.login", "user", user.ID, "succeeded", "local login")
	writeJSON(w, http.StatusOK, loginResponse{
		Token:     rawToken,
		ExpiresAt: sess.ExpiresAt,
		Principal: principal,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	if id.sessionToken != "" {
		if err := s.store.DeleteSession(r.Context(), id.sessionToken); err != nil {
			return err
		}
	}
	clearSessionCookie(w, r)
	s.auditLog(r.Context(), id.principal, "auth.logout", id.principal.Kind, id.principal.ID, "succeeded", "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleAuthMe(w http.ResponseWriter, _ *http.Request, id authIdentity) error {
	writeJSON(w, http.StatusOK, id.principal)
	return nil
}

func (s *Server) handleStreamToken(w http.ResponseWriter, _ *http.Request, id authIdentity) error {
	scope := "media"
	if id.principal.Role == store.RoleRelay {
		scope = "media:live"
	}
	tok, exp := s.tokens.Sign(scope, id.principal.ID)
	writeJSON(w, http.StatusOK, streamTokenResponse{
		Token:     tok,
		ExpiresAt: exp,
	})
	return nil
}

func (s *Server) handleOAuth2Start(w http.ResponseWriter, r *http.Request) {
	if s.oauth2 == nil || !s.oauth2.Enabled() {
		writeErr(w, auth.ErrOAuth2Disabled)
		return
	}
	authURL, _, err := s.oauth2.BeginAuth()
	if err != nil {
		writeErr(w, err)
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOAuth2Callback(w http.ResponseWriter, r *http.Request) {
	if s.oauth2 == nil || !s.oauth2.Enabled() {
		writeErr(w, auth.ErrOAuth2Disabled)
		return
	}
	q := r.URL.Query()
	if providerErr := strings.TrimSpace(q.Get("error")); providerErr != "" {
		desc := strings.TrimSpace(q.Get("error_description"))
		msg := "oauth2 provider error: " + providerErr
		if desc != "" {
			msg += ": " + desc
		}
		writeErr(w, badRequest(msg))
		return
	}

	ident, err := s.oauth2.ExchangeCallback(r.Context(), q.Get("state"), q.Get("code"))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidOAuth2State) {
			writeErr(w, err)
			return
		}
		writeErr(w, badRequest("oauth2 callback failed: "+err.Error()))
		return
	}

	user, err := s.store.UpsertOAuth2User(r.Context(), ident.Subject, ident.Email, ident.Username, ident.DisplayName, ident.Role)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.NotifyUpdate(TopicUsers)
	if user.Disabled {
		s.auditLog(r.Context(), principalFromUser(user), "auth.oauth2_login", "user", user.ID, "failed", "account disabled")
		writeErr(w, forbidden("account is disabled"))
		return
	}

	sess, rawToken, err := s.store.CreateSession(r.Context(), user.ID, s.cfg.Auth.SessionTTL())
	if err != nil {
		writeErr(w, err)
		return
	}
	_ = s.store.TouchUserLastLogin(r.Context(), user.ID)
	setSessionCookie(w, r, rawToken, sess.ExpiresAt)
	s.auditLog(r.Context(), principalFromUser(user), "auth.oauth2_login", "user", user.ID, "succeeded", s.oauth2.ProviderName())

	http.Redirect(w, r, "/", http.StatusFound)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string, expiresAt time.Time) {
	maxAge := max(int(time.Until(expiresAt).Seconds()), 1)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

func (s *Server) loginLimiterFor(r *http.Request) *rate.Limiter {
	if s.loginLimiters == nil {
		return nil
	}
	ip := loginClientIP(r)
	s.loginRateMu.Lock()
	lim, ok := s.loginLimiters.Get(ip)
	if !ok {
		lim = rate.NewLimiter(s.loginRateLimit, s.loginRateBurst)
		s.loginLimiters.Add(ip, lim)
	}
	s.loginRateMu.Unlock()
	return lim
}

func (s *Server) allowLogin(r *http.Request) bool {
	lim := s.loginLimiterFor(r)
	return lim == nil || lim.Allow()
}

func loginClientIP(r *http.Request) string {
	addr := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	if addr != "" {
		return addr
	}
	return "unknown"
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}
