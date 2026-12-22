package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homie/internal/store"
)

// Manager runs conversations and fans their events out to the web app.
type Manager struct {
	Store    *store.Store
	Runtimes map[string]Runtime
	Policy   *Policy
	// Notify sends a phone alert; link is a path in the web app.
	Notify func(title, body, link string)

	mu     sync.Mutex
	live   map[string]*live
	active atomic.Int32
}

type live struct {
	emitMu  sync.Mutex // serialize seq, append and delivery within this conversation
	subs    map[chan Event]struct{}
	partial map[string]string // text id -> text so far
	output  map[string]string // step id -> output so far
	cancel  context.CancelFunc
	turn    *Turn     // the running turn, for messages sent mid-turn
	queue   []Message // messages waiting for the next turn
	pending map[string]*pending
	allowed map[string]bool
}

type pending struct {
	ev Event
	ch chan Decision
}

func NewManager(st *store.Store, pol *Policy, rts ...Runtime) *Manager {
	m := &Manager{Store: st, Policy: pol, Runtimes: map[string]Runtime{}, live: map[string]*live{}}
	for _, r := range rts {
		m.Runtimes[r.Name()] = r
	}
	return m
}

func (m *Manager) get(id string) *live {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.live[id]
	if l == nil {
		l = &live{subs: map[chan Event]struct{}{}, partial: map[string]string{}, output: map[string]string{},
			pending: map[string]*pending{}, allowed: map[string]bool{}}
		m.live[id] = l
	}
	return l
}

// Emit stores an event (unless it is a live delta) and sends it to everyone
// watching the conversation.
func (m *Manager) Emit(convID string, ev Event) {
	if ev.T == 0 {
		ev.T = now()
	}
	l := m.get(convID)
	l.emitMu.Lock()
	defer l.emitMu.Unlock()
	switch ev.Type {
	case "text_delta":
		ev.live = true
		m.mu.Lock()
		l.partial[ev.ID] += ev.Text
		m.mu.Unlock()
	case "step_delta":
		ev.live = true
		m.mu.Lock()
		if len(l.output[ev.ID]) < 64<<10 {
			l.output[ev.ID] += ev.Output
		}
		m.mu.Unlock()
	case "text":
		m.mu.Lock()
		delete(l.partial, ev.ID)
		m.mu.Unlock()
	case "step":
		if ev.Status != "running" {
			m.mu.Lock()
			delete(l.output, ev.ID)
			m.mu.Unlock()
		}
	}
	if !ev.live {
		c, err := m.Store.EditConv(convID, func(c *store.Conv) {
			c.Seq++
			c.Updated = time.Now()
		})
		if err != nil {
			log.Printf("conversation %s: %v", convID, err)
			return
		}
		ev.Seq = c.Seq
		if err := m.Store.Append(convID, ev); err != nil {
			log.Printf("conversation %s: %v", convID, err)
		}
	}
	m.mu.Lock()
	for ch := range l.subs {
		select {
		case ch <- ev:
		default: // a slow client misses live deltas; it reloads on reconnect
		}
	}
	m.mu.Unlock()
}

// Subscribe returns stored events after seq, then live ones until cancel.
func (m *Manager) Subscribe(convID string, since int64) (past []json.RawMessage, snapshot []Event, ch chan Event, cancel func(), err error) {
	l := m.get(convID)
	ch = make(chan Event, 512)
	m.mu.Lock()
	l.subs[ch] = struct{}{}
	for id, t := range l.partial {
		snapshot = append(snapshot, Event{Type: "text_delta", ID: id, Text: t, live: true})
	}
	for id, o := range l.output {
		snapshot = append(snapshot, Event{Type: "step_delta", ID: id, Output: o, live: true})
	}
	m.mu.Unlock()
	cancel = func() {
		m.mu.Lock()
		delete(l.subs, ch)
		m.mu.Unlock()
	}
	all, err := m.Store.Events(convID)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, err
	}
	for _, raw := range all {
		var head struct {
			Seq int64 `json:"seq"`
		}
		if json.Unmarshal(raw, &head) == nil && head.Seq > since {
			past = append(past, raw)
		}
	}
	return past, snapshot, ch, cancel, nil
}

