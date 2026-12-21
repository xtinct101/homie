package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"homie/internal/store"
)

// Codex drives `codex app-server` (JSON-RPC over stdio). One server process
// serves every Codex conversation; each conversation is a Codex thread.
type Codex struct {
	Bin string
	Cwd string

	mu              sync.Mutex
	cmd             *exec.Cmd
	in              io.WriteCloser
	wmu             sync.Mutex
	next            int64
	calls           map[int64]chan rpcReply
	threads         map[string]chan rpcMsg // thread id -> running turn
	loaded          map[string]bool
	login           *Login
	loginID         string
	account         string
	signedIn        bool
	checked         time.Time
	statusMu        sync.Mutex
	refreshed       time.Time
	models          []Model
	modelsAt        time.Time
	modelGeneration uint64
	// ready closes when the app-server finished its initialize handshake;
	// Codex answers "Not initialized" to anything sent before that.
	ready   chan struct{}
	initErr error
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

func NewCodex(bin, cwd string) *Codex {
	if bin == "" {
		bin = "codex"
	}
	return &Codex{Bin: bin, Cwd: cwd, calls: map[int64]chan rpcReply{}, threads: map[string]chan rpcMsg{}, loaded: map[string]bool{}}
}

func (c *Codex) Name() string { return "codex" }

func (c *Codex) start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil {
		return nil
	}
	cmd := exec.Command(c.Bin, "app-server")
	cmd.Dir = c.Cwd
	cmd.Env = os.Environ()
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	lw := &logWriter{prefix: "codex: "}
	cmd.Stderr = lw
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("can't start Codex: %w", err)
	}
	c.cmd, c.in = cmd, in
	c.loaded = map[string]bool{}
	ready := make(chan struct{})
	c.ready, c.initErr = ready, nil
	go c.read(out)
	go func() {
		err := cmd.Wait()
		log.Printf("codex app-server exited: %v", err)
		c.mu.Lock()
		c.cmd = nil
		calls := c.calls
		c.calls = map[int64]chan rpcReply{}
		threads := c.threads
		c.threads = map[string]chan rpcMsg{}
		c.mu.Unlock()
		stopped := errors.New("Codex stopped")
		if last := lw.Last(); last != "" {
			stopped = fmt.Errorf("Codex stopped: %s", last)
		}
		for _, ch := range calls {
			ch <- rpcReply{err: stopped}
		}
		for _, ch := range threads {
			close(ch)
		}
	}()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := c.rawCall(ctx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "homie", "title": "Homie", "version": "2"}})
		if err == nil {
			c.notify("initialized", nil)
		} else {
			log.Printf("codex initialize: %v", err)
			cmd.Process.Kill() // the next call starts a fresh one
		}
		c.mu.Lock()
		if c.ready == ready {
			c.initErr = err
		}
		c.mu.Unlock()
		close(ready)
	}()
	return nil
}

func (c *Codex) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m rpcMsg
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			continue
		}
		switch {
		case m.Method == "" && len(m.ID) > 0: // a reply to us
			var id int64
			json.Unmarshal(m.ID, &id)
			c.mu.Lock()
			ch := c.calls[id]
			delete(c.calls, id)
			c.mu.Unlock()
			if ch != nil {
				if m.Error != nil {
					ch <- rpcReply{err: errors.New(m.Error.Message)}
				} else {
					ch <- rpcReply{result: m.Result}
				}
			}
		default:
			c.dispatch(m)
		}
	}
}

func (c *Codex) dispatch(m rpcMsg) {
	switch m.Method {
	case "account/login/completed":
		var p struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		json.Unmarshal(m.Params, &p)
		c.mu.Lock()
		if p.Success {
			c.login = nil
			c.checked = time.Time{}
			c.invalidateModels()
		} else if c.login != nil {
			c.login.Error = p.Error
		}
		c.mu.Unlock()
		return
	case "account/updated":
		c.mu.Lock()
		c.checked = time.Time{}
		c.invalidateModels()
		c.mu.Unlock()
		return
	}
	var p struct {
		ThreadID string `json:"threadId"`
	}
	json.Unmarshal(m.Params, &p)
	c.mu.Lock()
	ch := c.threads[p.ThreadID]
	c.mu.Unlock()
	if ch != nil {
		ch <- m
		return
	}
	if len(m.ID) > 0 { // a request for a thread nobody is running
		c.reply(m.ID, map[string]any{"decision": "decline"})
	}
}

