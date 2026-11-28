package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

var errMissingSession = errors.New("missing ceremony session")

// HTTP JSON API for the embedded auth service. Mounted by the Go server at
// /api/auth/* — the same paths the TS Better Auth layer uses, so the login
// UI can cut over without URL changes. Sessions travel in the oc_session
// cookie (a distinct name from better-auth.session_token, so both stacks run
// side-by-side); state-changing calls after login require the X-CSRF-Token
// header matching the session's CSRF token.

// Handler serves the auth API.
type Handler struct {
	Svc          *Service
	CookieSecure bool
}

const sessionCookie = "oc_session"

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/",
		Expires: exp, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: h.CookieSecure,
	})
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.CookieSecure})
}

func (h *Handler) sessionFrom(r *http.Request) *Session {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	s, err := h.Svc.Authenticate(c.Value)
	if err != nil {
		return nil
	}
	return s
}

// requireSession resolves the session and enforces CSRF on writes.
func (h *Handler) requireSession(w http.ResponseWriter, r *http.Request, checkCSRF bool) *Session {
	s := h.sessionFrom(r)
	if s == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return nil
	}
	if checkCSRF && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete) {
		if r.Header.Get("X-CSRF-Token") == "" || r.Header.Get("X-CSRF-Token") != s.CSRFToken {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "csrf"})
			return nil
		}
	}
	return s
}

// RegisterRoutes mounts the auth API on mux under /api/auth/.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"enabled": true, "engine": "go",
			"oidc":  map[string]any{"configured": h.Svc.cfg.OIDCIssuer != ""},
			"local": map[string]any{"enabled": true},
		})
	})
	mux.HandleFunc("/api/auth/register", h.handleRegister)
	mux.HandleFunc("/api/auth/login", h.handleLogin)
	mux.HandleFunc("/api/auth/logout", h.handleLogout)
	mux.HandleFunc("/api/auth/me", h.handleMe)
	mux.HandleFunc("/api/auth/delete-account", h.handleDeleteAccount)
	mux.HandleFunc("/api/auth/totp/begin", h.handleTOTPBegin)
	mux.HandleFunc("/api/auth/totp/confirm", h.handleTOTPConfirm)
	mux.HandleFunc("/api/auth/totp/verify", h.handleTOTPVerify)
	mux.HandleFunc("/api/auth/passkey/register/begin", h.handlePasskeyRegBegin)
	mux.HandleFunc("/api/auth/passkey/register/finish", h.handlePasskeyRegFinish)
	mux.HandleFunc("/api/auth/passkey/login/begin", h.handlePasskeyLoginBegin)
	mux.HandleFunc("/api/auth/passkey/login/finish", h.handlePasskeyLoginFinish)
	mux.HandleFunc("/api/auth/oidc/begin", h.handleOIDCBegin)
	mux.HandleFunc("/api/auth/oidc/callback", h.handleOIDCCallback)
}

func decodeBody(r *http.Request, out any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(out)
}

func ipOf(r *http.Request) string {
	if ip := r.Header.Get("X-Forwarded-For"); ip != "" {
		return ip
	}
	return r.RemoteAddr
}

func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "method"})
		return
	}
	var in struct {
		Email, Username, Password string
	}
	if err := decodeBody(r, &in); err != nil {
		writeJSON(w, 400, map[string]any{"error": "bad_request"})
		return
	}
	st, err := h.Svc.Register(in.Email, in.Username, in.Password, ipOf(r))
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	h.setSessionCookie(w, st.Token, st.ExpiresAt)
	writeJSON(w, 200, map[string]any{"user": publicUser(st.User), "csrfToken": st.CSRFToken})
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"error": "method"})
		return
	}
	var in struct {
		Email, Password, TOTP string
	}
	if err := decodeBody(r, &in); err != nil {
		writeJSON(w, 400, map[string]any{"error": "bad_request"})
		return
	}
	st, err := h.Svc.Login(in.Email, in.Password, ipOf(r))
	if err != nil {
		writeJSON(w, 401, map[string]any{"error": "invalid credentials"})
		return
	}
	// Step-up: TOTP-enrolled users must present a code or backup code too.
	u, _ := h.Svc.store.FindUserByID(st.User.ID)
	if u != nil && u.TOTPEnabled {
		if err := h.Svc.VerifyTOTP(u.ID, in.TOTP); err != nil {
			_ = h.Svc.Logout(st.ID)
			writeJSON(w, 401, map[string]any{"error": "totp_required"})
			return
		}
	}
	h.setSessionCookie(w, st.Token, st.ExpiresAt)
	writeJSON(w, 200, map[string]any{"user": publicUser(st.User), "csrfToken": st.CSRFToken})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	_ = h.Svc.Logout(s.ID)
	h.clearSessionCookie(w)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	s := h.sessionFrom(r)
	if s == nil {
		writeJSON(w, 401, map[string]any{"error": "unauthorized"})
		return
	}
	writeJSON(w, 200, map[string]any{"user": publicUser(s.User), "csrfToken": s.CSRFToken})
}

