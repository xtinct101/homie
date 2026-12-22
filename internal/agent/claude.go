package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"homie/internal/store"
)

// Claude drives Claude Code headless (`claude -p` with stream-json in and
// out). Each turn is one process that resumes the conversation's session;
// permission prompts and AskUserQuestion come back over stdio.
type Claude struct {
	Bin   string
	Cwd   string
	Token func() string // long-lived token from `claude setup-token`
	Model string

	mu      sync.Mutex
	login   *Login
	loginIn io.WriteCloser
	loginP  *exec.Cmd
	// loginFail says why Claude refused the pasted code, if it did.
	loginFail       string
	models          []Model
	modelsAt        time.Time
	modelGeneration uint64
	statusMu        sync.Mutex
	status          Status
	checked         time.Time
	// SaveToken stores a token captured from the sign-in flow.
	SaveToken func(tok string) error
}

func NewClaude(bin, cwd string, token func() string) *Claude {
	if bin == "" {
		bin = "claude"
	}
	return &Claude{Bin: bin, Cwd: cwd, Token: token}
}

func (c *Claude) Name() string { return "claude" }

func (c *Claude) env() []string {
	env := os.Environ()
	if c.Token != nil {
		if tok := c.Token(); tok != "" {
			env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+tok)
		}
	}
	return append(env, "CLAUDE_CODE_ENTRYPOINT=homie")
}

