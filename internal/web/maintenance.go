package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"homie/internal/labview"
	"homie/internal/registry"
	"homie/internal/store"
)

// The model can only recommend a key from its check. The server reconstructs
// the target, enforces the version rules and runs the existing service plan.
func eligible(a store.Automation, x labview.ImageCheck, c labview.Candidate, now time.Time) string {
	mode := a.Policy.ModeFor(x.Workload)
	switch {
	case mode == "manual" || x.Workload == "":
		return "Manual service"
	case a.Paused[x.Workload] != "":
		return "Paused after an unsuccessful deployment"
	case x.Manual != "":
		return x.Manual
	case x.AIOnly != "" && mode != "ai":
		return "Needs AI managed · " + x.AIOnly
	case x.Excluded != "" || x.Problem != "" || !c.Active():
		return "Excluded, deferred or incomplete"
	case c.FirstSeen <= 0 || now.Sub(time.UnixMilli(c.FirstSeen)) < time.Duration(a.Policy.MinHours)*time.Hour:
		return "Waiting for minimum observation time"
	}
	ref, err := registry.Parse(x.Image)
	if pin, _, pinErr := registry.ParsePinned(x.Image); pinErr == nil {
		ref, err = pin, nil
		if ref.Tag == "" {
			ref.Tag = x.Version
		}
	}
	if err != nil || !registry.Versioned(ref.Tag) {
		return "Unclear version"
	}
	next, _ := registry.Newer(ref.Tag, []string{c.Tag})
	change := registry.Change(ref.Tag, c.Tag)
	if next != c.Tag || change != c.Change || (change != "Patch" && !(mode == "ai" && change == "Minor")) {
		return "Version change requires review"
	}
	if mode == "ai" {
		v, ok := a.Votes[c.Key]
		age := now.Sub(time.UnixMilli(a.Reviewed))
		if !ok || v.Container != x.ID || v.Key != c.Key || a.Reviewed <= c.Changed || a.Reviewed < c.FirstSeen || age < 0 || age >= 24*time.Hour || !a.Policy.Research {
			return "Awaiting a fresh daily decision"
		}
		if v.Decision != "UPDATE" {
			return v.Decision + " · " + v.Reason
		}
		if v.Source == "" {
			return "Missing release evidence"
		}
	}
	return ""
}

func (s *Server) maintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.beginWork() {
				continue
			}
			if err := s.maintain(ctx); err != nil {
				log.Printf("maintenance: %v", err)
			}
			s.work.RUnlock()
		}
	}
}

func (s *Server) ready(now time.Time) bool {
	cfg := s.Store.Config()
	if !cfg.LearnDone || cfg.PasswordHash == "" || s.Monitor == nil {
		return false
	}
	m := s.Monitor.Status()
	age := now.Sub(time.UnixMilli(m.Updated))
	if age < 0 || age > 150*time.Second || m.Error != "" {
		return false
	}
	for _, alert := range m.Active {
		if alert.Level == "critical" {
			return false
		}
	}
	return true
}

func (s *Server) aiReady(ctx context.Context, a store.Automation) bool {
	if s.Agents == nil || s.Store.Config().DailyCheck == "off" || a.Check == "" {
		return false
	}
	c := s.Store.Conv(a.Check)
	if c == nil || c.Kind != "check" || c.Mode != "read" || c.Running || len(c.Findings) != 0 || c.Created.UnixMilli() > a.Reviewed {
		return false
	}
	rt := s.Agents.Runtimes[c.Runtime]
	if rt == nil {
		return false
	}
	req, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return rt.Status(req).SignedIn
}

var errChanged = errors.New("maintenance authorization changed")

// Authorize only after all slow guest and registry reads have completed.
func (s *Server) claimDeployment(state store.Automation, window string, claimed bool, x labview.ImageCheck, c labview.Candidate) error {
	return s.Store.ChangeAutomation(func(a *store.Automation) error {
		now := time.Now()
		if a.Policy.Revision != state.Policy.Revision || a.Policy.Window(now) != window || (!claimed && a.Window == window) {
			return errChanged
		}
		if a.Policy.ModeFor(x.Workload) == "ai" && (a.Check != state.Check || a.Reviewed != state.Reviewed) {
			return errChanged
		}
		latest := s.Lab.Report()
		if !latest.Fresh() {
			return errChanged
		}
		for _, live := range latest.Checks {
			if live.ID != x.ID || live.Workload != x.Workload {
				continue
			}
			for _, candidate := range live.Candidates {
				if candidate.Key != c.Key || candidate.Digest != c.Digest || eligible(*a, live, candidate, now) != "" {
					continue
				}
				if a.Paused == nil {
					a.Paused = map[string]string{}
				}
				a.Paused[x.Workload] = "Unconfirmed deployment of " + c.Tag
				a.Window = window
				return nil
			}
		}
		return errChanged
	})
}

