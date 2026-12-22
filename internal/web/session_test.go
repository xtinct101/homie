package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"homie/internal/store"
)

func sessionServer(t *testing.T) (*Server, http.Handler) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateConfig(func(c *store.Config) { c.PasswordHash, c.SetupCode = HashPassword("correct horse"), "" })
	s := &Server{Store: st}
	return s, s.Handler()
}

func post(h http.Handler, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("X-Homie", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func signIn(t *testing.T, h http.Handler) *http.Cookie {
	w := post(h, "/api/login", `{"password":"correct horse"}`, nil)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatal(w.Code, w.Body)
	}
	return w.Result().Cookies()[0]
}

// A wrong current password right after a restart must not block sign-ins.
func TestWrongCurrentPassword(t *testing.T) {
	s, h := sessionServer(t)
	cookie := signIn(t, h)
	s.fails = nil // as after a restart
	if w := post(h, "/api/settings/password", `{"old":"nope","new":"another horse"}`, cookie); w.Code != http.StatusForbidden {
		t.Fatal(w.Code, w.Body)
	}
	signIn(t, h)
	for range 9 {
		s.fails["192.0.2.1"] = append(s.fails["192.0.2.1"], s.fails["192.0.2.1"][0])
	}
	if w := post(h, "/api/settings/password", `{"old":"nope","new":"another horse"}`, cookie); w.Code != http.StatusTooManyRequests {
		t.Fatal("password changes aren't limited", w.Code)
	}
}

func TestSignOutEndsTheSession(t *testing.T) {
	s, h := sessionServer(t)
	cookie := signIn(t, h)
	authed := func() bool {
		req := httptest.NewRequest("GET", "/", nil)
		req.AddCookie(cookie)
		return s.valid(req)
	}
	if !authed() {
		t.Fatal("not signed in")
	}
	if w := post(h, "/api/logout", "", cookie); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if authed() {
		t.Fatal("a copy of the cookie still works")
	}
	again, err := store.Open(s.Store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	s.Store = again
	if authed() {
		t.Fatal("the cookie works again after a restart")
	}
	post(h, "/api/logout", "", &http.Cookie{Name: cookieName, Value: "9999999999.junk"})
	if n := len(s.Store.Config().SignedOut); n != 1 {
		t.Fatal("kept a cookie Homie never made", n)
	}
}