// Models asks Claude Code which models this account can use (cached for 10
// minutes): it starts a headless session, reads the answer to initialize and
// stops it, without sending a message.
func (c *Claude) Models(ctx context.Context) ([]Model, error) {
	c.mu.Lock()
	if c.models != nil && time.Since(c.modelsAt) < 10*time.Minute {
		m := c.models
		c.mu.Unlock()
		return m, nil
	}
	generation := c.modelGeneration
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	cmd.Dir = c.Cwd
	cmd.Env = c.env()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("can't start Claude Code: %w", err)
	}
	defer func() {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
	}()
	io.WriteString(in, `{"type":"control_request","request_id":"models","request":{"subtype":"initialize","hooks":null}}`+"\n")
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var msg struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string `json:"request_id"`
				Response  struct {
					Models []struct {
						Value       string   `json:"value"`
						DisplayName string   `json:"displayName"`
						Description string   `json:"description"`
						Efforts     []string `json:"supportedEffortLevels"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Type != "control_response" || msg.Response.RequestID != "models" {
			continue
		}
		var list []Model
		for _, m := range msg.Response.Response.Models {
			list = append(list, Model{ID: m.Value, Name: m.DisplayName, Description: m.Description, Efforts: m.Efforts, Default: m.Value == "default"})
		}
		c.mu.Lock()
		if generation != c.modelGeneration {
			c.mu.Unlock()
			return nil, errors.New("Claude account changed while loading models. Refresh the model list")
		}
		c.models, c.modelsAt = list, time.Now()
		c.mu.Unlock()
		return list, nil
	}
	return nil, errors.New("Claude Code didn't list its models")
}

func (c *Claude) Status(ctx context.Context) Status {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	st := Status{Name: "claude", Label: "Claude"}
	if _, err := exec.LookPath(c.Bin); err != nil {
		st.Error = "Claude Code is not installed"
		return st
	}
	st.Installed = true
	c.mu.Lock()
	if time.Since(c.checked) < 30*time.Second {
		st = c.status
		st.Login = c.login
		c.mu.Unlock()
		return st
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Bin, "auth", "status", "--json")
	cmd.Env = c.env()
	cmd.Dir = c.Cwd
	out, err := cmd.Output()
	var r struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
		SubType    string `json:"subscriptionType"`
	}
	if err == nil || len(out) > 0 {
		json.Unmarshal(out, &r)
	}
	st.SignedIn = r.LoggedIn
	if r.LoggedIn {
		st.Account = strings.TrimSpace(r.Email + " " + planLabel(r.SubType))
		if st.Account == "" {
			st.Account = r.AuthMethod
		}
	}
	c.mu.Lock()
	if st.SignedIn != c.status.SignedIn || st.Account != c.status.Account {
		c.models = nil
		c.modelGeneration++
	}
	c.status, c.checked = st, time.Now()
	if st.SignedIn {
		c.login = nil
	}
	st.Login = c.login
	c.mu.Unlock()
	return st
}

var (
	claudeURL   = regexp.MustCompile(`https://claude\.(ai|com)/[^\s\x07\x1b"'<>]*oauth/authorize\?[^\s\x07\x1b"'<>]+`)
	claudeToken = regexp.MustCompile(`sk-ant-oat[0-9]{2}-[A-Za-z0-9_\-]{20,}`)
	ansi        = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\r`)
)

// Login runs `claude setup-token` in a terminal (through `script`), shows its
// sign-in link, and waits for you to paste the code back with LoginCode.
func (c *Claude) Login(ctx context.Context) (*Login, error) {
	c.mu.Lock()
	if c.loginP != nil && c.loginP.Process != nil {
		c.loginP.Process.Kill()
	}
	c.mu.Unlock()
	cmd := exec.Command("script", "-qfec", c.Bin+" setup-token", "/dev/null")
	cmd.Dir = c.Cwd
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLUMNS=500", "LINES=50")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("can't start claude setup-token: %w", err)
	}
	urlCh := make(chan string, 1)
	go func() {
		var buf strings.Builder
		r := bufio.NewReader(out)
		chunk := make([]byte, 4096)
		sent := false
		for {
			n, err := r.Read(chunk)
			buf.Write(chunk[:n])
			raw := buf.String()
			if !sent {
				if u := claudeURL.FindString(raw); u != "" {
					urlCh <- u
					sent = true
				}
			}
			if tok := claudeToken.FindString(strings.Join(strings.Fields(ansi.ReplaceAllString(raw, "")), "")); tok != "" && sent {
				// The token is printed once the code is accepted.
				if c.SaveToken != nil {
					c.SaveToken(tok)
				}
				c.Forget()
				cmd.Process.Kill()
				return
			}
			if strings.Contains(ansi.ReplaceAllString(raw, ""), "OAuth error") {
				c.mu.Lock()
				c.loginFail = "Claude didn't accept that code. It may be incomplete, expired or from an earlier sign-in. Press Sign in with Claude again for a fresh link."
				c.loginIn, c.loginP = nil, nil
				c.mu.Unlock()
				cmd.Process.Kill()
				return
			}
			if err != nil {
				c.mu.Lock()
				if c.login != nil && c.login.Error == "" {
					c.login.Error = "Sign-in ended without a token. Try again, or paste a token from `claude setup-token`."
				}
				c.mu.Unlock()
				return
			}
		}
	}()
	go cmd.Wait()
	select {
	case u := <-urlCh:
		l := &Login{URL: u, Paste: true, Started: now()}
		c.mu.Lock()
		c.login, c.loginIn, c.loginP = l, in, cmd
		c.mu.Unlock()
		return l, nil
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		return nil, errors.New("claude setup-token didn't show a sign-in link")
	case <-ctx.Done():
		cmd.Process.Kill()
		return nil, ctx.Err()
	}
}

// LoginCode pastes the code from the sign-in page into setup-token.
func (c *Claude) LoginCode(code string) error {
	c.mu.Lock()
	in := c.loginIn
	c.mu.Unlock()
	if in == nil {
		return errors.New("start the Claude sign-in first")
	}
	c.mu.Lock()
	c.loginFail = ""
	c.mu.Unlock()
	// The sign-in screen treats one burst as a paste and swallows a trailing
	// Enter, so type the code, pause, then press Enter.
	if _, err := io.WriteString(in, strings.TrimSpace(code)); err != nil {
		return err
	}
	time.Sleep(700 * time.Millisecond)
	_, err := io.WriteString(in, "\r")
	return err
}

// LoginFailed says why the last pasted code was refused, or "".
func (c *Claude) LoginFailed() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginFail
}

// Forget clears the cached status after the token changed.
func (c *Claude) Forget() {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	c.mu.Lock()
	c.checked = time.Time{}
	c.login = nil
	c.models = nil
	c.modelGeneration++
	c.mu.Unlock()
}

// Run sends one message to the conversation's Claude Code session.
func (c *Claude) Run(ctx context.Context, t *Turn) error {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool", "stdio"}
	if m := t.Conv.Model; m != "" && m != "default" {
		args = append(args, "--model", m)
	} else if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	if t.Conv.Effort != "" {
		args = append(args, "--effort", t.Conv.Effort)
	}
	sid := t.Conv.SessionID
	if sid == "" {
		sid = store.UUID()
		t.Save(func(cv *store.Conv) { cv.SessionID = sid })
	}
	if t.Conv.SessionLive {
		args = append(args, "--resume", sid)
	} else {
		args = append(args, "--session-id", sid)
	}
	cmd := exec.Command(c.Bin, args...)
	cmd.Dir = c.Cwd
	cmd.Env = c.env()
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitWriter{w: &stderr, n: 8000}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("can't start Claude Code: %w", err)
	}
	var wmu sync.Mutex
	inClosed := false
	results, expected := 0, 1 // one result per user message
	send := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		if !inClosed {
			in.Write(append(b, '\n'))
		}
		wmu.Unlock()
	}
	closeIn := func() {
		wmu.Lock()
		if !inClosed {
			inClosed = true
			in.Close()
		}
		wmu.Unlock()
	}
	// Messages you send mid-turn go in as more user messages; Claude Code
	// reads them while it works and answers each with a result.
	t.SetSteer(func(msg Message) error {
		b, _ := json.Marshal(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil,
			"message": map[string]any{"role": "user", "content": msg.claudeContent(false)}})
		wmu.Lock()
		defer wmu.Unlock()
		if inClosed {
			return ErrNoSteer
		}
		if _, err := in.Write(append(b, '\n')); err != nil {
			return err
		}
		expected++
		return nil
	})
	defer t.SetSteer(nil)
	send(map[string]any{"type": "control_request", "request_id": "init", "request": map[string]any{"subtype": "initialize", "hooks": nil}})
	send(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": t.claudeContent(true)}})

	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			send(map[string]any{"type": "control_request", "request_id": "stop", "request": map[string]any{"subtype": "interrupt"}})
			select {
			case <-stopped:
			case <-time.After(10 * time.Second):
				cmd.Process.Kill()
			}
		case <-stopped:
		}
	}()

	s := &claudeTurn{t: t, tools: map[string]string{}}
	var result error
	gotResult := false
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m claudeMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m.Type {
		case "system":
			if m.Subtype == "init" && !t.Conv.SessionLive {
				t.Save(func(cv *store.Conv) { cv.SessionLive = true })
				t.Conv.SessionLive = true
			}
		case "stream_event":
			s.stream(m.Event)
		case "assistant":
			s.assistant(m.Message)
		case "user":
			s.toolResults(m.Message)
		case "control_request":
			go func(m claudeMsg) {
				resp := s.permission(ctx, m.Request)
				send(map[string]any{"type": "control_response", "response": map[string]any{
					"subtype": "success", "request_id": m.RequestID, "response": resp}})
			}(m)
		case "result":
			gotResult = true
			if m.IsError && ctx.Err() == nil {
				msg := m.Result
				if msg == "" && len(m.Errors) > 0 {
					msg = strings.Join(m.Errors, "; ")
				}
				if msg == "" {
					msg = "Claude Code stopped with an error"
				}
				result = errors.New(msg)
			}
			wmu.Lock()
			results++
			if (results >= expected || ctx.Err() != nil) && !inClosed {
				inClosed = true
				in.Close()
			}
			wmu.Unlock()
		}
	}
	close(stopped)
	closeIn()
	werr := cmd.Wait()
	if !gotResult && ctx.Err() == nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" && werr != nil {
			msg = werr.Error()
		}
		if strings.Contains(msg, "No conversation found") {
			t.Save(func(cv *store.Conv) { cv.SessionLive = false })
		}
		if strings.Contains(strings.ToLower(msg), "login") || strings.Contains(msg, "auth") {
			msg += " (sign in to Claude in Settings)"
		}
		return errors.New("Claude Code stopped: " + clip(msg, 2000))
	}
	return result
}

type claudeMsg struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	Event     json.RawMessage `json:"event"`
	Message   json.RawMessage `json:"message"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Result    string          `json:"result"`
	IsError   bool            `json:"is_error"`
	Errors    []string        `json:"errors"`
}

type claudeTurn struct {
	t     *Turn
	msgID string
	mu    sync.Mutex
	tools map[string]string // tool_use id -> step kind
}

func (s *claudeTurn) stream(raw json.RawMessage) {
	var e struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	}
	json.Unmarshal(raw, &e)
	switch e.Type {
	case "message_start":
		s.msgID = e.Message.ID
	case "content_block_delta":
		if e.Delta.Type == "text_delta" {
			s.t.Emit(Event{Type: "text_delta", ID: fmt.Sprintf("%s:%d", s.msgID, e.Index), Text: e.Delta.Text})
		}
	}
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (s *claudeTurn) assistant(raw json.RawMessage) {
	var m struct {
		ID      string        `json:"id"`
		Content []claudeBlock `json:"content"`
	}
	json.Unmarshal(raw, &m)
	for i, b := range m.Content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				s.t.Emit(Event{Type: "text", ID: fmt.Sprintf("%s:%d", m.ID, i), Text: b.Text})
			}
		case "tool_use":
			if b.Name == "AskUserQuestion" {
				continue
			}
			kind, title := s.describe(b.Name, b.Input)
			s.mu.Lock()
			if k, ok := s.tools[b.ID]; ok && k != "" {
				kind = k
			}
			s.tools[b.ID] = kind
			s.mu.Unlock()
			s.t.Emit(Event{Type: "step", ID: b.ID, Kind: kind, Title: title, Status: "running"})
		}
	}
}