// Send adds your message to a conversation and starts the agent on it.
// While a turn runs, the message goes into it (as in the desktop apps);
// if the agent can't take it right now, it runs as soon as the turn ends.
func (m *Manager) Send(convID, text string, readOnly bool) error {
	return m.send(convID, Message{Text: text}, readOnly, true)
}

func (m *Manager) SendMessage(convID string, msg Message) error {
	return m.send(convID, msg, false, true)
}

func (m *Manager) send(convID string, msg Message, readOnly, showUser bool) error {
	text := msg.Text
	c := m.Store.Conv(convID)
	if c == nil {
		return fmt.Errorf("no conversation %s", convID)
	}
	rt := m.Runtimes[c.Runtime]
	if rt == nil {
		return fmt.Errorf("unknown AI %q", c.Runtime)
	}
	l := m.get(convID)
	m.mu.Lock()
	if l.cancel != nil {
		// Each queued image message can retain up to 8 MiB while a tool runs.
		if len(msg.Images) > 0 && len(l.queue) >= 4 {
			m.mu.Unlock()
			return errors.New("wait for the queued messages to finish before sending more images")
		}
		// A one-question card that is waiting takes the message as its answer.
		for id, p := range l.pending {
			if p.ev.Type == "question" && len(p.ev.Questions) == 1 {
				if len(msg.Images) > 0 {
					m.mu.Unlock()
					return errors.New("answer the pending question before sending an image")
				}
				delete(l.pending, id)
				m.mu.Unlock()
				p.ch <- Decision{Action: "approve", Answers: [][]string{{text}}}
				return nil
			}
		}
		running := l.turn
		m.mu.Unlock()
		if showUser {
			m.Emit(convID, msg.userEvent())
		}
		if running == nil || running.Steer(msg) != nil {
			m.mu.Lock()
			if l.cancel != nil {
				l.queue = append(l.queue, msg)
				m.mu.Unlock()
				return nil
			}
			m.mu.Unlock()
			return m.send(convID, msg, readOnly, false) // the turn just ended
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	m.mu.Unlock()

	if c.Title == "" || c.Title == "New conversation" {
		title := titleFrom(text)
		if text == "" && len(msg.Images) > 0 {
			title = "Image review"
		}
		m.Store.EditConv(convID, func(c *store.Conv) { c.Title = title })
	}
	m.Store.EditConv(convID, func(c *store.Conv) { c.Running = true })
	agentText := text
	if c.About != "" && c.Seq == 0 {
		agentText = "This is about " + c.About + " (from a button in Homie's admin pages). " + text
	}
	if showUser {
		ev := msg.userEvent()
		ev.About = c.About
		m.Emit(convID, ev)
	}
	m.Emit(convID, Event{Type: "turn", ID: "t", Status: "running", Runtime: c.Runtime})

	t := &Turn{
		Conv:     m.Store.Conv(convID),
		Message:  Message{Text: agentText, Images: msg.Images},
		ReadOnly: readOnly,
		Policy:   m.Policy,
		Emit:     func(ev Event) { m.Emit(convID, ev) },
		Ask:      func(ctx context.Context, ev Event) Decision { return m.ask(ctx, convID, ev, readOnly) },
		Save: func(fn func(c *store.Conv)) {
			m.Store.EditConv(convID, fn)
		},
		Allowed: func(cmd string) bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			c := m.Store.Conv(convID)
			return !readOnly && c != nil && c.Mode != "read" && l.allowed[cmd]
		},
		Allow: func(cmd string) {
			m.mu.Lock()
			l.allowed[cmd] = true
			m.mu.Unlock()
		},
	}
	m.mu.Lock()
	l.turn = t
	m.mu.Unlock()
	m.active.Add(1)
	go func() {
		defer m.active.Add(-1)
		status := "done"
		err := rt.Run(ctx, t)
		switch {
		case ctx.Err() != nil:
			status = "stopped"
		case err != nil:
			status = "failed"
			m.Emit(convID, Event{Type: "error", Text: err.Error()})
		}
		m.mu.Lock()
		l.cancel, l.turn = nil, nil
		for id, p := range l.pending {
			close(p.ch)
			delete(l.pending, id)
		}
		// Preserve the order and caption of each queued image message.
		var queued *Message
		if status == "stopped" {
			l.queue = nil
		} else if len(l.queue) > 0 {
			next := l.queue[0]
			l.queue[0] = Message{}
			l.queue = l.queue[1:]
			for len(next.Images) == 0 && len(l.queue) > 0 && len(l.queue[0].Images) == 0 {
				next.Text += "\n\n" + l.queue[0].Text
				l.queue = l.queue[1:]
			}
			queued = &next
		}
		m.mu.Unlock()
		m.Store.EditConv(convID, func(c *store.Conv) { c.Running, c.Waiting = false, false })
		m.Emit(convID, Event{Type: "turn", ID: "t", Status: status})
		cancel()
		if queued != nil {
			if err := m.send(convID, *queued, readOnly, false); err != nil {
				m.Emit(convID, Event{Type: "error", Text: err.Error()})
			}
		}
	}()
	return nil
}

// Stop interrupts the running turn.
func (m *Manager) Stop(convID string) {
	l := m.get(convID)
	m.mu.Lock()
	c := l.cancel
	l.queue = nil
	m.mu.Unlock()
	if c != nil {
		c()
	}
}

// Busy includes pending approvals and the handoff between queued turns.
func (m *Manager) Busy() bool { return m.active.Load() != 0 }

// Running reports whether a turn is in progress.
func (m *Manager) Running(convID string) bool {
	l := m.get(convID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return l.cancel != nil
}

// Wait blocks until the conversation's turn ends or ctx ends.
func (m *Manager) Wait(ctx context.Context, convID string) {
	for m.Running(convID) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Decide answers an open approval or question card.
func (m *Manager) Decide(convID, id string, d Decision) error {
	l := m.get(convID)
	m.mu.Lock()
	p := l.pending[id]
	if p != nil {
		delete(l.pending, id)
	}
	m.mu.Unlock()
	if p == nil {
		return errors.New("that card is no longer waiting; the agent may have stopped")
	}
	p.ch <- d
	return nil
}

func (m *Manager) ask(ctx context.Context, convID string, ev Event, readOnly bool) Decision {
	// The mode is read now, so switching it in the chat applies at once.
	mode := ""
	if c := m.Store.Conv(convID); c != nil {
		mode = c.Mode
		if mode == "" && (c.Kind == "learn" || c.Kind == "check") {
			mode = "read" // made before modes existed
		}
	}
	if readOnly || mode == "read" {
		ev.Status = "refused"
		ev.Reason = "this conversation is read-only; switch it to Ask or Auto to let Homie change things"
		if readOnly {
			ev.Reason = "this run is read-only; nothing that needs approval runs"
		}
		m.Emit(convID, ev)
		return Decision{Action: "deny"}
	}
	// Auto works like the desktop apps' auto modes: everything runs except
	// the short risky list and protected names. Secret reads run too; the
	// lab's AGENTS.md says never to repeat a secret.
	// Full access is the providers' full access: no prompts at all, except
	// protected names and deletions.
	if ev.Type == "approval" && ev.Protected == "" &&
		(mode == "auto" && ev.Risky == "" || mode == "full" && ev.Danger == "") {
		ev.Status, ev.Auto = "approved", true
		m.Store.Audit(store.Audit{Who: convID, Target: ev.Kind, Command: ev.Title, Note: mode + " mode"})
		m.Emit(convID, ev)
		return Decision{Action: "approve"}
	}
	l := m.get(convID)
	p := &pending{ev: ev, ch: make(chan Decision, 1)}
	m.mu.Lock()
	l.pending[ev.ID] = p
	m.mu.Unlock()
	ev.Status = "waiting"
	m.Emit(convID, ev)
	m.Store.EditConv(convID, func(c *store.Conv) { c.Waiting = true })

	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	var d Decision
	for done := false; !done; {
		select {
		case dec, ok := <-p.ch:
			if !ok {
				dec = Decision{Action: "deny"}
			}
			d, done = dec, true
		case <-ctx.Done():
			d, done = Decision{Action: "deny"}, true
			m.mu.Lock()
			delete(l.pending, ev.ID)
			m.mu.Unlock()
		case <-timer.C:
			if m.Notify != nil {
				c := m.Store.Conv(convID)
				what := ev.Title
				if ev.Type == "question" && len(ev.Questions) > 0 {
					what = ev.Questions[0].Question
				}
				title := "Homie is waiting for you"
				if c != nil {
					title += ": " + c.Title
				}
				m.Notify(title, what, "/#chat/"+convID)
			}
		}
	}
	m.Store.EditConv(convID, func(c *store.Conv) { c.Waiting = false })
	switch d.Action {
	case "approve", "always":
		ev.Status = "approved"
		if ev.Type == "question" {
			ev.Status = "answered"
			ev.Answers = d.Answers
		} else {
			m.Store.Audit(store.Audit{Who: convID, Target: ev.Kind, Command: ev.Title, Note: "approved in chat"})
		}
	default:
		ev.Status = "denied"
	}
	m.Emit(convID, ev)
	return d
}

// Pending returns the open cards of a conversation.
func (m *Manager) Pending(convID string) []Event {
	l := m.get(convID)
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	for _, p := range l.pending {
		out = append(out, p.ev)
	}
	return out
}

func titleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if len(t) > 60 {
		t = t[:57]
		if i := strings.LastIndexByte(t, ' '); i > 30 {
			t = t[:i]
		}
		t += "…"
	}
	if t == "" {
		t = "New conversation"
	}
	return t
}

// decideCommand applies the policy to a command and asks when needed. It
// returns the decision and the step kind to show ("read" or "change").
func decideCommand(ctx context.Context, t *Turn, id, cmd, reason string) (Decision, string) {
	cmd = unwrapShell(strings.TrimSpace(cmd))
	v, why := t.Policy.Command(cmd)
	switch v {
	case Allow:
		if why == NoteWrite {
			return Decision{Action: "approve"}, "note"
		}
		return Decision{Action: "approve"}, "read"
	case Forbid:
		t.Emit(Event{Type: "approval", ID: id, Kind: "command", Title: cmd, Status: "refused", Reason: why})
		return Decision{Action: "deny"}, "change"
	}
	if v == Ask && t.Allowed != nil && t.Allowed(cmd) {
		return Decision{Action: "approve"}, "change"
	}
	ev := Event{Type: "approval", ID: id, Kind: "command", Title: cmd, Reason: reason, Risky: t.Policy.Risky(cmd), Secret: t.Policy.Secret(cmd), Danger: t.Policy.Destructive(cmd)}
	if v == Protected {
		ev.Protected = why
	}
	d := t.Ask(ctx, ev)
	if d.Action == "always" && v == Ask && t.Allow != nil {
		t.Allow(cmd)
	}
	return d, "change"
}

// decideEdits applies the policy to file edits.
func decideEdits(ctx context.Context, t *Turn, id string, paths []string, diff string) Decision {
	worst := Allow
	why := ""
	for _, p := range paths {
		v, w := t.Policy.Edit(p)
		if v > worst {
			worst, why = v, w
		}
	}
	if hit := t.Policy.ProtectedHit(strings.Join(paths, " ") + "\n" + diff); hit != "" && worst == Ask {
		worst, why = Protected, hit
	}
	switch worst {
	case Allow:
		return Decision{Action: "approve"}
	case Forbid:
		t.Emit(Event{Type: "approval", ID: id, Kind: "edit", Title: strings.Join(paths, ", "), Status: "refused", Reason: why})
		return Decision{Action: "deny"}
	}
	ev := Event{Type: "approval", ID: id, Kind: "edit", Title: strings.Join(paths, ", "), Detail: clip(diff, 20000)}
	for _, p := range paths {
		if !strings.HasPrefix(p, t.Policy.LabDir) && (strings.HasPrefix(p, "/etc/") || strings.HasPrefix(p, "/usr/") || strings.HasPrefix(p, "/root/") || strings.HasPrefix(p, "/boot/")) {
			ev.Risky = "changes system files"
		}
		if why := SecretFile(p); why != "" && !(certName(p) && certText(diff)) {
			ev.Risky = "writes " + p + ", which holds passwords or keys"
		}
	}
	if worst == Protected {
		ev.Protected = why
	}
	return t.Ask(ctx, ev)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n… (cut)"
}
