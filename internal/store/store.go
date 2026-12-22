// Package store keeps Homie's own state as plain files in its data folder:
// config.json for settings and secrets, one JSON file plus one JSONL event
// log per conversation, and audit.jsonl for every action Homie ran.
package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config is Homie's settings. It is written with mode 0600 because it holds
// the password hash, the session key and the Claude token.
type Config struct {
	PasswordHash   string `json:"password_hash,omitempty"`
	SessionKey     string `json:"session_key,omitempty"`
	SetupCode      string `json:"setup_code,omitempty"`
	LearnDone      bool   `json:"learn_done,omitempty"`
	DefaultRuntime string `json:"default_runtime,omitempty"`
	// Notify is one URL: an ntfy topic URL, a Discord webhook or a Telegram
	// sendMessage URL with chat_id.
	Notify     string `json:"notify,omitempty"`
	DailyCheck string `json:"daily_check,omitempty"` // "08:00"; "off" turns it off
	// ClaudeToken is a long-lived token from `claude setup-token`.
	ClaudeToken string `json:"claude_token,omitempty"`
	// Dismissed alert keys, so a dismissed finding stays hidden.
	Dismissed map[string]time.Time `json:"dismissed,omitempty"`
	// LastCheck is the day (YYYY-MM-DD) the daily check last ran.
	LastCheck string `json:"last_check,omitempty"`
	// CheckFailed is set while the daily check can't start.
	CheckFailed *CheckFailure `json:"check_failed,omitempty"`
	// SignedOut are the checksums of session cookies that were signed out,
	// with the time (Unix seconds) each would have expired.
	SignedOut map[string]int64 `json:"signed_out,omitempty"`
	// Models are the chosen model and effort per use: "codex" and "claude"
	// for chats, "codex/deep" and "claude/deep" for studying the lab, the
	// daily check and writing skills. Missing ones use Homie's suggestion.
	Models map[string]ModelPref `json:"models,omitempty"`
	// DefaultMode is the mode new conversations start in ("ask" when empty).
	DefaultMode string `json:"default_mode,omitempty"`
}

// CheckFailure says why the daily check didn't start.
type CheckFailure struct {
	Day   string    `json:"day"` // the last day it was tried and reported
	Since time.Time `json:"since"`
	Error string    `json:"error"`
}

// ModelPref is a model and how hard it thinks.
type ModelPref struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// Conv is one conversation's metadata. Its events live next to it.
type Conv struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Runtime string `json:"runtime"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// Mode is how much the agent may do on its own: "read", "ask" (the
	// default when empty), "auto" or "full".
	Mode     string    `json:"mode,omitempty"`
	Kind     string    `json:"kind,omitempty"` // "", "check" or "learn"
	About    string    `json:"about,omitempty"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	ThreadID string    `json:"thread_id,omitempty"` // Codex thread
	// SessionID is the Claude Code session; SessionLive is set once Claude
	// has created it, so later turns resume it instead of starting it.
	SessionID   string    `json:"session_id,omitempty"`
	SessionLive bool      `json:"session_live,omitempty"`
	Seq         int64     `json:"seq"`
	Running     bool      `json:"running,omitempty"`
	Waiting     bool      `json:"waiting,omitempty"` // an approval or question is open
	Findings    []Finding `json:"findings,omitempty"`
	Checked     bool      `json:"checked,omitempty"` // a check whose result was read
}

// Finding is one item a lab check reported.
type Finding struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"`  // Disk, Restarts, Backups, Updates...
	Level  string `json:"level"` // warning or critical
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Where  string `json:"where,omitempty"`
}

// Audit is one action Homie ran on the lab.
type Audit struct {
	Time    time.Time `json:"time"`
	Who     string    `json:"who"` // "you" (a button) or a conversation id
	Target  string    `json:"target"`
	Command string    `json:"command"`
	Exit    int       `json:"exit"`
	Note    string    `json:"note,omitempty"`
}

