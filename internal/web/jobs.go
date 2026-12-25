package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"homie/internal/store"
)

// Start runs the background jobs: the daily lab check, the native alert
// watcher and the image update check.
func (s *Server) Start(ctx context.Context) {
	s.closeInterruptedCheck()
	s.startScan = func() { s.Lab.StartScan(ctx) }
	go s.dailyLoop(ctx)
	go s.monitorLoop(ctx)
	go s.maintenanceLoop(ctx)
	go s.scanLoop(ctx)
	go s.releaseLoop(ctx)
}

func (s *Server) scanLoop(ctx context.Context) {
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			auto, err := store.ReadAutomation(s.Store.Dir())
			if err != nil || validatePolicy(auto.Policy) != nil {
				auto.Policy = store.DefaultPolicy()
			}
			if now.Sub(last) >= time.Duration(auto.Policy.ScanHours)*time.Hour && s.beginWork() {
				if err := s.Lab.CheckUpdates(ctx); err != nil {
					log.Printf("image scan: %v", err)
				} else {
					last = now
					if s.Store.Config().Notify != "" && auto.Policy.Notify {
						if body, err := s.Lab.DailySummary(time.Now()); err != nil {
							log.Printf("update summary: %v", err)
						} else if body != "" {
							s.Notify("Docker updates", body, "/#docker/updates", 2)
						}
					}
				}
				s.work.RUnlock()
			}
			timer.Reset(time.Minute)
		}
	}
}

// pickRuntime returns the default runtime if it is signed in, else the other.
func (s *Server) pickRuntime(ctx context.Context) (string, error) {
	def := s.Store.Config().DefaultRuntime
	order := []string{def, "codex", "claude"}
	for _, name := range order {
		var ok bool
		switch name {
		case "codex":
			ok = s.Codex.Status(ctx).SignedIn
		case "claude":
			ok = s.Claude.Status(ctx).SignedIn
		}
		if ok {
			return name, nil
		}
	}
	return "", errors.New("sign in to ChatGPT or Claude first")
}

// ---------------------------------------------------------------- daily check

const checkPrompt = `Run the daily lab check with the daily-check skill. This run is read-only: look, don't change anything. End your answer with the findings block the skill describes.`

// checkRetry is the pause before a daily check that couldn't start is tried
// again.
const checkRetry = 30 * time.Minute

func (s *Server) dailyLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var retry time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if now.Before(retry) || !s.checkDue(now) || !s.beginWork() {
				continue
			}
			if _, err := s.startCheck(ctx); err != nil {
				retry = now.Add(checkRetry)
				s.checkFailed(now, err)
			}
			s.work.RUnlock()
		}
	}
}

func (s *Server) checkDue(now time.Time) bool {
	cfg := s.Store.Config()
	at := dailyTime(cfg)
	return at != "off" && cfg.PasswordHash != "" && cfg.LearnDone &&
		cfg.LastCheck != now.Format("2006-01-02") && now.Format("15:04") >= at
}

// checkFailed records that the daily check couldn't start, for the Alerts
// page, and says so on the phone once a day.
func (s *Server) checkFailed(now time.Time, err error) {
	log.Printf("daily check: %v", err)
	day := now.Format("2006-01-02")
	first := false
	s.Store.UpdateConfig(func(c *store.Config) {
		f := store.CheckFailure{Day: day, Since: now, Error: err.Error()}
		first = c.CheckFailed == nil || c.CheckFailed.Day != day
		if c.CheckFailed != nil {
			f.Since = c.CheckFailed.Since
		}
		c.CheckFailed = &f
	})
	if first {
		s.Notify("The daily check can't start", err.Error()+". Homie keeps trying today.", "/#alerts", 3)
	}
}

var incomplete = store.Finding{Key: "check|incomplete", Kind: "Check", Level: "warning", Title: "Daily check incomplete", Detail: "No confirmed result. Review the conversation and retry."}

// closeInterruptedCheck reports a check that a restart cut short, which
// would otherwise look like a check that found nothing.
func (s *Server) closeInterruptedCheck() {
	c := s.lastCheck()
	if c == nil || c.Checked || len(c.Findings) > 0 {
		return
	}
	raw, _ := s.Store.Events(c.ID)
	for _, line := range raw {
		var ev struct{ Type, Status string }
		if json.Unmarshal(line, &ev) == nil && ev.Type == "turn" && ev.Status == "done" {
			return
		}
	}
	f := incomplete
	f.Detail = "Homie restarted before it finished. Run it again from the Alerts page."
	s.Store.EditConv(c.ID, func(c *store.Conv) { c.Checked, c.Findings = true, []store.Finding{f} })
	s.Notify("Daily check incomplete", f.Detail, "/#alerts", 3)
}

