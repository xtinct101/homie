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
