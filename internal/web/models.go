package web

import (
	"context"
	"net/http"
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

// modelPref is the chosen model for a runtime and use, or Homie's suggestion
// when none was chosen yet.
func (s *Server) modelPref(ctx context.Context, runtime string, deep bool) store.ModelPref {
	if p, ok := s.Store.Config().Models[modelKey(runtime, deep)]; ok && p.Model != "" {
		return p
	}
	rt := s.Agents.Runtimes[runtime]
	if rt == nil {
		return store.ModelPref{}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	list, err := rt.Models(ctx)
	if err != nil {
		return store.ModelPref{}
	}
	m, e := agent.Suggest(runtime, list, deep)
	return store.ModelPref{Model: m, Effort: e}
}

// setConvModel gives a new conversation its model.
func (s *Server) setConvModel(ctx context.Context, id, runtime string, deep bool) {
	p := s.modelPref(ctx, runtime, deep)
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
	out := map[string]modelsOut{}
	for _, name := range []string{"codex", "claude"} {
		rt := s.Agents.Runtimes[name]
		if rt == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		list, err := rt.Models(ctx)
		cancel()
		o := modelsOut{Models: list, Chat: s.modelPref(r.Context(), name, false), Deep: s.modelPref(r.Context(), name, true)}
		if err != nil {
			o.Error = err.Error()
		}
		out[name] = o
	}
	writeJSON(w, out)
}
