package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"homie/internal/monitor"
	"homie/internal/release"
	"homie/internal/store"
)

func TestReleaseAlert(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "homie-release.json"), []byte(`{"latest":"v2.1.0","successful":123,"url":"https://example.org/unsafe"}`), 0600); err != nil {
		t.Fatal(err)
	}
	st, _ := store.Open(dir)
	mon, _ := monitor.Open(dir)
	s := Server{Store: st, Monitor: mon, Releases: release.New(dir, "v2.0.0")}
	h := s.Handler()
	for _, method := range []string{"POST", "GET"} {
		req := httptest.NewRequest(method, "/api/homie/release", nil)
		req.Header.Set("X-Homie", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	check := func(want bool) {
		w := httptest.NewRecorder()
		s.alerts(w, httptest.NewRequest("GET", "/", nil))
		if strings.Contains(w.Body.String(), "settings/updates") != want {
			t.Fatal(w.Body)
		}
	}
	check(true)
	s.dismiss(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(`{"key":"homie-release:v2.1.0"}`)))
	check(false)
	s.Releases = release.New(dir, "v2.1.0")
	if s.Releases.Status().Available || strings.Contains(s.Releases.Status().URL, "example.org") {
		t.Fatal(s.Releases.Status())
	}
}

type testInstaller struct {
	job      release.Job
	requests int
}

func (i *testInstaller) Enabled() bool     { return true }
func (i *testInstaller) Last() release.Job { return i.job }
func (i *testInstaller) Start(r release.Request) (release.Job, error) {
	i.requests++
	i.job = release.Job{Phase: "download", Version: r.Version}
	return i.job, nil
}

func TestInstallRequiresIdleAndConfirmation(t *testing.T) {
	dir := t.TempDir()
	digest := "sha256:" + strings.Repeat("1", 64)
	if err := os.WriteFile(filepath.Join(dir, "homie-release.json"), []byte(`{"latest":"v0.1.5","package":"homie-v0.1.5-linux-amd64.tar.gz","digest":"`+digest+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateConfig(func(c *store.Config) { c.PasswordHash = "fixture" }); err != nil {
		t.Fatal(err)
	}
	installer := &testInstaller{}
	s := Server{Store: st, Installer: installer, Releases: release.New(dir, "v0.1.4")}
	h := s.Handler()
	login := httptest.NewRecorder()
	s.setSession(login, httptest.NewRequest("GET", "/", nil))
	call := func(method, path, body string, auth bool, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Homie", "1")
		if auth {
			req.AddCookie(login.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	body := `{"version":"v0.1.5","digest":"` + digest + `","confirm":true}`
	const path = "/api/homie/install"
	call("POST", path, body, false, 401)
	for _, bad := range []string{strings.Replace(body, "true", "false", 1), strings.Replace(body, "v0.1.5", "v0.1.6", 1), strings.Replace(body, digest, "changed", 1)} {
		call("POST", path, bad, true, 409)
	}
	s.work.RLock()
	call("POST", path, body, true, 409)
	s.work.RUnlock()
	if installer.requests != 0 {
		t.Fatal("started without approval")
	}
	if !strings.Contains(call("GET", "/api/homie/release", "", true, 200), `"installable":true`) {
		t.Fatal("missing update action")
	}
	call("POST", path, body, true, 202)
	call("POST", path, body, true, 409)
	call("POST", "/api/updates/scan", "{}", true, 409)
	if !strings.Contains(call("GET", "/api/homie/release", "", true, 200), `"phase":"download"`) {
		t.Fatal("cannot poll")
	}
	if installer.requests != 1 {
		t.Fatal("duplicate install")
	}
}
