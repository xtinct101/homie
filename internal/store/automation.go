package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Kept outside the agent's Git worktree. Manual overrides every enrollment.
type UpdatePolicy struct {
	Revision  int64             `json:"revision"`
	Mode      string            `json:"mode"`
	Start     string            `json:"start"`
	End       string            `json:"end"`
	MinHours  int               `json:"min_hours"`
	ScanHours int               `json:"scan_hours"`
	Notify    bool              `json:"notify"`
	Research  bool              `json:"research"`
	Services  map[string]string `json:"services"`
}

func DefaultPolicy() UpdatePolicy {
	return UpdatePolicy{Mode: "manual", Start: "03:00", End: "05:00", MinHours: 48, ScanHours: 6, Notify: true, Research: true, Services: map[string]string{}}
}

func (p UpdatePolicy) ModeFor(service string) string {
	if p.Mode != "ai" && p.Mode != "rules" {
		return "manual"
	}
	switch mode := p.Services[service]; mode {
	case "ai", "rules":
		return mode
	case "inherit":
		return p.Mode
	}
	return "manual"
}

// Window identifies one local maintenance period even across midnight or a
// repeated hour. The end is exclusive.
func (p UpdatePolicy) Window(now time.Time) string {
	t := now.Format("15:04")
	if p.Start < p.End {
		if t < p.Start || t >= p.End {
			return ""
		}
	} else if t < p.End {
		now = now.AddDate(0, 0, -1)
	} else if t < p.Start || p.Start == p.End {
		return ""
	}
	return now.Format("2006-01-02")
}

type UpdateVote struct {
	Key       string `json:"key"`
	Decision  string `json:"decision"`
	Reason    string `json:"reason"`
	Source    string `json:"source,omitempty"`
	Container string `json:"container"`
}

type MaintenanceEvent struct {
	At      int64  `json:"at"`
	Service string `json:"service"`
	Tag     string `json:"tag"`
	Key     string `json:"key"`
	Mode    string `json:"mode"`
	Result  string `json:"result"`
	Detail  string `json:"detail"`
}

type Automation struct {
	Policy   UpdatePolicy          `json:"policy"`
	Check    string                `json:"check,omitempty"`
	Reviewed int64                 `json:"reviewed,omitempty"`
	Votes    map[string]UpdateVote `json:"votes,omitempty"`
	Window   string                `json:"window,omitempty"`
	Paused   map[string]string     `json:"paused,omitempty"`
	History  []MaintenanceEvent    `json:"history,omitempty"`
}

func ReadAutomation(dir string) (Automation, error) {
	var a Automation
	b, err := os.ReadFile(filepath.Join(dir, "automation.json"))
	if errors.Is(err, os.ErrNotExist) {
		a.Policy = DefaultPolicy()
		return a, nil
	}
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(b, &a)
	return a, err
}

// Read, change and atomically replace the journal. Failed writes must not
// grant authorization or lose the previous policy.
func (s *Store) ChangeAutomation(fn func(*Automation) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := ReadAutomation(s.dir)
	if err != nil {
		return err
	}
	if err = fn(&a); err != nil {
		return err
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.dir, "automation.json"), b, 0600)
}