func (s *claudeTurn) toolResults(raw json.RawMessage) {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	json.Unmarshal(raw, &m)
	var blocks []claudeBlock
	if json.Unmarshal(m.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		s.mu.Lock()
		kind, ok := s.tools[b.ToolUseID]
		s.mu.Unlock()
		if !ok {
			continue // AskUserQuestion and friends
		}
		status := "done"
		if b.IsError {
			status = "failed"
		}
		s.t.Emit(Event{Type: "step", ID: b.ToolUseID, Kind: kind, Status: status, Output: clip(contentText(b.Content), 32000)})
	}
}

func contentText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// describe returns the step kind and title for a Claude Code tool call.
func (s *claudeTurn) describe(name string, input json.RawMessage) (string, string) {
	var in map[string]any
	json.Unmarshal(input, &in)
	str := func(k string) string { v, _ := in[k].(string); return v }
	switch name {
	case "Bash":
		kind := "read"
		if v, why := s.t.Policy.Command(str("command")); v != Allow {
			kind = "change"
		} else if why == NoteWrite {
			kind = "note"
		}
		return kind, str("command")
	case "Read":
		return "read", "read " + str("file_path")
	case "Glob":
		return "read", "find " + str("pattern")
	case "Grep":
		return "read", "search " + str("pattern")
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return "edit", str("file_path")
	case "WebSearch":
		return "web", "search: " + str("query")
	case "WebFetch":
		return "web", "open " + str("url")
	case "TodoWrite", "Skill", "Task", "Agent":
		return "read", strings.ToLower(name) + " " + clip(str("skill")+str("description"), 120)
	}
	return "tool", name + " " + clip(string(input), 200)
}

