package web

import (
	"context"
	"net/http"
	"slices"
	"time"

	"homie/internal/agent"
	"homie/internal/store"
)

// modelKey is where a model choice is kept: "codex" for chats,
// "codex/deep" for studying the lab, the daily check and writing skills.
func modelKey(runtime string, deep bool) string {
	if deep {
		return runtime + "/deep"
	}
	return runtime
}

// Keep saved preferences across account switches, but only offer a model
// the current account actually lists.
func (s *Server) modelPref(list []agent.Model, runtime string, deep bool) store.ModelPref {
	p := s.Store.Config().Models[modelKey(runtime, deep)]
	for _, m := range list {
		if m.ID != p.Model {
			continue
		}
		if len(m.Efforts) > 0 && !slices.Contains(m.Efforts, p.Effort) {
			p.Effort = m.DefaultEffort
		}
		return p
	}
	m, e := agent.Suggest(runtime, list, deep)
	return store.ModelPref{Model: m, Effort: e}
}

// setConvModel gives a new conversation its model.
func (s *Server) setConvModel(ctx context.Context, id, runtime string, deep bool) {
	rt := s.Agents.Runtimes[runtime]
	if rt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	list, err := rt.Models(ctx)
	p := s.modelPref(list, runtime, deep)
	if err != nil {
		p = s.Store.Config().Models[modelKey(runtime, deep)]
	}
	s.Store.EditConv(id, func(c *store.Conv) { c.Model, c.Effort = p.Model, p.Effort })
}

type modelsOut struct {
	Models any             `json:"models"`
	Chat   store.ModelPref `json:"chat"`
	Deep   store.ModelPref `json:"deep"`
	Error  string          `json:"error,omitempty"`
}

// models lists each runtime's models and the current choices.
func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	out := map[string]modelsOut{}
	for _, name := range []string{"codex", "claude"} {
		rt := s.Agents.Runtimes[name]
		if rt == nil || !rt.Status(r.Context()).SignedIn {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		list, err := rt.Models(ctx)
		cancel()
		o := modelsOut{Models: list, Chat: s.modelPref(list, name, false), Deep: s.modelPref(list, name, true)}
		if err != nil {
			o.Error = err.Error()
		}
		out[name] = o
	}
	writeJSON(w, out)
}
