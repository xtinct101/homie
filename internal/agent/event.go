// Package agent runs conversations on an agent runtime (Codex or Claude
// Code), turns their output into one event stream for the web app, and
// decides which of their actions run on their own and which wait for you.
package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"homie/internal/store"
)

// Event is one thing that happened in a conversation. Events with the same
// Type and ID update each other: a step starts as "running" and a later
// event with the same ID fills in its output.
type Event struct {
	Images    []string `json:"images,omitempty"`
	Seq       int64    `json:"seq,omitempty"`
	T         int64    `json:"t"`
	Type      string   `json:"type"` // user turn text text_delta step step_delta approval question error notice
	ID        string   `json:"id,omitempty"`
	Text      string   `json:"text,omitempty"`
	Kind      string   `json:"kind,omitempty"`  // step: read change edit web tool; approval: command edit
	Title     string   `json:"title,omitempty"` // the command, path or query
	Detail    string   `json:"detail,omitempty"`
	Output    string   `json:"output,omitempty"`
	Status    string   `json:"status,omitempty"`
	Exit      *int     `json:"exit,omitempty"`
	Protected string   `json:"protected,omitempty"`
	// Risky says why a change asks even in Auto mode.
	Risky string `json:"risky,omitempty"`
	// Secret says which secret file a step reads. Read only and Ask stop
	// for it; Auto lets it run.
	Secret string `json:"secret,omitempty"`
	// Danger says why a step asks even in Full access (deletions).
	Danger string `json:"danger,omitempty"`
	// Auto is set on an approval that Auto mode gave.
	Auto      bool       `json:"auto,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Questions []Question `json:"questions,omitempty"`
	Answers   [][]string `json:"answers,omitempty"`
	About     string     `json:"about,omitempty"`
	Runtime   string     `json:"runtime,omitempty"`
	live      bool
}

// Live reports whether the event is only streamed, not stored.
func (e Event) Live() bool { return e.live }

type Question struct {
	ID       string   `json:"id"`
	Header   string   `json:"header,omitempty"`
	Question string   `json:"question"`
	Options  []Option `json:"options,omitempty"`
	Multi    bool     `json:"multi,omitempty"`
}

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Decision is your answer to an approval card or a question card.
type Decision struct {
	Action  string     `json:"action"` // approve, always, deny
	Answers [][]string `json:"answers,omitempty"`
}

// Turn is one message and the agent's work on it.
type Turn struct {
	Conv *store.Conv
	Message
	// ReadOnly turns (the daily check) refuse anything that needs approval.
	ReadOnly bool
	Emit     func(Event)
	// Ask shows an approval or question card and waits for the answer.
	Ask func(ctx context.Context, ev Event) Decision
	// Save stores changes to Conv (thread and session ids).
	Save   func(fn func(c *store.Conv))
	Policy *Policy
	// allowed commands for "always allow in this conversation"
	Allowed func(cmd string) bool
	Allow   func(cmd string)

	steerMu sync.Mutex
	steer   func(Message) error
}

// ErrNoSteer means the running turn can't take another message now; the
// manager queues it for the next turn instead.
var ErrNoSteer = errors.New("the agent can't take a message right now")

// SetSteer is called by a runtime while a turn can take more messages
// (nil when it no longer can).
func (t *Turn) SetSteer(f func(Message) error) {
	t.steerMu.Lock()
	t.steer = f
	t.steerMu.Unlock()
}

// Steer hands a message you sent mid-turn to the running agent, like
// typing while Codex or Claude Code is working in the desktop apps.
func (t *Turn) Steer(msg Message) error {
	t.steerMu.Lock()
	f := t.steer
	t.steerMu.Unlock()
	if f == nil {
		return ErrNoSteer
	}
	return f(msg)
}

// Status is what the web app shows about a runtime.
type Status struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Installed bool   `json:"installed"`
	SignedIn  bool   `json:"signed_in"`
	Account   string `json:"account,omitempty"`
	Error     string `json:"error,omitempty"`
	Login     *Login `json:"login,omitempty"`
}

// Login is a sign-in in progress.
type Login struct {
	URL     string `json:"url"`
	Code    string `json:"code,omitempty"`  // a code you type at URL (Codex)
	Paste   bool   `json:"paste,omitempty"` // you paste a code back here (Claude)
	Started int64  `json:"started"`
	Error   string `json:"error,omitempty"`
}

// Runtime is Codex or Claude Code.
type Runtime interface {
	Name() string
	Status(ctx context.Context) Status
	Run(ctx context.Context, t *Turn) error
	Models(ctx context.Context) ([]Model, error)
}

// Model is one model a runtime offers.
type Model struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	Default       bool     `json:"default,omitempty"`
}

// Suggest picks Homie's default model and effort. deep is for studying the
// lab, the daily check and writing skills, where a weak model does real harm:
// it gets the strongest model with high effort. Chats get the runtime's
// recommended model with medium effort.
func Suggest(runtime string, models []Model, deep bool) (model, effort string) {
	if len(models) == 0 {
		return "", ""
	}
	pick := models[0]
	for _, m := range models {
		if m.Default {
			pick = m
		}
	}
	if runtime == "claude" {
		order := []string{"opus", "sonnet"}
		if deep {
			order = []string{"fable", "opus", "sonnet"}
		}
	find:
		for _, want := range order {
			for _, m := range models {
				if m.ID == want {
					pick = m
					break find
				}
			}
		}
	}
	effort = "medium"
	if deep {
		effort = "high"
	}
	if len(pick.Efforts) > 0 && !hasString(pick.Efforts, effort) {
		effort = pick.DefaultEffort
	}
	return pick.ID, effort
}

func hasString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func now() int64 { return time.Now().UnixMilli() }

func intp(v int) *int { return &v }
