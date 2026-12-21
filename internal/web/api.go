package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"homie/internal/agent"
	"homie/internal/labview"
	"homie/internal/notify"
	"homie/internal/store"
)

// ---------------------------------------------------------------- state and settings

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	cfg := s.Store.Config()
	host, _ := os.Hostname()
	out := map[string]any{
		"host":            host,
		"version":         s.Version,
		"default_runtime": cfg.DefaultRuntime,
		"default_mode":    modeOr(cfg.DefaultMode),
		"notify":          cfg.Notify,
		"daily_check":     dailyTime(cfg),
		"protected":       s.Policy.ProtectedNames(),
		"learn_done":      cfg.LearnDone,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
	defer cancel()
	if lab, err := s.Lab.Get(ctx, time.Hour); err == nil {
		up := 0
		for _, g := range lab.Guests {
			if g.Status == "running" {
				up++
			}
		}
		out["guests_up"], out["guests"] = up, len(lab.Guests)
		if len(lab.Nodes) > 0 {
			out["node"] = lab.Nodes[0].Name
		}
	}
	writeJSON(w, out)
}

func modeOr(m string) string {
	if m == "" {
		return "ask"
	}
	return m
}

func validMode(m string) bool { return m == "read" || m == "ask" || m == "auto" || m == "full" }