func (s *Server) startCheck(ctx context.Context) (*store.Conv, error) {
	// A sign-in failure must also invalidate any previous recommendation.
	if err := s.Store.ChangeAutomation(func(a *store.Automation) error {
		a.Check = ""
		a.Reviewed = 0
		a.Votes = nil
		return nil
	}); err != nil {
		return nil, err
	}
	rt, err := s.pickRuntime(ctx)
	if err != nil {
		return nil, err
	}
	title := "Daily check · " + time.Now().Format("Jan 2")
	c, err := s.Store.NewConv(title, rt, "check", "")
	if err != nil {
		return nil, err
	}
	s.setConvModel(ctx, c.ID, rt, true)
	s.Store.EditConv(c.ID, func(c *store.Conv) { c.Mode = "read" })
	prompt, targets, err := s.beginAssessment(c.ID)
	if err == nil {
		err = s.Agents.Send(c.ID, prompt, true)
	}
	if err != nil {
		s.Store.DeleteConv(c.ID) // nothing ran in it
		return nil, err
	}
	s.Store.UpdateConfig(func(c *store.Config) {
		c.CheckFailed = nil
		if now := time.Now(); now.Format("15:04") >= dailyTime(*c) {
			c.LastCheck = now.Format("2006-01-02")
		}
	})
	s.work.RLock()
	go func() {
		defer s.work.RUnlock()
		s.finishCheck(c.ID, targets)
	}()
	return c, nil
}

func (s *Server) runCheckNow(w http.ResponseWriter, r *http.Request) {
	c, err := s.startCheck(r.Context())
	if err != nil {
		jsonErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, c)
}

var findingsRe = regexp.MustCompile("(?s)```findings\\s*\\n(.*?)```")

// finishCheck waits for the check, reads its findings and sends a summary.
func (s *Server) finishCheck(id string, targets map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	time.Sleep(2 * time.Second)
	s.Agents.Wait(ctx, id)
	answer, done := s.lastAnswer(id)
	if done && ctx.Err() == nil {
		answer = s.saveReviews(answer)
	}
	var found []store.Finding
	m := findingsRe.FindStringSubmatch(answer)
	if !done || ctx.Err() != nil || m == nil || len(findingsRe.FindAllString(answer, -1)) != 1 || json.Unmarshal([]byte(m[1]), &found) != nil || found == nil {
		found = []store.Finding{incomplete}
	}
	for i := range found {
		if found[i].Key == "" {
			// Stable across runs, so dismissing a finding keeps it dismissed.
			found[i].Key = strings.ToLower(found[i].Kind + "|" + found[i].Where + "|" + found[i].Title)
		}
		if found[i].Level == "" {
			found[i].Level = "warning"
		}
	}
	s.Store.EditConv(id, func(c *store.Conv) { c.Checked, c.Findings = true, found })
	if len(found) == 0 {
		s.finishAssessment(id, answer, targets)
	}
	summary := strings.TrimSpace(findingsRe.ReplaceAllString(maintenanceRE.ReplaceAllString(answer, ""), ""))
	if len(found) == 0 {
		if summary == "" {
			return
		}
		s.Notify("Daily check: all good", clipStr(firstLine(summary), 300), "/#chat/"+id, 2)
		return
	}
	var b strings.Builder
	for _, f := range found {
		fmt.Fprintf(&b, "• %s: %s\n", f.Kind, f.Title)
	}
	s.Notify(fmt.Sprintf("Daily check: %d thing(s) need a look", len(found)), b.String(), "/#alerts", 3)
}

// lastAnswer joins the agent's text after the last message you sent.
func (s *Server) lastAnswer(id string) (string, bool) {
	done := false
	raw, _ := s.Store.Events(id)
	var parts []string
	for _, line := range raw {
		var ev struct {
			Type, Text, Status string
		}
		json.Unmarshal(line, &ev)
		switch ev.Type {
		case "turn":
			done = ev.Status == "done"
		case "user":
			done = false
			parts = nil
		case "text":
			parts = append(parts, ev.Text)
		}
	}
	return strings.Join(parts, "\n\n"), done
}

func (s *Server) lastCheck() *store.Conv {
	for _, c := range s.Store.Convs() { // newest first
		if c.Kind == "check" {
			return s.Store.Conv(c.ID)
		}
	}
	return nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func clipStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (s *Server) monitorLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		lab, err := s.Lab.Get(ctx, 0)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("monitor: %v", err)
		}
		changes, err := s.Monitor.Record(lab, time.Now())
		if err != nil {
			log.Printf("monitor: %v", err)
		}
		for _, a := range changes {
			title, body, prio := a.Kind+" · "+a.Where, a.Title, 3
			if a.Level == "critical" {
				prio = 4
			}
			if a.Resolved != 0 {
				title = "Resolved · " + a.Where
				body = a.Kind + " recovered"
				prio = 2
			}
			s.Notify(title, body, "/#"+a.Route, prio)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
