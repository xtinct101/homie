package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"homie/internal/labview"
	"homie/internal/store"
)

var refusal = regexp.MustCompile(`(?m)^Reason: (.{1,200})$`)

var recoveryPath = regexp.MustCompile(`(?m)^Recovery directory: (/var/backups/homie/[A-Za-z0-9_-]+)$`)

// A token authorizes exactly one preview, including membership, protection
// and source revision. Never cache the editor's text.
type confirmation struct {
	plan  *labview.Plan
	until time.Time
}

func (s *Server) labPlan(w http.ResponseWriter, r *http.Request) {
	var a labview.Action
	if !readJSON(w, r, &a) {
		return
	}
	p, err := s.Lab.Preview(r.Context(), a)
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	// A review can explain an unmet prerequisite without granting a run token.
	if len(p.Blocked) > 0 {
		writeJSON(w, p)
		return
	}
	token := store.RandomHex(16)
	s.planMu.Lock()
	if s.plans == nil {
		s.plans = map[string]confirmation{}
	}
	for k, c := range s.plans {
		if time.Now().After(c.until) {
			delete(s.plans, k)
		}
	}
	p.Token = token
	s.plans[token] = confirmation{p, time.Now().Add(5 * time.Minute)}
	s.planMu.Unlock()
	writeJSON(w, p)
}

func (s *Server) labRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		labview.Action
		Token             string `json:"token"`
		AcceptRuntimeOnly bool   `json:"accept_runtime_only"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	s.planMu.Lock()
	c, ok := s.plans[in.Token]
	delete(s.plans, in.Token)
	s.planMu.Unlock()
	if !ok || time.Now().After(c.until) {
		jsonErr(w, 409, errors.New("preview expired, review the action again"))
		return
	}
	a := in.Action
	p := c.plan
	if p.Update != nil && p.Update.RuntimeOnly && !in.AcceptRuntimeOnly {
		jsonErr(w, 409, errors.New("review the update and confirm manual application verification"))
		return
	}
	if !p.ReadOnly {
		fresh, err := s.Lab.Recheck(r.Context(), a, p)
		if err != nil {
			jsonErr(w, 409, err)
			return
		}
		p = fresh
	}
	var input *string
	if !p.ReadOnly && a.Do == "save" {
		input = a.Content
	}
	out, code, _, runErr := s.executePlan(r.Context(), p, a, input, "you")
	if input != nil && runErr != nil {
		out = map[int]string{40: "Source is missing or a symbolic link", 41: "Cannot lock the project directory", 42: "Source changed. Reopen it before saving.", 43: "Upload failed integrity check", 44: "Compose validation failed. Check YAML, paths and required variables."}[code]
		if out == "" {
			out = "Save failed. Check permissions and required guest tools."
		}
	}
	res := map[string]any{"ok": runErr == nil && code == 0, "output": tail(out, 64000), "exit": code, "command": p.Command, "title": p.Title}
	if p.ReadOnly && a.Do == "view" && runErr == nil {
		if len(out) > 262144 || !utf8.ValidString(out) {
			jsonErr(w, 400, errors.New("expected a UTF-8 source up to 256 KiB"))
			return
		}
		res["output"] = out
		res["revision"] = labview.Digest(out)
	}
	writeJSON(w, res)
}

// Both interactive and scheduled deployments use the same verification,
// recovery reporting, Git metadata and audit trail.
func (s *Server) executePlan(ctx context.Context, p *labview.Plan, a labview.Action, input *string, who string) (out string, code int, note string, runErr error) {
	out, code, runErr = s.Lab.Run(context.WithoutCancel(ctx), p, input)

	if p.Update != nil {
		note = "Update failed"
		success := "Verified exact image and healthy service."
		if p.Update.RuntimeOnly {
			success = "Verified exact image and stable container for 30 seconds."
		}
		if code == 0 && !strings.Contains(out, success) {
			code = -1
			out += "\nNo verification received. Inspect the service before retrying."
		}
		if code == 0 && p.Update.RuntimeOnly {
			note = "Container stable · check the application manually"
			if strings.Contains(out, "Web page responded") {
				note = "Container stable · web page responded"
			}
		} else if code == 0 {
			note = "Verified"
		} else if strings.Contains(out, "Restored and verified previous image.") {
			note = "Rolled back"
			if strings.Contains(out, "Restored the app's data from the backup.") {
				note += " with the app's data"
			}
		} else if strings.Contains(out, "Automatic recovery failed.") {
			note = "Update failed · needs manual recovery"
		} else if strings.Contains(out, "Nothing was changed.") {
			note = "Not started"
		}
		if why := refusal.FindStringSubmatch(out); why != nil {
			note += " · " + why[1]
		}
		if path := recoveryPath.FindStringSubmatch(out); path != nil {
			note += " · " + path[1]
		}
		if err := s.recordDeployment(p.Update, note); err != nil {
			out += "\nCould not commit deployment metadata. See Recent actions."
		}
		if who == "you" && s.startScan != nil {
			s.startScan()
		}
	}
	if runErr != nil && out == "" {
		out = runErr.Error()
	}
	if !p.ReadOnly {
		s.Store.Audit(store.Audit{Who: who, Target: fmt.Sprintf("%s %d %s", a.What, a.Guest, a.Name), Command: p.Command, Exit: code, Note: note})
	}
	return
}