func dailyTime(cfg store.Config) string {
	if cfg.DailyCheck == "" {
		return "08:00"
	}
	return cfg.DailyCheck
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DefaultRuntime *string                    `json:"default_runtime"`
		Notify         *string                    `json:"notify"`
		DailyCheck     *string                    `json:"daily_check"`
		Protected      *[]string                  `json:"protected"`
		Models         map[string]store.ModelPref `json:"models"`
		DefaultMode    *string                    `json:"default_mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Notify != nil {
		if _, err := notify.Kind(*in.Notify); err != nil {
			jsonErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if in.DailyCheck != nil && *in.DailyCheck != "off" {
		if _, err := time.Parse("15:04", *in.DailyCheck); err != nil {
			jsonErr(w, http.StatusBadRequest, errors.New("daily check time must look like 08:00, or off"))
			return
		}
	}
	if in.DefaultRuntime != nil && s.Agents.Runtimes[*in.DefaultRuntime] == nil {
		jsonErr(w, http.StatusBadRequest, errors.New("pick codex or claude"))
		return
	}
	if in.DefaultMode != nil && !validMode(*in.DefaultMode) {
		jsonErr(w, http.StatusBadRequest, errors.New("mode must be read, ask or auto"))
		return
	}
	for k := range in.Models {
		if k != "codex" && k != "claude" && k != "codex/deep" && k != "claude/deep" {
			jsonErr(w, http.StatusBadRequest, fmt.Errorf("unknown model setting %q", k))
			return
		}
	}
	if in.Protected != nil {
		if err := s.Policy.SetProtected(*in.Protected); err != nil {
			jsonErr(w, http.StatusInternalServerError, fmt.Errorf("can't save the protected list: %w", err))
			return
		}
		s.Lab.Forget()
	}
	s.Store.UpdateConfig(func(c *store.Config) {
		if in.DefaultRuntime != nil {
			c.DefaultRuntime = *in.DefaultRuntime
		}
		if in.Notify != nil {
			c.Notify = strings.TrimSpace(*in.Notify)
		}
		if in.DailyCheck != nil {
			c.DailyCheck = *in.DailyCheck
		}
		if in.DefaultMode != nil {
			c.DefaultMode = *in.DefaultMode
		}
		for k, v := range in.Models {
			if c.Models == nil {
				c.Models = map[string]store.ModelPref{}
			}
			c.Models[k] = v
		}
	})
	s.state(w, r)
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	dest := s.Store.Config().Notify
	if dest == "" {
		jsonErr(w, http.StatusBadRequest, errors.New("set where alerts go first"))
		return
	}
	link := ""
	if s.BaseURL != "" {
		link = s.BaseURL
	}
	if err := notify.Send(r.Context(), dest, notify.Message{Title: "Homie test", Body: "Alerts from Homie will arrive here.", Link: link}); err != nil {
		jsonErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- AI accounts

func (s *Server) runtimes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, []agent.Status{s.Codex.Status(r.Context()), s.Claude.Status(r.Context())})
}

func (s *Server) runtimeRefresh(w http.ResponseWriter, r *http.Request) {
	var status agent.Status
	switch r.PathValue("name") {
	case "codex":
		status = s.Codex.Refresh(r.Context())
	case "claude":
		s.Claude.Forget()
		status = s.Claude.Status(r.Context())
	default:
		jsonErr(w, http.StatusBadRequest, errors.New("unknown AI"))
		return
	}
	if status.Error != "" {
		jsonErr(w, http.StatusBadGateway, errors.New(status.Error))
		return
	}
	writeJSON(w, status)
}

func (s *Server) runtimeLogin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var l *agent.Login
	var err error
	switch r.PathValue("name") {
	case "codex":
		l, err = s.Codex.Login(ctx)
	case "claude":
		l, err = s.Claude.Login(ctx)
	default:
		err = errors.New("unknown AI")
	}
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, l)
}

func (s *Server) runtimeLogout(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("name") {
	case "codex":
		if err := s.Codex.Logout(r.Context()); err != nil {
			jsonErr(w, http.StatusBadGateway, err)
			return
		}
	case "claude":
		s.Store.UpdateConfig(func(c *store.Config) { c.ClaudeToken = "" })
		s.Claude.Forget()
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) claudeCode(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code string }
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Claude.LoginCode(in.Code); err != nil {
		jsonErr(w, http.StatusBadRequest, err)
		return
	}
	// The token shows up a few seconds after the code is accepted.
	for i := 0; i < 30; i++ {
		time.Sleep(time.Second)
		if s.Store.Config().ClaudeToken != "" {
			break
		}
		if why := s.Claude.LoginFailed(); why != "" {
			jsonErr(w, http.StatusBadRequest, errors.New(why))
			return
		}
	}
	s.Claude.Forget()
	writeJSON(w, s.Claude.Status(r.Context()))
}

func (s *Server) claudeToken(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if !readJSON(w, r, &in) {
		return
	}
	tok := strings.TrimSpace(in.Token)
	if !strings.HasPrefix(tok, "sk-ant-") {
		jsonErr(w, http.StatusBadRequest, errors.New("that doesn't look like a Claude token (it starts with sk-ant-)"))
		return
	}
	s.Store.UpdateConfig(func(c *store.Config) { c.ClaudeToken = tok })
	s.Claude.Forget()
	writeJSON(w, s.Claude.Status(r.Context()))
}

// ---------------------------------------------------------------- conversations

type convOut struct {
	store.Conv
	Pending []agent.Event `json:"pending,omitempty"`
}

func (s *Server) listConvs(w http.ResponseWriter, r *http.Request) {
	all := s.Store.Convs()
	out := make([]store.Conv, 0, len(all))
	for _, c := range all {
		if c.Kind == "learn" && r.URL.Query().Get("all") == "" {
			continue
		}
		c.Findings = nil
		out = append(out, c)
	}
	writeJSON(w, out)
}

func (s *Server) newConv(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Runtime string `json:"runtime"`
		Text    string `json:"text"`
		About   string `json:"about"`
		Model   string `json:"model"`
		Effort  string `json:"effort"`
		Mode    string `json:"mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Runtime == "" {
		in.Runtime = s.Store.Config().DefaultRuntime
	}
	if s.Agents.Runtimes[in.Runtime] == nil {
		jsonErr(w, http.StatusBadRequest, errors.New("pick codex or claude"))
		return
	}
	title := "New conversation"
	if in.About != "" {
		title = in.About
	}
	c, err := s.Store.NewConv(title, in.Runtime, "", strings.TrimSpace(in.About))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	mode := in.Mode
	if !validMode(mode) {
		mode = modeOr(s.Store.Config().DefaultMode)
	}
	s.Store.EditConv(c.ID, func(c *store.Conv) { c.Mode = mode })
	if in.Model != "" {
		s.Store.EditConv(c.ID, func(c *store.Conv) { c.Model, c.Effort = in.Model, in.Effort })
	} else {
		s.setConvModel(r.Context(), c.ID, in.Runtime, false)
	}
	if strings.TrimSpace(in.Text) != "" {
		if err := s.Agents.Send(c.ID, strings.TrimSpace(in.Text), false); err != nil {
			jsonErr(w, http.StatusConflict, err)
			return
		}
	}
	writeJSON(w, s.Store.Conv(c.ID))
}

func (s *Server) getConv(w http.ResponseWriter, r *http.Request) {
	c := s.Store.Conv(r.PathValue("id"))
	if c == nil {
		jsonErr(w, http.StatusNotFound, errors.New("no such conversation"))
		return
	}
	writeJSON(w, convOut{Conv: *c, Pending: s.Agents.Pending(c.ID)})
}

