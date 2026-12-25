package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

func TestWindowAndModes(t *testing.T) {
	p := store.DefaultPolicy()
	p.Services["app"] = "rules"
	if p.ModeFor("app") != "manual" {
		t.Fatal("global manual must disable overrides")
	}
	p.Mode = "ai"
	if p.ModeFor("app") != "rules" || p.ModeFor("unknown") != "manual" {
		t.Fatal("unexpected enrollment")
	}
	p.Start = "23:30"
	p.End = "02:00"
	for clock, want := range map[string]string{"23:30": "2026-02-01", "01:59": "2026-01-31", "02:00": "", "23:29": ""} {
		now, _ := time.Parse("2006-01-02 15:04", "2026-02-01 "+clock)
		if got := p.Window(now); got != want {
			t.Errorf("%s: %q", clock, got)
		}
	}
	p.MinHours = -1
	if validatePolicy(p) == nil {
		t.Fatal("negative age")
	}
}

func TestNoImplicitRecommendation(t *testing.T) {
	targets := map[string]string{"id": "abc"}
	row := `{"key":"id","decision":"UPDATE","source":"https://example.org/1.2.1","reason":"Patch release"}`
	block := func(body string) string { return "```maintenance\n[" + body + "]\n```" }
	for _, bad := range []string{"UPDATE", block(row) + block(row), block(row + "," + row), block(strings.Replace(row, "https", "http", 1)), block(strings.Replace(row, "id", "old", 1)), block(strings.Replace(row, "UPDATE", "yes", 1))} {
		if len(parseVotes(bad, targets)) != 0 {
			t.Fatal(bad)
		}
	}
	now := time.Now()
	p := store.DefaultPolicy()
	p.Mode = "ai"
	p.Services["app"] = "inherit"
	a := store.Automation{Policy: p, Reviewed: now.UnixMilli(), Votes: parseVotes(block(row), targets)}
	x := labview.ImageCheck{ID: "abc", Workload: "app", Image: "catalog:1.2.0"}
	c := labview.Candidate{Key: "id", Tag: "1.2.1", Change: "Patch", FirstSeen: now.Add(-49 * time.Hour).UnixMilli()}
	if why := eligible(a, x, c, now); why != "" {
		t.Fatal(why)
	}
	for _, change := range []func(*labview.ImageCheck, *labview.Candidate){
		func(x *labview.ImageCheck, c *labview.Candidate) { x.ID = "recreated" },
		func(x *labview.ImageCheck, c *labview.Candidate) { x.Problem = "registry down" },
		func(x *labview.ImageCheck, c *labview.Candidate) { x.Manual = "Writable data" },
		func(x *labview.ImageCheck, c *labview.Candidate) { c.Skip = true },
		func(x *labview.ImageCheck, c *labview.Candidate) { c.Tag = "2.0.0" },
		func(x *labview.ImageCheck, c *labview.Candidate) { c.Tag = "1.2.0" },
		func(x *labview.ImageCheck, c *labview.Candidate) { c.FirstSeen = now.Add(-47 * time.Hour).UnixMilli() },
	} {
		xx, cc := x, c
		change(&xx, &cc)
		if eligible(a, xx, cc, now) == "" {
			t.Fatal(xx, cc)
		}
	}
	if eligible(a, x, c, now.Add(24*time.Hour)) == "" {
		t.Fatal("expired decision")
	}
	for _, vote := range []string{"DEFER", "EXCLUDE", "REQUIRE_APPROVAL"} {
		a.Votes = parseVotes(block(strings.Replace(row, "UPDATE", vote, 1)), targets)
		if eligible(a, x, c, now) == "" {
			t.Fatal(vote)
		}
	}
	c.Tag = "1.3.0"
	c.Change = "Minor"
	a.Votes = parseVotes(block(row), targets)
	if eligible(a, x, c, now) != "" {
		t.Fatal("AI minor release")
	}
	a.Policy.Mode = "rules"
	if eligible(a, x, c, now) == "" {
		t.Fatal("rules allowed minor release")
	}
}

type assessmentRuntime struct {
	agent.Runtime
	online bool
}

func (r *assessmentRuntime) Name() string { return "test" }
func (r *assessmentRuntime) Status(context.Context) agent.Status {
	return agent.Status{SignedIn: r.online}
}
func (r *assessmentRuntime) Run(_ context.Context, t *agent.Turn) error {
	if !t.ReadOnly || !strings.Contains(t.Text, "maintenance JSON") {
		return fmt.Errorf("unexpected daily prompt")
	}
	_, keys, _ := strings.Cut(t.Text, decisionPrompt)
	var votes []store.UpdateVote
	for _, key := range strings.Fields(keys) {
		votes = append(votes, store.UpdateVote{Key: key, Decision: "UPDATE", Reason: "Reviewed", Source: "https://example.org/release"})
	}
	payload, _ := json.Marshal(votes)
	t.Emit(agent.Event{Type: "text", Text: "OK\n```maintenance\n" + string(payload) + "\n```\n```findings\n[]\n```"})
	return nil
}

