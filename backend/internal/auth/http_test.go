package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testHandler() *Handler {
	return &Handler{Svc: NewService(newFakeStore(), Config{}), CookieSecure: false}
}

func doReq(t *testing.T, h *Handler, method, path, body string, cookies []*http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var r *strings.Reader
	if body == "" {
		r = strings.NewReader("")
	} else {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHTTPRegisterMeLogout(t *testing.T) {
	h := testHandler()
	rec := doReq(t, h, "POST", "/api/auth/register", `{"email":"a@b.c","username":"a","password":"long-password-1"}`, nil, "")
	if rec.Code != 200 {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		User      map[string]any `json:"user"`
		CSRFToken string         `json:"csrfToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()

	rec = doReq(t, h, "GET", "/api/auth/me", "", cookies, "")
	if rec.Code != 200 {
		t.Fatalf("me: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(t, h, "POST", "/api/auth/logout", `{}`, cookies, created.CSRFToken)
	if rec.Code != 200 {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(t, h, "GET", "/api/auth/me", "", cookies, "")
	if rec.Code != 401 {
		t.Fatalf("expected revoked session, got %d", rec.Code)
	}
}
