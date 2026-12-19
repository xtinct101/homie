package web

import (
	"bufio"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"homie/internal/store"
)

// The first run ends with "learn your lab": the agent studies the lab
// read-only and writes standards.md, inventory.md, questions.md and draft
// skills in .agents/skill-drafts/. You review them on the Learn page.

const learnPrompt = `Use the learn-lab skill to study this lab now. This run is read-only except your notes in this folder: anything that isn't a plain read is refused automatically, so skip it and note what you couldn't check. Don't read .env or other secret files. Prefer simple commands (one lab ro per guest) over long scripts. Write each note file on its own (a file edit, or cat > file <<'EOF' with a quoted EOF), and keep $(...) out of note text. When you are done, write standards.md, inventory.md and questions.md, and draft 3 to 6 skills in .agents/skill-drafts/ as the skill says. Then give a short summary.`

type draft struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Saved       bool   `json:"saved"`
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func (s *Server) learnConv() *store.Conv {
	for _, c := range s.Store.Convs() {
		if c.Kind == "learn" {
			return s.Store.Conv(c.ID)
		}
	}
	return nil
}

func (s *Server) learnState(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"learn_done": s.Store.Config().LearnDone}
	if c := s.learnConv(); c != nil {
		out["conv_id"] = c.ID
		out["running"] = s.Agents.Running(c.ID)
		out["runtime"] = c.Runtime
	}
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(s.LabDir, name))
		return string(b)
	}
	out["standards"] = read("standards.md")
	out["inventory"] = read("inventory.md")
	out["questions"] = read("questions.md")
	out["drafts"] = s.skills(".agents/skill-drafts", false)
	out["skills"] = s.skills(".agents/skills", true)
	out["steps"] = s.stepCount(out["conv_id"])
	writeJSON(w, out)
}

func (s *Server) stepCount(id any) int {
	cid, _ := id.(string)
	if cid == "" {
		return 0
	}
	raw, _ := s.Store.Events(cid)
	n := 0
	for _, l := range raw {
		if strings.Contains(string(l), `"type":"step"`) && strings.Contains(string(l), `"status":"running"`) {
			n++
		}
	}
	return n
}

func (s *Server) skills(dir string, saved bool) []draft {
	entries, _ := os.ReadDir(filepath.Join(s.LabDir, dir))
	var out []draft
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		d := draft{Name: e.Name(), Saved: saved}
		if f, err := os.Open(filepath.Join(s.LabDir, dir, e.Name(), "SKILL.md")); err == nil {
			sc := bufio.NewScanner(f)
			for i := 0; sc.Scan() && i < 30; i++ {
				if v, ok := strings.CutPrefix(sc.Text(), "description:"); ok {
					d.Description = strings.Trim(strings.TrimSpace(v), `"'`)
					break
				}
			}
			f.Close()
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Server) learnStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Runtime string `json:"runtime"`
	}
	readJSON(w, r, &in)
	if c := s.learnConv(); c != nil && s.Agents.Running(c.ID) {
		writeJSON(w, c)
		return
	}
	rt := in.Runtime
	if rt == "" || s.Agents.Runtimes[rt] == nil {
		var err error
		if rt, err = s.pickRuntime(r.Context()); err != nil {
			jsonErr(w, http.StatusConflict, err)
			return
		}
	}
	c, err := s.Store.NewConv("Learn your lab", rt, "learn", "")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	s.setConvModel(r.Context(), c.ID, rt, true)
	// Studying the lab only looks: anything that isn't a read is refused
	// without asking you, and Homie works around it.
	s.Store.EditConv(c.ID, func(c *store.Conv) { c.Mode = "read" })
	if err := s.Agents.Send(c.ID, learnPrompt, false); err != nil {
		jsonErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, s.Store.Conv(c.ID))
}

func (s *Server) git(args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", s.LabDir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "nothing to commit") {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Server) learnSkill(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Action string }
	if !readJSON(w, r, &in) {
		return
	}
	if !validName.MatchString(in.Name) {
		jsonErr(w, http.StatusBadRequest, errors.New("bad skill name"))
		return
	}
	from := filepath.Join(s.LabDir, ".agents/skill-drafts", in.Name)
	to := filepath.Join(s.LabDir, ".agents/skills", in.Name)
	switch in.Action {
	case "save":
		if info, err := os.Lstat(filepath.Join(from, "SKILL.md")); err != nil || !info.Mode().IsRegular() {
			jsonErr(w, http.StatusConflict, errors.New("draft unavailable, reload the skills list"))
			return
		}
		if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
			jsonErr(w, 500, err)
			return
		}
		backup := to + ".previous"
		moved := false
		if _, err := os.Stat(to); err == nil {
			if err := os.Rename(to, backup); err != nil {
				jsonErr(w, 500, err)
				return
			}
			moved = true
		}
		if err := os.Rename(from, to); err != nil {
			if moved {
				os.Rename(backup, to)
			}
			jsonErr(w, http.StatusBadRequest, err)
			return
		}
		if moved {
			os.RemoveAll(backup)
		}
		s.git("add", "-A", ".agents")
		s.git("commit", "-q", "-m", "Add skill "+in.Name)
	case "skip":
		os.RemoveAll(from)
	case "remove":
		os.RemoveAll(to)
		s.git("add", "-A", ".agents")
		s.git("commit", "-q", "-m", "Remove skill "+in.Name)
	default:
		jsonErr(w, http.StatusBadRequest, errors.New("action is save, skip or remove"))
		return
	}
	s.learnState(w, r)
}

func (s *Server) learnStandards(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text *string `json:"text"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Text != nil {
		if err := os.WriteFile(filepath.Join(s.LabDir, "standards.md"), []byte(*in.Text), 0o644); err != nil {
			jsonErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	s.git("add", "standards.md")
	s.git("commit", "-q", "-m", "Standards checked by you")
	s.learnState(w, r)
}

func (s *Server) learnDone(w http.ResponseWriter, r *http.Request) {
	for _, f := range []string{"standards.md", "inventory.md", "questions.md", "notes"} {
		s.git("add", "-A", "--", f)
	}
	s.git("commit", "-q", "-m", "Learn the lab")
	s.Store.UpdateConfig(func(c *store.Config) { c.LearnDone = true })
	writeJSON(w, map[string]bool{"ok": true})
}
