package web

import (
	"testing"

	"homie/internal/agent"
	"homie/internal/store"
)

func TestAccountModelPreferences(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Server{Store: st}
	want := store.ModelPref{Model: "paid", Effort: "high"}
	if err := st.UpdateConfig(func(cfg *store.Config) {
		cfg.Models = map[string]store.ModelPref{"codex": want}
	}); err != nil {
		t.Fatal(err)
	}
	free := []agent.Model{{ID: "basic"}}
	if p := s.modelPref(free, "codex", false); p.Model != "basic" {
		t.Fatal(p)
	}
	if p := s.modelPref(append(free, agent.Model{ID: "paid"}), "codex", false); p != want {
		t.Fatal(p)
	}
}