// Use the real scanner, policy endpoint, review parser, scheduler, plan,
// registry recheck, guest command boundary, journal and audit. The fixture
// never dispatches a Docker or SSH command.
func TestScheduledUpdates(t *testing.T) {
	for _, mode := range []string{"rules", "ai", "rollback", "protected", "changed", "mount", "no-check", "unhealthy", "starting", "ai-simple", "rules-simple", "refused"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err = st.UpdateConfig(func(c *store.Config) { c.PasswordHash = "test"; c.LearnDone = true }); err != nil {
				t.Fatal(err)
			}
			mon, err := monitor.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			id, local, target := "sha256:"+labview.Digest("id"), "sha256:"+labview.Digest("old"), "sha256:"+labview.Digest("new")
			reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.Contains(r.URL.Path, "tags/list"):
					fmt.Fprint(w, `{"tags":["1.2.0","1.2.1","1.3.0"]}`)
				case strings.HasSuffix(r.URL.Path, "1.2.0"):
					w.Header().Set("Docker-Content-Digest", local)
				case strings.HasSuffix(r.URL.Path, "1.3.0"):
					w.Header().Set("Docker-Content-Digest", "sha256:"+labview.Digest("minor"))
				default:
					digest := target
					if _, err := os.Stat(filepath.Join(dir, "moved")); err == nil {
						digest = local
					}
					w.Header().Set("Docker-Content-Digest", digest)
				}
			}))
			defer reg.Close()
			repo := strings.Replace(strings.TrimPrefix(reg.URL, "http://"), "127.0.0.1", "localhost", 1) + "/catalog"
			fixture, _ := filepath.Abs("testdata/lab")
			script := fmt.Sprintf(`#!/bin/sh
if [ -f "$HOME/data" ]; then
 case "$*" in *"format {{json .Mounts}}"*) cat "$HOME/data"; exit;; esac
fi
if [ -f "$HOME/status" ]; then
 case "$*" in
  *"docker ps "*) "%s" "$@" | sed "s/Up 2 hours (healthy)/$(cat "$HOME/status")/"; exit;;
 esac
fi
case "$*" in
 *"docker inspect --format {{.Id}} {{.Image}}"*) printf 'aa123 %s %s:1.2.0%%s media_default %%s\n' "$(cat "$HOME/pin" 2>/dev/null)" "$(cat "$HOME/data" 2>/dev/null || echo '[]')";;
 *"docker image inspect"*) echo '%s ["%s@%s"]';;
 "ro "*sha256sum*) echo "hash file";;
 "ro "*"grep -hE "*) echo 'image: catalog:1.2.0';;
 *"{{json .Mounts}}"*) if [ -e "$HOME/mount" ];then echo '[{"Type":"bind","RW":true,"Source":"/mnt/shared","Destination":"/data"}]';else echo '[]';fi;;
 "sh "*) echo write >> "$HOME/writes"
 if [ -e "$HOME/refused" ];then printf 'Reason: Insufficient backup space\nNothing was changed.\n';exit 1;fi
 if [ -e "$HOME/rollback" ];then echo "Restored and verified previous image.";exit 1;fi
 if [ -e "$HOME/status" ];then echo "Verified exact image and stable container for 30 seconds.";exit;fi
 echo 'Verified exact image and healthy service.';;
 *) exec "%s" "$@";;
esac
`, fixture, id, repo, id, repo, local, fixture)
			bin := filepath.Join(dir, "lab")
			if err = os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			simple := strings.HasSuffix(mode, "-simple")
			if simple {
				// Like Radarr: no health check, its own data, a media folder and a pin.
				for name, text := range map[string]string{"status": "Up 2 hours", "pin": "@" + local,
					"data": `[{"Type":"bind","RW":true,"Source":"/srv/media/appdata/catalog","Destination":"/config"},{"Type":"bind","RW":true,"Source":"/mnt/movies","Destination":"/movies"}]`} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			var protected []string
			v := labview.New(bin, "", func() []string { return protected })
			if err = v.LoadUpdates(dir); err != nil {
				t.Fatal(err)
			}
			s := &Server{Lab: v, Store: st, Monitor: mon, LabDir: filepath.Join(dir, "notes")}
			ctx := context.Background()
			if err = v.CheckUpdates(ctx); err != nil {
				t.Fatal(err)
			}
			r := v.Report()
			if len(r.Checks) != 1 || len(r.Checks[0].Candidates) != 2 {
				t.Fatalf("%+v", r)
			}
			workload := r.Checks[0].Workload
			now := time.Now()
			p := store.DefaultPolicy()
			p.Mode = "rules"
			if strings.HasPrefix(mode, "ai") {
				p.Mode = "ai"
			}
			p.Start = now.Add(-time.Hour).Format("15:04")
			p.End = now.Add(time.Hour).Format("15:04")
			p.MinHours = 0
			p.Services[workload] = "inherit"
			save := func(confirm bool, status int) {
				b, _ := json.Marshal(map[string]any{"policy": p, "confirmed": confirm})
				w := httptest.NewRecorder()
				s.saveUpdatePolicy(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
				if w.Code != status {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			save(false, 400)
			save(true, 200)
			save(true, 409)
			if mode == "mount" {
				os.WriteFile(filepath.Join(dir, "mount"), nil, 0600)
				b, _ := json.Marshal(labview.Action{What: "container", Do: "update", Guest: 110, Name: "catalog", Candidate: r.Checks[0].Candidates[0].Key})
				w := httptest.NewRecorder()
				s.labPlan(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
				var preview labview.Plan
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Blocked) == 0 || preview.Token != "" || len(s.plans) != 0 {
					t.Fatal("unsafe preview", w.Body)
				}
			}
			if strings.HasPrefix(mode, "ai") {
				rt := &assessmentRuntime{online: true}
				s.Agents = agent.NewManager(st, nil, rt)
				c, _ := st.NewConv("daily", "test", "check", "")
				st.EditConv(c.ID, func(c *store.Conv) { c.Mode = "read" })
				prompt, keys, err := s.beginAssessment(c.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.Agents.Send(c.ID, prompt, true); err != nil {
					t.Fatal(err)
				}
				s.finishCheck(c.ID, keys)
				a, _ := store.ReadAutomation(dir)
				if len(a.Votes) != 2 {
					t.Fatalf("missing decisions: %+v", a)
				}
				rt.online = false
				if s.aiReady(ctx, a) {
					t.Fatal("offline agent")
				}
				rt.online = true
			}
			if mode == "protected" {
				protected = []string{"indexer"}
			}
			if mode == "changed" {
				os.WriteFile(filepath.Join(dir, "moved"), nil, 0600)
			}
			if mode == "rollback" || mode == "mount" || mode == "refused" {
				os.WriteFile(filepath.Join(dir, mode), nil, 0600)
			}
			// A healthy scan must not allow automation if the probe disappeared
			// or stopped passing before the live plan was built.
			status := map[string]string{"no-check": "Up 2 hours", "unhealthy": "Up 2 hours (unhealthy)", "starting": "Up 2 hours (health: starting)"}[mode]
			if status != "" {
				if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0600); err != nil {
					t.Fatal(err)
				}
			}
			mon.Record(&labview.Lab{}, time.Now())
			for range 2 {
				if err = s.maintain(ctx); err != nil {
					t.Fatal(err)
				}
			}
			a, err := store.ReadAutomation(dir)
			if err != nil || len(a.History) != 1 {
				t.Fatal(a, err)
			}
			writes, _ := os.ReadFile(filepath.Join(dir, "writes"))
			if status != "" {
				if len(writes) > 0 || a.History[0].Result != "Held" {
					t.Fatal("automation ran without a passing health check")
				}
				action := labview.Action{What: "container", Do: "update", Guest: 110, Name: "catalog", Candidate: r.Checks[0].Candidates[0].Key}
				request := func(handler http.HandlerFunc, body any) *httptest.ResponseRecorder {
					b, _ := json.Marshal(body)
					w := httptest.NewRecorder()
					handler(w, httptest.NewRequest("POST", "/", strings.NewReader(string(b))))
					return w
				}
				for _, accept := range []bool{false, true} {
					w := request(s.labPlan, action)
					var plan labview.Plan
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Update == nil {
						t.Fatal(w.Body)
					}
					if mode != "no-check" {
						if plan.Token != "" || len(plan.Blocked) == 0 || plan.Update.RuntimeOnly {
							t.Fatal("failed or pending health check allowed", w.Body)
						}
						return
					}
					if plan.Token == "" || !plan.Update.RuntimeOnly || len(plan.Blocked) > 0 {
						t.Fatal(w.Body)
					}
					w = request(s.labRun, struct {
						labview.Action
						Token  string `json:"token"`
						Accept bool   `json:"accept_runtime_only"`
					}{action, plan.Token, accept})
					if !accept && w.Code != 409 || accept && (w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`)) {
						t.Fatal(w.Code, w.Body)
					}
				}
				writes, _ = os.ReadFile(filepath.Join(dir, "writes"))
				if string(writes) != "write\n" || !strings.Contains(st.AuditLog(1)[0].Note, "check the application") {
					t.Fatal("missing manual verification record", string(writes))
				}
				return
			}
			if mode == "rules-simple" {
				if len(writes) > 0 || a.History[0].Result != "Held" || !strings.HasPrefix(a.History[0].Detail, "Needs AI managed") {
					t.Fatal(string(writes), a)
				}
				return
			}
			if mode == "refused" {
				// Nothing was changed, so the next window may try again.
				if string(writes) != "write\n" || a.History[0].Result != "Held" || a.History[0].Detail != "Not started · Insufficient backup space" || len(a.Paused) > 0 {
					t.Fatal(string(writes), a)
				}
				return
			}
			if mode == "protected" || mode == "changed" || mode == "mount" {
				if len(writes) > 0 || a.History[0].Result != "Held" {
					t.Fatal(string(writes), a)
				}
				return
			}
			if string(writes) != "write\n" || a.History[0].Tag != "1.2.1" {
				t.Fatal(string(writes), a)
			}
			if mode == "rollback" {
				if a.History[0].Result != "Rolled back" || a.Paused[workload] == "" {
					t.Fatal(a)
				}
			} else if a.History[0].Result != "Verified" || len(a.Paused) > 0 {
				t.Fatal(a)
			}
			if st.AuditLog(1)[0].Who != "maintenance" {
				t.Fatal("missing audit")
			}
		})
	}
}

func TestInterruptedMaintenanceAndRevocation(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	x := labview.ImageCheck{ID: "container", Workload: "service", Image: "app:1.2.0",
		Candidates: []labview.Candidate{{Key: "key", Change: "Patch", Tag: "1.2.1", Digest: "sha256:" + labview.Digest("candidate"), FirstSeen: now.Add(-72 * time.Hour).UnixMilli()}}}
	b, _ := json.Marshal(labview.UpdateReport{At: now.UnixMilli(), Checks: []labview.ImageCheck{x}})
	if err = os.WriteFile(filepath.Join(dir, "updates.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	v := labview.New("", "", nil)
	if err = v.LoadUpdates(dir); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, Lab: v}
	p := store.DefaultPolicy()
	p.Mode = "rules"
	p.Services[x.Workload] = "inherit"
	p.Start = now.Add(-time.Hour).Format("15:04")
	p.End = now.Add(time.Hour).Format("15:04")
	if err = st.ChangeAutomation(func(a *store.Automation) error { a.Policy = p; return nil }); err != nil {
		t.Fatal(err)
	}
	state, _ := store.ReadAutomation(dir)
	window := p.Window(now)
	claim := func() error { return s.claimDeployment(state, window, false, x, x.Candidates[0]) }
	if err = v.SetCandidate("key", "skip", nil); err != nil {
		t.Fatal(err)
	}
	if err = claim(); err != errChanged {
		t.Fatal("skip during preflight ignored", err)
	}
	if err = v.SetCandidate("key", "reset", nil); err != nil {
		t.Fatal(err)
	}
	if err = st.ChangeAutomation(func(a *store.Automation) error { a.Policy.Revision++; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = claim(); err != errChanged {
		t.Fatal("stale policy accepted", err)
	}
	state, _ = store.ReadAutomation(dir)
	if err = claim(); err != nil {
		t.Fatal(err)
	}
	// Simulate a restart after the durable claim and before verification.
	s.Store, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.ReadAutomation(dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Paused[x.Workload] == "" || state.Window != window || eligible(state, x, x.Candidates[0], time.Now()) == "" {
		t.Fatal("missing persistent pause", state)
	}
	if err = claim(); err != errChanged {
		t.Fatal("duplicate window accepted", err)
	}
}

func TestSupersededOrSteeredCheckCannotAuthorize(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	s := &Server{Store: st}
	c, _ := st.NewConv("check", "test", "check", "")
	st.Append(c.ID, agent.Event{Type: "user", Text: "check"})
	st.Append(c.ID, agent.Event{Type: "turn", Status: "done"})
	targets := map[string]string{"candidate": "container"}
	valid := "```maintenance\n" + `[{"key":"candidate","decision":"UPDATE","reason":"Test","source":"https://example.org"}]` + "\n```"
	s.finishAssessment(c.ID, valid, targets)
	if a, _ := store.ReadAutomation(dir); len(a.Votes) != 0 {
		t.Fatal("superseded result accepted")
	}
	st.ChangeAutomation(func(a *store.Automation) error { a.Check = c.ID; return nil })
	st.Append(c.ID, agent.Event{Type: "user", Text: "follow-up"})
	s.finishAssessment(c.ID, valid, targets)
	if a, _ := store.ReadAutomation(dir); len(a.Votes) != 0 {
		t.Fatal("steered result accepted")
	}
}