func (c *Codex) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.mu.Lock()
	in := c.in
	c.mu.Unlock()
	if in == nil {
		return errors.New("Codex is not running")
	}
	_, err = in.Write(append(b, '\n'))
	return err
}

func (c *Codex) notify(method string, params any) {
	m := map[string]any{"method": method}
	if params != nil {
		m["params"] = params
	}
	c.write(m)
}

func (c *Codex) reply(id json.RawMessage, result any) {
	c.write(map[string]any{"id": id, "result": result})
}

func (c *Codex) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := c.start(); err != nil {
		return nil, err
	}
	// Wait for the initialize handshake (a request right after a restart
	// otherwise fails with "Not initialized").
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	err := c.initErr
	c.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("Codex didn't start: %w", err)
	}
	return c.rawCall(ctx, method, params)
}

// rawCall sends a request without waiting for initialize.
func (c *Codex) rawCall(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	ch := make(chan rpcReply, 1)
	c.calls[id] = ch
	c.mu.Unlock()
	if err := c.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Caller holds mu. In-flight replies from a previous account must not refill the cache.
func (c *Codex) invalidateModels() {
	c.models = nil
	c.modelGeneration++
}

// Models lists the models Codex offers (cached for 10 minutes).
func (c *Codex) Models(ctx context.Context) ([]Model, error) {
	c.mu.Lock()
	if c.models != nil && time.Since(c.modelsAt) < 10*time.Minute {
		m := c.models
		c.mu.Unlock()
		return m, nil
	}
	generation := c.modelGeneration
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := c.call(ctx, "model/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var r struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
			IsDefault   bool   `json:"isDefault"`
			Efforts     []struct {
				Effort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
			DefaultEffort string `json:"defaultReasoningEffort"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("Codex's model list: %w", err)
	}
	var out []Model
	for _, d := range r.Data {
		if d.Hidden {
			continue
		}
		m := Model{ID: d.ID, Name: d.DisplayName, Description: d.Description, DefaultEffort: d.DefaultEffort, Default: d.IsDefault}
		if m.Name == "" {
			m.Name = d.ID
		}
		for _, e := range d.Efforts {
			m.Efforts = append(m.Efforts, e.Effort)
		}
		out = append(out, m)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.modelGeneration {
		return nil, errors.New("Codex account changed while loading models. Refresh the model list")
	}
	c.models, c.modelsAt = out, time.Now()
	return out, nil
}

func (c *Codex) Status(ctx context.Context) Status {
	return c.readAccount(ctx, false)
}

func (c *Codex) Refresh(ctx context.Context) Status {
	return c.readAccount(ctx, true)
}

func (c *Codex) readAccount(ctx context.Context, force bool) Status {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	st := Status{Name: "codex", Label: "Codex"}
	if _, err := exec.LookPath(c.Bin); err != nil {
		st.Error = "Codex is not installed"
		return st
	}
	st.Installed = true
	c.mu.Lock()
	// Refresh managed ChatGPT claims occasionally, never on every login poll.
	refresh := force || (c.signedIn && time.Since(c.refreshed) >= 15*time.Minute)
	fresh := !refresh && time.Since(c.checked) < 30*time.Second
	st.SignedIn, st.Account, st.Login = c.signedIn, c.account, c.login
	c.mu.Unlock()
	if fresh {
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := c.call(ctx, "account/read", map[string]any{"refreshToken": refresh})
	if err != nil {
		st.Error = err.Error()
		return st
	}
	var r struct {
		Account *struct {
			Type     string `json:"type"`
			Email    string `json:"email"`
			PlanType string `json:"planType"`
		} `json:"account"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		st.Error = "Could not read the Codex account"
		return st
	}
	c.mu.Lock()
	c.checked = time.Now()
	if refresh || !c.signedIn {
		c.refreshed = c.checked
	}
	c.signedIn = r.Account != nil
	c.account = ""
	if r.Account != nil {
		c.account = strings.TrimSpace(r.Account.Email + " " + planLabel(r.Account.PlanType))
		c.login = nil
	}
	if force || st.SignedIn != c.signedIn || st.Account != c.account {
		c.invalidateModels()
	}
	st.SignedIn, st.Account, st.Login = c.signedIn, c.account, c.login
	c.mu.Unlock()
	return st
}

func planLabel(p string) string {
	if p == "" || p == "unknown" {
		return ""
	}
	return "(" + p + ")"
}

// Login starts a ChatGPT device-code sign-in: you open the URL on any
// device and type the code.
func (c *Codex) Login(ctx context.Context) (*Login, error) {
	res, err := c.call(ctx, "account/login/start", map[string]any{"type": "chatgptDeviceCode"})
	if err != nil {
		return nil, err
	}
	var r struct {
		LoginID         string `json:"loginId"`
		UserCode        string `json:"userCode"`
		VerificationURL string `json:"verificationUrl"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, err
	}
	l := &Login{URL: r.VerificationURL, Code: r.UserCode, Started: now()}
	c.mu.Lock()
	c.login, c.loginID = l, r.LoginID
	c.mu.Unlock()
	return l, nil
}

func (c *Codex) Logout(ctx context.Context) error {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	_, err := c.call(ctx, "account/logout", map[string]any{})
	c.mu.Lock()
	c.checked = time.Time{}
	if err == nil {
		c.signedIn, c.account, c.login = false, "", nil
		c.invalidateModels()
	}
	c.mu.Unlock()
	return err
}

// Run sends one message to the conversation's Codex thread and turns what
// Codex does into events, until the turn ends.
func (c *Codex) Run(ctx context.Context, t *Turn) error {
	if err := c.start(); err != nil {
		return err
	}
	threadID := t.Conv.ThreadID
	thread := map[string]any{"cwd": c.Cwd, "approvalPolicy": "untrusted", "sandbox": "danger-full-access"}
	c.mu.Lock()
	loaded := threadID != "" && c.loaded[threadID]
	c.mu.Unlock()
	if threadID == "" {
		res, err := c.call(ctx, "thread/start", thread)
		if err != nil {
			return fmt.Errorf("Codex couldn't start a thread: %w", err)
		}
		var r struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		json.Unmarshal(res, &r)
		threadID = r.Thread.ID
		t.Save(func(cv *store.Conv) { cv.ThreadID = threadID })
	} else if !loaded {
		thread["threadId"] = threadID
		thread["excludeTurns"] = true
		if _, err := c.call(ctx, "thread/resume", thread); err != nil {
			return fmt.Errorf("Codex couldn't reopen this conversation: %w", err)
		}
	}
	c.mu.Lock()
	c.loaded[threadID] = true
	ch := make(chan rpcMsg, 256)
	c.threads[threadID] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.threads[threadID] == ch {
			delete(c.threads, threadID)
		}
		c.mu.Unlock()
	}()

	turn := map[string]any{
		"threadId": threadID,
		"input":    []map[string]any{{"type": "text", "text": withCapabilities(t.Text)}},
	}
	if t.Conv.Model != "" {
		turn["model"] = t.Conv.Model
	}
	if t.Conv.Effort != "" {
		turn["effort"] = t.Conv.Effort
	}
	res, err := c.call(ctx, "turn/start", turn)
	if err != nil {
		return fmt.Errorf("Codex didn't take the message: %w", err)
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	json.Unmarshal(res, &started)
	turnID := started.Turn.ID
	t.SetSteer(func(text string) error {
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := c.call(sctx, "turn/steer", map[string]any{
			"threadId": threadID, "expectedTurnId": turnID,
			"input": []map[string]any{{"type": "text", "text": text}},
		})
		return err
	})
	defer t.SetSteer(nil)

	s := &codexTurn{t: t, c: c, kinds: map[string]string{}, changes: map[string]codexChanges{}}
	interrupted := false
	for {
		select {
		case <-ctx.Done():
			if !interrupted {
				interrupted = true
				ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				c.call(ictx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID})
				cancel()
				go func() { // don't wait forever for Codex to confirm
					time.Sleep(15 * time.Second)
					c.mu.Lock()
					if c.threads[threadID] == ch {
						delete(c.threads, threadID)
						close(ch)
					}
					c.mu.Unlock()
				}()
			}
			ctx = context.Background()
		case m, ok := <-ch:
			if !ok {
				if interrupted {
					return nil
				}
				return errors.New("Codex stopped in the middle of the turn")
			}
			if done, err := s.handle(ctx, m); done {
				return err
			}
		}
	}
}

type codexChanges struct {
	paths []string
	diff  string
}

type codexTurn struct {
	t       *Turn
	c       *Codex
	kinds   map[string]string // item id -> step kind decided at approval
	changes map[string]codexChanges
}

type codexItem struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	Text             string          `json:"text"`
	Command          string          `json:"command"`
	AggregatedOutput *string         `json:"aggregatedOutput"`
	ExitCode         *int            `json:"exitCode"`
	Status           string          `json:"status"`
	Changes          []codexFile     `json:"changes"`
	Query            string          `json:"query"`
	Server           string          `json:"server"`
	Tool             string          `json:"tool"`
	Arguments        json.RawMessage `json:"arguments"`
	Error            json.RawMessage `json:"error"`
}

type codexFile struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

func (s *codexTurn) handle(ctx context.Context, m rpcMsg) (bool, error) {
	t := s.t
	switch m.Method {
	case "item/agentMessage/delta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		json.Unmarshal(m.Params, &p)
		t.Emit(Event{Type: "text_delta", ID: p.ItemID, Text: p.Delta})
	case "item/commandExecution/outputDelta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		json.Unmarshal(m.Params, &p)
		t.Emit(Event{Type: "step_delta", ID: p.ItemID, Output: p.Delta})
	case "item/started", "item/completed":
		var p struct {
			Item codexItem `json:"item"`
		}
		json.Unmarshal(m.Params, &p)
		s.item(p.Item, m.Method == "item/completed")
	case "item/commandExecution/requestApproval":
		var p struct {
			ItemID  string `json:"itemId"`
			Command string `json:"command"`
			Reason  string `json:"reason"`
		}
		json.Unmarshal(m.Params, &p)
		go func() {
			d, kind := decideCommand(ctx, t, "a-"+p.ItemID, p.Command, p.Reason)
			s.c.mu.Lock()
			s.kinds[p.ItemID] = kind
			s.c.mu.Unlock()
			s.c.reply(m.ID, map[string]any{"decision": codexDecision(d)})
		}()
	case "item/fileChange/requestApproval":
		var p struct {
			ItemID string `json:"itemId"`
		}
		json.Unmarshal(m.Params, &p)
		s.c.mu.Lock()
		ch := s.changes[p.ItemID]
		s.c.mu.Unlock()
		go func() {
			d := decideEdits(ctx, t, "a-"+p.ItemID, ch.paths, ch.diff)
			s.c.reply(m.ID, map[string]any{"decision": codexDecision(d)})
		}()
	case "item/tool/requestUserInput":
		var p struct {
			ItemID    string `json:"itemId"`
			Questions []struct {
				ID       string `json:"id"`
				Header   string `json:"header"`
				Question string `json:"question"`
				Options  []struct {
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"questions"`
		}
		json.Unmarshal(m.Params, &p)
		ev := Event{Type: "question", ID: "q-" + p.ItemID}
		for _, q := range p.Questions {
			qq := Question{ID: q.ID, Header: q.Header, Question: q.Question}
			for _, o := range q.Options {
				qq.Options = append(qq.Options, Option{Label: o.Label, Description: o.Description})
			}
			ev.Questions = append(ev.Questions, qq)
		}
		go func() {
			d := t.Ask(ctx, ev)
			answers := map[string]any{}
			for i, q := range ev.Questions {
				var a []string
				if i < len(d.Answers) {
					a = d.Answers[i]
				}
				if a == nil {
					a = []string{}
				}
				answers[q.ID] = map[string]any{"answers": a}
			}
			s.c.reply(m.ID, map[string]any{"answers": answers})
		}()
	case "mcpServer/elicitation/request", "item/permissions/requestApproval", "item/tool/call":
		s.c.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "not supported by Homie"}})
	case "applyPatchApproval", "execCommandApproval":
		s.c.reply(m.ID, map[string]any{"decision": "denied"})
	case "error":
		var p struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			WillRetry bool `json:"willRetry"`
		}
		json.Unmarshal(m.Params, &p)
		if !p.WillRetry {
			t.Emit(Event{Type: "error", Text: p.Error.Message})
		}
	case "turn/completed":
		var p struct {
			Turn struct {
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"turn"`
		}
		json.Unmarshal(m.Params, &p)
		if p.Turn.Status == "failed" {
			msg := "Codex couldn't finish"
			if p.Turn.Error != nil && p.Turn.Error.Message != "" {
				msg = p.Turn.Error.Message
			}
			return true, errors.New(msg)
		}
		return true, nil
	default:
		if len(m.ID) > 0 { // an unknown request: say no rather than hang
			s.c.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "not supported by Homie"}})
		}
	}
	return false, nil
}

func (s *codexTurn) item(it codexItem, done bool) {
	t := s.t
	status := "running"
	if done {
		status = "done"
		if it.Status == "failed" {
			status = "failed"
		} else if it.Status == "declined" {
			status = "declined"
		}
	}
	switch it.Type {
	case "agentMessage":
		if done {
			t.Emit(Event{Type: "text", ID: it.ID, Text: it.Text})
		}
	case "commandExecution":
		s.c.mu.Lock()
		kind := s.kinds[it.ID]
		s.c.mu.Unlock()
		if kind == "" {
			kind = "read"
			if v, why := t.Policy.Command(it.Command); v != Allow {
				kind = "change"
			} else if why == NoteWrite {
				kind = "note"
			}
		}
		ev := Event{Type: "step", ID: it.ID, Kind: kind, Title: displayCommand(it.Command), Status: status}
		if done {
			if it.AggregatedOutput != nil {
				ev.Output = clip(*it.AggregatedOutput, 32000)
			}
			ev.Exit = it.ExitCode
			if it.ExitCode != nil && *it.ExitCode != 0 && status == "done" {
				ev.Status = "failed"
			}
		}
		t.Emit(ev)
	case "fileChange":
		var paths []string
		var diff strings.Builder
		for _, f := range it.Changes {
			paths = append(paths, f.Path)
			diff.WriteString(f.Diff)
		}
		s.c.mu.Lock()
		s.changes[it.ID] = codexChanges{paths: paths, diff: diff.String()}
		s.c.mu.Unlock()
		t.Emit(Event{Type: "step", ID: it.ID, Kind: "edit", Title: strings.Join(paths, ", "), Output: clip(diff.String(), 32000), Status: status})
	case "webSearch":
		t.Emit(Event{Type: "step", ID: it.ID, Kind: "web", Title: "search: " + it.Query, Status: status})
	case "mcpToolCall":
		ev := Event{Type: "step", ID: it.ID, Kind: "tool", Title: it.Server + ": " + it.Tool, Status: status}
		if len(it.Arguments) > 0 && string(it.Arguments) != "null" {
			ev.Title += " " + clip(string(it.Arguments), 200)
		}
		t.Emit(ev)
	}
}

func codexDecision(d Decision) string {
	switch d.Action {
	case "approve", "always": // Homie must recheck the current permission mode every time.
		return "accept"
	}
	return "decline"
}

// displayCommand shows the command Codex ran without the shell wrapper.
func displayCommand(cmd string) string {
	return unwrapShell(strings.TrimSpace(cmd))
}

// logWriter logs a program's stderr and keeps its last line, which is
// usually why it stopped.
type logWriter struct {
	prefix string
	mu     sync.Mutex
	last   string
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func (w *logWriter) Write(b []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		line = strings.TrimSpace(ansiRe.ReplaceAllString(line, ""))
		if line != "" {
			log.Print(w.prefix + line)
			w.mu.Lock()
			w.last = line
			w.mu.Unlock()
		}
	}
	return len(b), nil
}

// Last is the last line written, cut to a readable length.
func (w *logWriter) Last() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.last) > 300 {
		return w.last[:300] + "…"
	}
	return w.last
}