func (s *Server) patchConv(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Runtime *string `json:"runtime"`
		Title   *string `json:"title"`
		Model   *string `json:"model"`
		Effort  *string `json:"effort"`
		Mode    *string `json:"mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	c := s.Store.Conv(id)
	if c == nil {
		jsonErr(w, http.StatusNotFound, errors.New("no such conversation"))
		return
	}
	if in.Mode != nil && !validMode(*in.Mode) {
		jsonErr(w, http.StatusBadRequest, errors.New("mode must be read, ask or auto"))
		return
	}
	if in.Runtime != nil && *in.Runtime != c.Runtime {
		if s.Agents.Runtimes[*in.Runtime] == nil {
			jsonErr(w, http.StatusBadRequest, errors.New("pick codex or claude"))
			return
		}
		if c.Seq > 0 {
			jsonErr(w, http.StatusConflict, errors.New("a conversation stays on the AI it started with; start a new one to use the other"))
			return
		}
	}
	c, _ = s.Store.EditConv(id, func(c *store.Conv) {
		if in.Runtime != nil {
			c.Runtime = *in.Runtime
		}
		if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
			c.Title = strings.TrimSpace(*in.Title)
		}
		if in.Model != nil {
			c.Model = *in.Model
		}
		if in.Effort != nil {
			c.Effort = *in.Effort
		}
		if in.Mode != nil {
			c.Mode = *in.Mode
		}
	})
	if in.Runtime != nil && in.Model == nil && c.Seq == 0 {
		// A new runtime needs a model of its own.
		s.setConvModel(r.Context(), id, c.Runtime, c.Kind != "")
		c = s.Store.Conv(id)
	}
	writeJSON(w, c)
}

func (s *Server) deleteConv(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Agents.Running(id) {
		jsonErr(w, http.StatusConflict, errors.New("stop it first"))
		return
	}
	s.Store.DeleteConv(id)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	var in struct{ Text string }
	if !readJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		jsonErr(w, http.StatusBadRequest, errors.New("type a message"))
		return
	}
	if err := s.Agents.Send(r.PathValue("id"), strings.TrimSpace(in.Text), false); err != nil {
		jsonErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) stopConv(w http.ResponseWriter, r *http.Request) {
	s.Agents.Stop(r.PathValue("id"))
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
		agent.Decision
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Agents.Decide(r.PathValue("id"), in.ID, in.Decision); err != nil {
		jsonErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// events streams a conversation: stored events after ?since=, then live ones.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Store.Conv(id) == nil {
		jsonErr(w, http.StatusNotFound, errors.New("no such conversation"))
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		since, _ = strconv.ParseInt(v, 10, 64)
	}
	past, snap, ch, cancel, err := s.Agents.Subscribe(id, since)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	defer cancel()
	fl, ok := w.(http.Flusher)
	if !ok {
		jsonErr(w, http.StatusInternalServerError, errors.New("streaming not supported"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	for _, raw := range past {
		var head struct {
			Seq int64 `json:"seq"`
		}
		json.Unmarshal(raw, &head)
		fmt.Fprintf(w, "id: %d\ndata: %s\n\n", head.Seq, raw)
	}
	for _, p := range s.Agents.Pending(id) {
		p.Status = "waiting"
		b, _ := json.Marshal(p)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	for _, ev := range snap {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	fmt.Fprint(w, "event: ready\ndata: {}\n\n")
	fl.Flush()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case ev := <-ch:
			b, _ := json.Marshal(ev)
			if ev.Seq > 0 {
				fmt.Fprintf(w, "id: %d\n", ev.Seq)
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
	}
}

// ---------------------------------------------------------------- lab pages

func (s *Server) lab(w http.ResponseWriter, r *http.Request) {
	age := 90 * time.Second
	if r.URL.Query().Get("refresh") != "" {
		age = 0
	}
	lab, err := s.Lab.Get(r.Context(), age)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err)
		return
	}
	a, err := store.ReadAutomation(s.Store.Dir())
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	writeJSON(w, struct {
		*labview.Lab
		Automation store.Automation `json:"automation"`
		Zone       string           `json:"zone"`
	}{lab, a, time.Now().Format("MST -07:00")})
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…\n" + s[len(s)-n:]
}

// ---------------------------------------------------------------- alerts and monitoring

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key string }
	if !readJSON(w, r, &in) {
		return
	}
	s.Store.UpdateConfig(func(c *store.Config) {
		if c.Dismissed == nil {
			c.Dismissed = map[string]time.Time{}
		}
		c.Dismissed[in.Key] = time.Now()
		for k, t := range c.Dismissed { // forget old ones
			if time.Since(t) > 60*24*time.Hour {
				delete(c.Dismissed, k)
			}
		}
	})
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.Store.AuditLog(100))
}
