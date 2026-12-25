package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homie/internal/monitor"
	"homie/internal/notify"
	"homie/internal/store"
)

func jobServer(t *testing.T) *Server {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	mon, err := monitor.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Store: st, Monitor: mon}
}

func alertText(s *Server) string {
	w := httptest.NewRecorder()
	s.alerts(w, httptest.NewRequest("GET", "/", nil))
	return w.Body.String()
}

func TestCheckThatCannotStart(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer srv.Close()
	s := jobServer(t)
	s.Store.UpdateConfig(func(c *store.Config) { c.PasswordHash, c.LearnDone, c.Notify = "x", true, srv.URL })
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.Local)
	if !s.checkDue(now) {
		t.Fatal("not due")
	}
	s.checkFailed(now, errors.New("sign in to ChatGPT or Claude first"))
	s.checkFailed(now.Add(30*time.Minute), errors.New("sign in to ChatGPT or Claude first"))
	if !s.checkDue(now.Add(time.Hour)) {
		t.Fatal("a failed start counts as today's check")
	}
	if out := alertText(s); !strings.Contains(out, "daily check can't start") || !strings.Contains(out, "sign in to ChatGPT") {
		t.Fatal(out)
	}
	delivered := func(want int32) {
		time.Sleep(200 * time.Millisecond)
		if sent.Load() != want {
			t.Fatal("want one phone alert a day, got", sent.Load(), want)
		}
	}
	delivered(1)
	s.checkFailed(now.Add(24*time.Hour), errors.New("still"))
	if f := s.Store.Config().CheckFailed; f.Day != "2026-12-23" || !f.Since.Equal(now) {
		t.Fatal(f)
	}
	delivered(2)
}

func TestInterruptedCheck(t *testing.T) {
	s := jobServer(t)
	c, _ := s.Store.NewConv("Daily check", "codex", "check", "")
	s.Store.Append(c.ID, map[string]any{"type": "turn", "status": "stopped"})
	s.closeInterruptedCheck()
	if out := alertText(s); !strings.Contains(out, "Daily check incomplete") {
		t.Fatal(out)
	}
	// A finished check that found nothing stays quiet.
	s = jobServer(t)
	c, _ = s.Store.NewConv("Daily check", "codex", "check", "")
	s.Store.Append(c.ID, map[string]any{"type": "turn", "status": "done"})
	s.closeInterruptedCheck()
	if out := alertText(s); strings.Contains(out, "incomplete") {
		t.Fatal(out)
	}
}

func TestPhoneAlertRetries(t *testing.T) {
	old := notifyWaits
	notifyWaits = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { notifyWaits = old }()
	var calls atomic.Int32
	code := func(n int32) int { return 200 }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code(calls.Add(1))) }))
	defer srv.Close()
	s := jobServer(t)
	s.Store.UpdateConfig(func(c *store.Config) { c.Notify = srv.URL })
	run := func(f func(int32) int) (int32, bool) {
		calls.Store(0)
		code = f
		s.deliver(srv.URL, notify.Message{Title: "x"})
		return calls.Load(), strings.Contains(alertText(s), "Phone alerts aren't arriving")
	}
	if n, shown := run(func(int32) int { return 503 }); n != 3 || !shown {
		t.Fatal("down", n, shown)
	}
	if n, shown := run(func(n int32) int { return map[bool]int{true: 200, false: 503}[n > 1] }); n != 2 || shown {
		t.Fatal("recovers", n, shown)
	}
	if n, shown := run(func(int32) int { return 403 }); n != 1 || !shown {
		t.Fatal("refused", n, shown)
	}
}