// permission answers Claude Code's can_use_tool request.
func (s *claudeTurn) permission(ctx context.Context, raw json.RawMessage) map[string]any {
	var r struct {
		Subtype   string          `json:"subtype"`
		ToolName  string          `json:"tool_name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Reason    string          `json:"decision_reason"`
	}
	json.Unmarshal(raw, &r)
	if r.Subtype != "can_use_tool" {
		return map[string]any{}
	}
	var input map[string]any
	json.Unmarshal(r.Input, &input)
	if input == nil {
		input = map[string]any{}
	}
	allow := func() map[string]any { return map[string]any{"behavior": "allow", "updatedInput": input} }
	deny := func(msg string) map[string]any {
		if msg == "" {
			msg = "The user said no. Don't try another way to do the same thing; ask what they want instead."
		}
		return map[string]any{"behavior": "deny", "message": msg}
	}
	id := r.ToolUseID
	if id == "" {
		id = store.RandomHex(6)
	}
	str := func(k string) string { v, _ := input[k].(string); return v }
	switch r.ToolName {
	case "AskUserQuestion":
		return s.question(ctx, id, input)
	case "Read":
		if why := s.t.Policy.OwnFile(str("file_path")); why != "" {
			return deny("Homie refused this: " + why)
		}
		// Reading a secret file asks, like cat on one does.
		if why := SecretFile(str("file_path")); why != "" {
			ev := Event{Type: "approval", ID: "a-" + id, Kind: "command", Title: "Read " + str("file_path"), Secret: why}
			if d := s.t.Ask(ctx, ev); d.Action == "approve" || d.Action == "always" {
				return allow()
			}
			return deny("")
		}
		return allow()
	case "Grep":
		own, secret := s.t.Policy.GrepSecret(str("path"), str("glob"), str("pattern"))
		if own != "" {
			return deny("Homie refused this: " + own)
		}
		if secret != "" {
			ev := Event{Type: "approval", ID: "a-" + id, Kind: "command", Title: "Search " + str("path") + " for " + str("pattern"), Secret: secret}
			if d := s.t.Ask(ctx, ev); d.Action != "approve" && d.Action != "always" {
				return deny("")
			}
		}
		return allow()
	case "Glob", "LS", "WebSearch", "WebFetch", "TodoWrite", "Skill", "Task", "Agent", "ExitPlanMode":
		return allow()
	case "Bash":
		d, kind := decideCommand(ctx, s.t, "a-"+id, str("command"), str("description"))
		s.mu.Lock()
		s.tools[id] = kind
		s.mu.Unlock()
		if d.Action == "approve" || d.Action == "always" {
			return allow()
		}
		if v, why := s.t.Policy.Command(str("command")); v == Forbid {
			return deny("Homie refused this: " + why)
		}
		return deny("")
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		diff := str("new_string")
		if diff == "" {
			diff = str("content")
		}
		if old := str("old_string"); old != "" {
			diff = "- " + strings.ReplaceAll(old, "\n", "\n- ") + "\n+ " + strings.ReplaceAll(diff, "\n", "\n+ ")
		}
		d := decideEdits(ctx, s.t, "a-"+id, []string{str("file_path")}, diff)
		if d.Action == "approve" || d.Action == "always" {
			return allow()
		}
		if v, why := s.t.Policy.Edit(str("file_path")); v == Forbid {
			return deny("Homie refused this: " + why)
		}
		return deny("")
	}
	ev := Event{Type: "approval", ID: "a-" + id, Kind: "command", Title: r.ToolName + " " + clip(string(r.Input), 400)}
	if hit := s.t.Policy.ProtectedHit(string(r.Input)); hit != "" {
		ev.Protected = hit
	}
	d := s.t.Ask(ctx, ev)
	if d.Action == "approve" || d.Action == "always" {
		return allow()
	}
	return deny("")
}

func (s *claudeTurn) question(ctx context.Context, id string, input map[string]any) map[string]any {
	raw, _ := json.Marshal(input["questions"])
	var qs []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Multi    bool   `json:"multiSelect"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	}
	json.Unmarshal(raw, &qs)
	ev := Event{Type: "question", ID: "q-" + id}
	for i, q := range qs {
		qq := Question{ID: fmt.Sprint(i), Header: q.Header, Question: q.Question, Multi: q.Multi}
		for _, o := range q.Options {
			qq.Options = append(qq.Options, Option{Label: o.Label, Description: o.Description})
		}
		ev.Questions = append(ev.Questions, qq)
	}
	d := s.t.Ask(ctx, ev)
	if d.Action == "deny" {
		return map[string]any{"behavior": "deny", "message": "The user skipped the question. Ask in plain text if you still need the answer."}
	}
	answers := map[string]string{}
	for i, q := range qs {
		if i < len(d.Answers) {
			answers[q.Question] = strings.Join(d.Answers[i], ", ")
		}
	}
	input["answers"] = answers
	return map[string]any{"behavior": "allow", "updatedInput": input}
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(b []byte) (int, error) {
	if l.n > 0 {
		k := len(b)
		if k > l.n {
			k = l.n
		}
		l.w.Write(b[:k])
		l.n -= k
	}
	return len(b), nil
}