func (h *Handler) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	if err := h.Svc.DeleteAccount(s.User.ID); err != nil {
		writeJSON(w, 500, map[string]any{"error": "delete_failed"})
		return
	}
	h.clearSessionCookie(w)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (h *Handler) handleTOTPBegin(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	secret, qr, err := h.Svc.BeginTOTP(s.User.ID, s.User.Email, "Overlay Companion")
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"secret": secret, "qrPNG": qr})
}

func (h *Handler) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeJSON(w, 400, map[string]any{"error": "bad_request"})
		return
	}
	if err := h.Svc.ConfirmTOTP(s.User.ID, in.Code); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (h *Handler) handleTOTPVerify(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeJSON(w, 400, map[string]any{"error": "bad_request"})
		return
	}
	if err := h.Svc.VerifyTOTP(s.User.ID, in.Code); err != nil {
		writeJSON(w, 401, map[string]any{"error": "invalid"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// Passkey ceremonies: the client holds SessionData between begin/finish
// (server stays stateless); the user must already be logged in to register.

func (h *Handler) handlePasskeyRegBegin(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	opts, session, err := h.Svc.BeginPasskeyRegistration(s.User.ID)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"options": opts, "session": session})
}

// webAuthnSession decodes the ceremony session the client echoes back in
// X-WebAuthn-Session (base64url JSON). The request body stays untouched for
// the library, which parses the credential response itself.
func webAuthnSession(r *http.Request) (webauthn.SessionData, error) {
	var session webauthn.SessionData
	raw := r.Header.Get("X-WebAuthn-Session")
	if raw == "" {
		return session, errMissingSession
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return session, err
	}
	if err := json.Unmarshal(b, &session); err != nil {
		return session, err
	}
	return session, nil
}

func (h *Handler) handlePasskeyRegFinish(w http.ResponseWriter, r *http.Request) {
	s := h.requireSession(w, r, true)
	if s == nil {
		return
	}
	session, err := webAuthnSession(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "missing ceremony session"})
		return
	}
	if err := h.Svc.FinishPasskeyRegistration(s.User.ID, session, r); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (h *Handler) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if err := decodeBody(r, &in); err != nil || in.Email == "" {
		writeJSON(w, 400, map[string]any{"error": "email required"})
		return
	}
	opts, session, err := h.Svc.BeginPasskeyLoginByEmail(in.Email)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"options": opts, "session": session})
}

func (h *Handler) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	// Email travels in the query (body belongs to the credential response).
	in.Email = r.URL.Query().Get("email")
	session, err := webAuthnSession(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "missing ceremony session"})
		return
	}
	st, err := h.Svc.FinishPasskeyLoginByEmail(in.Email, session, r, ipOf(r))
	if err != nil {
		writeJSON(w, 401, map[string]any{"error": err.Error()})
		return
	}
	h.setSessionCookie(w, st.Token, st.ExpiresAt)
	writeJSON(w, 200, map[string]any{"user": publicUser(st.User), "csrfToken": st.CSRFToken})
}

// OIDC: begin returns url+state+verifier; the client stores state/verifier in
// a short-lived cookie and returns them to callback.

func (h *Handler) handleOIDCBegin(w http.ResponseWriter, r *http.Request) {
	redirect := r.URL.Query().Get("redirect_uri")
	if redirect == "" {
		writeJSON(w, 400, map[string]any{"error": "redirect_uri required"})
		return
	}
	url, state, verifier, err := h.Svc.BeginOIDCLogin(r.Context(), redirect)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "oc_oauth", Value: state + "." + verifier, Path: "/", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.CookieSecure})
	writeJSON(w, 200, map[string]any{"url": url})
}

func (h *Handler) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	oc, err := r.Cookie("oc_oauth")
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "oauth session expired"})
		return
	}
	var state, verifier string
	if n, _ := splitOnce(oc.Value, "."); n != "" {
		state, verifier = n, oc.Value[len(n)+1:]
	}
	q := r.URL.Query()
	redirect := q.Get("redirect_uri")
	if redirect == "" {
		writeJSON(w, 400, map[string]any{"error": "redirect_uri required"})
		return
	}
	st, err := h.Svc.FinishOIDCLogin(r.Context(), redirect, state, verifier, q.Get("state"), q.Get("code"), ipOf(r))
	if err != nil {
		writeJSON(w, 401, map[string]any{"error": err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "oc_oauth", Value: "", Path: "/", MaxAge: -1})
	h.setSessionCookie(w, st.Token, st.ExpiresAt)
	writeJSON(w, 200, map[string]any{"user": publicUser(st.User), "csrfToken": st.CSRFToken})
}

func publicUser(u *User) map[string]any {
	return map[string]any{"id": u.ID, "email": u.Email, "username": u.Username, "role": u.Role, "totpEnabled": u.TOTPEnabled}
}

func splitOnce(s, sep string) (string, string) {
	for i := 0; i+len(sep) <= len(s); i++ {
		if s[i:i+len(sep)] == sep {
			return s[:i], s[i+len(sep):]
		}
	}
	return "", ""
}
