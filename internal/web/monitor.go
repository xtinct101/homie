package web

import (
	"net/http"
	"sort"
	"time"

	"homie/internal/monitor"
)

func (s *Server) monitor(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rng := q.Get("range")
	if rng == "" {
		rng = "24h"
	}
	points, err := s.Monitor.Chart(q.Get("key"), rng, time.Now())
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	writeJSON(w, map[string]any{"points": points, "range": rng})
}

func (s *Server) alerts(w http.ResponseWriter, r *http.Request) {
	state := s.Monitor.Status()
	cfg := s.Store.Config()
	visible := []monitor.Alert{}
	for _, a := range state.Active {
		if _, dismissed := cfg.Dismissed[a.Key]; !dismissed {
			visible = append(visible, a)
		}
	}
	out := map[string]any{"updated": state.Updated, "error": state.Error, "history": state.History, "active": state.Active}
	if s.Lab != nil {
		out["updates"], _ = s.Lab.Report().Summary()
	}
	if s.Releases != nil {
		st := s.Releases.Status()
		key := "homie-release:" + st.Latest
		if _, dismissed := cfg.Dismissed[key]; !dismissed && st.Latest != "" && (st.Available || st.Development) {
			detail := "Installed " + st.Installed + " · Review update"
			if st.Development {
				detail = "Development build · Compare the published version"
			}
			if st.Error != "" {
				detail += " · Last check failed"
			}
			visible = append(visible, monitor.Alert{Key: key, Kind: "Release", Level: "info", Title: "Homie " + st.Latest + " available", Source: "GitHub", Detail: detail, Route: "settings/updates", Since: st.Successful})
		}
	}
	if c := s.lastCheck(); c != nil {
		out["check"] = map[string]any{"conv_id": c.ID, "time": c.Created, "running": c.Running}
		for _, f := range c.Findings {
			key := "check:" + f.Key
			if _, gone := cfg.Dismissed[key]; gone {
				continue
			}
			visible = append(visible, monitor.Alert{Key: key, Kind: f.Kind, Level: f.Level, Title: f.Title, Where: f.Where, Source: "Daily check", Route: "chat/" + c.ID, Since: c.Created.UnixMilli(), Detail: f.Detail})
		}
	}
	if f := cfg.CheckFailed; f != nil && dailyTime(cfg) != "off" {
		key := "check-failed:" + f.Day
		if _, gone := cfg.Dismissed[key]; !gone {
			visible = append(visible, monitor.Alert{Key: key, Kind: "Check", Level: "warning", Title: "The daily check can't start", Source: "Homie", Route: "settings/ai", Since: f.Since.UnixMilli(), Detail: f.Error})
		}
	}
	s.notifyMu.Lock()
	if s.notifyErr != "" {
		visible = append(visible, monitor.Alert{Key: "notify-failed", Kind: "Alerts", Level: "warning", Title: "Phone alerts aren't arriving", Source: "Homie", Route: "settings/lab", Since: s.notifySince.UnixMilli(), Detail: s.notifyErr})
	}
	s.notifyMu.Unlock()
	sort.Slice(visible, func(i, j int) bool { return visible[i].Since > visible[j].Since })
	out["alerts"] = visible
	writeJSON(w, out)
}