type Store struct {
	dir  string
	mu   sync.Mutex
	cfg  Config
	cmu  sync.Mutex
	conv map[string]*Conv
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, conv: map[string]*Conv{}}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.cfg); err != nil {
			return nil, fmt.Errorf("config.json: %w", err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	changed := false
	if s.cfg.SessionKey == "" {
		s.cfg.SessionKey = RandomHex(32)
		changed = true
	}
	if s.cfg.PasswordHash == "" && s.cfg.SetupCode == "" {
		s.cfg.SetupCode = SetupCode()
		changed = true
	}
	if s.cfg.DefaultRuntime == "" {
		s.cfg.DefaultRuntime = "codex"
		changed = true
	}
	if changed {
		if err := s.saveConfig(); err != nil {
			return nil, err
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "conversations", "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var c Conv
		if json.Unmarshal(b, &c) == nil && c.ID != "" {
			// A turn can't still be running after a restart: close it in
			// the log too, so the chat doesn't keep showing it as working.
			if c.Running {
				c.Seq++
				s.Append(c.ID, map[string]any{"seq": c.Seq, "t": time.Now().UnixMilli(), "type": "turn", "status": "stopped",
					"text": "Homie restarted while this was running. Send a message to carry on."})
				c.Running, c.Waiting = false, false
				s.conv[c.ID] = &c
				s.saveConv(&c)
				continue
			}
			c.Waiting = false
			s.conv[c.ID] = &c
		}
	}
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

// Config returns a copy of the settings.
func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.Models = maps.Clone(s.cfg.Models)
	c.SignedOut = maps.Clone(s.cfg.SignedOut)
	c.Dismissed = map[string]time.Time{}
	for k, v := range s.cfg.Dismissed {
		c.Dismissed[k] = v
	}
	return c
}

// UpdateConfig changes the settings under the lock and saves them.
func (s *Store) UpdateConfig(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	return s.saveConfig()
}

func (s *Store) saveConfig() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.dir, "config.json"), b, 0o600)
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- conversations

func (s *Store) NewConv(title, runtime, kind, about string) (*Conv, error) {
	now := time.Now()
	c := &Conv{ID: newID(now), Title: title, Runtime: runtime, Kind: kind, About: about, Created: now, Updated: now}
	s.cmu.Lock()
	s.conv[c.ID] = c
	cp := *c
	defer s.cmu.Unlock()
	return &cp, s.saveConv(&cp)
}

// Conv returns a copy of a conversation's metadata, or nil.
func (s *Store) Conv(id string) *Conv {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	c := s.conv[id]
	if c == nil {
		return nil
	}
	cp := *c
	cp.Findings = append([]Finding(nil), c.Findings...)
	return &cp
}

// Convs lists conversations, newest first.
func (s *Store) Convs() []Conv {
	s.cmu.Lock()
	out := make([]Conv, 0, len(s.conv))
	for _, c := range s.conv {
		out = append(out, *c)
	}
	s.cmu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

// The caller holds cmu until the atomic rename completes, or owns the unopened store.
func (s *Store) saveConv(c *Conv) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(s.convPath(c.ID, ".json"), b, 0o600)
}

// EditConv changes a conversation under the lock and saves it.
func (s *Store) EditConv(id string, fn func(*Conv)) (*Conv, error) {
	s.cmu.Lock()
	c := s.conv[id]
	if c == nil {
		s.cmu.Unlock()
		return nil, os.ErrNotExist
	}
	fn(c)
	cp := *c
	defer s.cmu.Unlock()
	return &cp, s.saveConv(&cp)
}

func (s *Store) DeleteConv(id string) error {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	if s.conv[id] == nil {
		return os.ErrNotExist
	}
	if err := os.RemoveAll(s.convPath(id, ".images")); err != nil {
		return err
	}
	for _, ext := range []string{".jsonl", ".json"} {
		if err := os.Remove(s.convPath(id, ext)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	delete(s.conv, id)
	return nil
}

func (s *Store) convPath(id, ext string) string {
	return filepath.Join(s.dir, "conversations", filepath.Base(id)+ext)
}

// Append adds one event (any JSON object with a "seq" set by the caller) to
// a conversation's log.
func (s *Store) Append(id string, ev any) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.convPath(id, ".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Events returns a conversation's stored events as raw JSON lines.
func (s *Store) Events(id string) ([]json.RawMessage, error) {
	f, err := os.Open(s.convPath(id, ".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []json.RawMessage
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		if len(line) > 0 {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

// ---------------------------------------------------------------- audit

func (s *Store) Audit(a Audit) {
	if a.Time.IsZero() {
		a.Time = time.Now()
	}
	b, _ := json.Marshal(a)
	f, err := os.OpenFile(filepath.Join(s.dir, "audit.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}

// AuditLog returns the newest n audit entries, newest first.
func (s *Store) AuditLog(n int) []Audit {
	b, err := os.ReadFile(filepath.Join(s.dir, "audit.jsonl"))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var out []Audit
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		var a Audit
		if json.Unmarshal([]byte(lines[i]), &a) == nil {
			out = append(out, a)
		}
	}
	return out
}

// ---------------------------------------------------------------- ids

func RandomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// SetupCode is a short code for the first-run link, like K7QM-29XD.
func SetupCode() string {
	const abc = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	rand.Read(b)
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, abc[int(v)%len(abc)])
	}
	return string(out)
}

func newID(t time.Time) string {
	return t.UTC().Format("20060102-150405") + "-" + RandomHex(3)
}

// UUID returns a random version 4 UUID.
func UUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
