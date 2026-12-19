package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homie/internal/agent"
	"homie/internal/labview"
	"homie/internal/monitor"
	"homie/internal/store"
)

func TestLabDashboard(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	st, _ := store.Open(dir)
	mon, _ := monitor.Open(dir)
	var protected []string
	s := &Server{Store: st, Monitor: mon, Lab: labview.New("testdata/lab", "", func() []string { return protected })}
	get := func() *labview.Lab {
		l, err := s.Lab.Get(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	l := get()
	if len(l.Nodes) != 1 || len(l.Nodes[0].Drives) != 1 || l.Nodes[0].Drives[0].Health != "PASSED" {
		t.Fatal("missing drive health")
	}
	if len(l.Containers) != 2 || len(l.Stacks) != 1 || l.Stacks[0].Running != 1 || l.Guests[0].Backup == 0 || !l.Guests[0].OnBoot || !l.Guests[0].DailyBackup || l.Guests[1].DailyBackup || len(l.Errors) != 0 {
		t.Fatalf("%+v", l)
	}
	c := l.Containers[0]
	if c.Health != "healthy" || c.Stats == nil || c.Stats.CPU != 135.4 || *c.Restarts != 0 {
		t.Fatal(c)
	}
	now := time.Now()
	mon.Record(l, now.Add(-time.Minute))
	mon.Record(l, now)
	w := httptest.NewRecorder()
	s.alerts(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), "indexer") || !strings.Contains(w.Body.String(), "Disk") {
		t.Fatal(w.Body)
	}
	w = httptest.NewRecorder()
	s.monitor(w, httptest.NewRequest("GET", "/?key=container/110/aa123&range=1h", nil))
	if !strings.Contains(w.Body.String(), "135.4") {
		t.Fatal(w.Body)
	}
	action := labview.Action{What: "stack", Guest: 110, Name: "media", Do: "restart"}
	plan := func() labview.Plan {
		b, _ := json.Marshal(action)
		w := httptest.NewRecorder()
		s.labPlan(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
		var p labview.Plan
		if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Token == "" {
			t.Fatal(w.Body)
		}
		return p
	}
	run := func(p labview.Plan, status int) string {
		b, _ := json.Marshal(struct {
			labview.Action
			Token string
		}{action, p.Token})
		w := httptest.NewRecorder()
		s.labRun(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
		if w.Code != status {
			t.Fatalf("got %d: %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	p := plan()
	protected = []string{"indexer"}
	run(p, 409)
	p = plan()
	if p.Protected != "indexer" {
		t.Fatal(p)
	}
	run(p, 200)
	run(p, 409)
	action.Do = "view"
	action.File = "/srv/media/compose.yml"
	if !strings.Contains(run(plan(), 200), "catalog:1.1") {
		t.Fatal("source missing")
	}
	action.Do = "save"
	action.Revision = labview.Digest("abc")
	text := "services: {}"
	action.Content = &text
	p = plan()
	text = "services: {unknown: {}}"
	run(p, 409)
	os.WriteFile(filepath.Join(dir, "error"), nil, 0600)
	if get().Guests[0].DockerError == "" {
		t.Fatal("missing host error")
	}
	os.WriteFile(filepath.Join(dir, "offline"), nil, 0600)
	if !get().Stale {
		t.Fatal("source failure mistaken for fresh data")
	}
	if _, err := s.Lab.Plan(context.Background(), action); err == nil {
		t.Fatal("stale write allowed")
	}
}

func TestRetrySkillSavePreservesInstalledVersion(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	s := &Server{Store: st, LabDir: t.TempDir()}
	path := filepath.Join(s.LabDir, ".agents", "skills", "demo", "SKILL.md")
	os.MkdirAll(filepath.Dir(path), 0755)
	os.WriteFile(path, []byte("installed"), 0600)
	w := httptest.NewRecorder()
	s.learnSkill(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"demo","action":"save"}`)))
	if b, _ := os.ReadFile(path); string(b) != "installed" || w.Code != 409 {
		t.Fatal(w.Code, string(b))
	}
}

func TestIncompleteCheck(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	s := &Server{Store: st, Agents: agent.NewManager(st, nil)}
	c, _ := st.NewConv("check", "fake", "check", "")
	s.Agents.Emit(c.ID, agent.Event{Type: "text", Text: "Cannot reach the lab"})
	s.Agents.Emit(c.ID, agent.Event{Type: "turn", Status: "failed"})
	s.finishCheck(c.ID, nil)
	findings := st.Conv(c.ID).Findings
	if len(findings) != 1 || findings[0].Kind != "Check" {
		t.Fatal(findings)
	}
}