// A single local window owns one batch, even across restarts. Before each
// write persist a pause, so an interrupted deployment never retries blindly.
func (s *Server) maintain(ctx context.Context) error {
	state, err := store.ReadAutomation(s.Store.Dir())
	if err != nil {
		return err
	}
	p := state.Policy
	now := time.Now()
	window := p.Window(now)
	if p.Mode == "manual" || len(p.Services) == 0 || window == "" || state.Window == window {
		return nil
	}
	if err := validatePolicy(p); err != nil {
		return err
	}
	r := s.Lab.Report()
	if !r.Fresh() || !s.ready(now) {
		return nil
	}
	var events []store.MaintenanceEvent
	claimed := false
	for _, x := range r.Checks {
		mode := p.ModeFor(x.Workload)
		if mode == "manual" || x.Workload == "" || len(x.Candidates) == 0 {
			continue
		}
		var selected *labview.Candidate
		why := ""
		for i, c := range x.Candidates {
			reason := eligible(state, x, c, now)
			if reason != "" {
				if why == "" {
					why = reason
				}
				continue
			}
			if selected == nil || c.Change == "Patch" {
				selected = &x.Candidates[i]
			}
		}
		if selected == nil {
			events = append(events, store.MaintenanceEvent{At: now.UnixMilli(), Service: x.Workload, Mode: mode, Result: "Held", Detail: why})
			continue
		}
		c := *selected
		e := store.MaintenanceEvent{At: time.Now().UnixMilli(), Service: x.Workload, Mode: mode, Key: c.Key, Tag: c.Tag, Result: "Held"}
		action := labview.Action{What: "container", Guest: x.Host, Name: x.Name, Do: "update", Candidate: c.Key, Automatic: true}
		plan, err := s.Lab.Plan(ctx, action)
		if err != nil {
			e.Detail = err.Error()
			events = append(events, e)
			continue
		}
		if mode != "ai" && plan.Update != nil && (plan.Update.RuntimeOnly || len(plan.Update.Mounts) > 0) {
			e.Detail = "Rules based needs a passing Docker health check and no writable data"
			events = append(events, e)
			continue
		}
		if len(plan.Blocked) > 0 || plan.Update == nil || plan.Protected != "" || plan.Update.Container != x.ID || plan.Update.Target != c.Digest {
			e.Detail = "Protected or changed target requires manual review"
			if plan.Update != nil && len(plan.Blocked) > 0 {
				e.Detail = plan.Blocked[0]
			}
			events = append(events, e)
			continue
		}
		if mode == "ai" && !s.aiReady(ctx, state) {
			e.Detail = "Daily check disabled or runtime unavailable"
			events = append(events, e)
			continue
		}
		if ctx.Err() != nil || !s.ready(time.Now()) {
			break
		}
		err = s.claimDeployment(state, window, claimed, x, c)
		if err != nil {
			if errors.Is(err, errChanged) {
				break
			}
			return err
		}
		claimed = true
		_, exit, note, _ := s.executePlan(ctx, plan, action, nil, "maintenance")
		e.Detail = note
		if mode == "ai" {
			e.Detail += " · " + state.Votes[c.Key].Reason
		}
		e.Result = "Verified"
		notStarted := exit != 0 && strings.HasPrefix(note, "Not started")
		if notStarted {
			e.Result = "Held"
		} else if exit != 0 {
			e.Result = "Failed"
			if strings.HasPrefix(note, "Rolled back") {
				e.Result = "Rolled back"
			}
		}
		err = s.Store.ChangeAutomation(func(a *store.Automation) error {
			if exit == 0 || notStarted {
				delete(a.Paused, x.Workload)
			} else {
				a.Paused[x.Workload] = e.Result + " · " + c.Tag
			}
			if !notStarted { // held results are recorded with the batch
				addHistory(a, e)
			}
			return nil
		})
		if err != nil {
			return err
		}
		events = append(events, e)
		if exit != 0 && !notStarted {
			break
		}
	}
	if len(events) == 0 {
		return nil
	}
	// If every candidate is waiting on the daily check, leave the window
	// available until that check finishes.
	if !claimed && time.Now().Add(time.Minute).Format("15:04") != p.End && dailyTime(s.Store.Config()) != "off" {
		for _, e := range events {
			if e.Detail == "Awaiting a fresh daily decision" {
				return nil
			}
		}
	}
	err = s.Store.ChangeAutomation(func(a *store.Automation) error {
		if !claimed && (a.Window == window || a.Policy.Revision != p.Revision) {
			return errChanged
		}
		a.Window = window
		for _, e := range events {
			if e.Result == "Held" {
				addHistory(a, e)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if current, err := store.ReadAutomation(s.Store.Dir()); err == nil && current.Policy.Notify {
		var body strings.Builder
		for _, e := range events {
			fmt.Fprintf(&body, "%s %s · %s · %s\n", e.Service, e.Tag, e.Result, e.Detail)
		}
		s.Notify("Docker maintenance", clipStr(body.String(), 3000), "/#docker/updates", 3)
	}
	if claimed {
		return s.Lab.CheckUpdates(ctx)
	}
	return nil
}

func addHistory(a *store.Automation, e store.MaintenanceEvent) {
	a.History = append([]store.MaintenanceEvent{e}, a.History...)
	if len(a.History) > 100 {
		a.History = a.History[:100]
	}
}
