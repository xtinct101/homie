// Package web is Homie's web app: the API, sign-in, the live event stream
// for conversations, and the static page.
package web

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"homie/internal/agent"
	"homie/internal/labview"
	"homie/internal/monitor"
	"homie/internal/notify"
	"homie/internal/release"
	"homie/internal/store"
)

//go:embed static
var static embed.FS

type Server struct {
	work      sync.RWMutex
	Installer interface {
		Enabled() bool
		Last() release.Job
		Start(release.Request) (release.Job, error)
	}
	startScan func()
	Releases  *release.Checker
	Store     *store.Store
	Agents    *agent.Manager
	Codex     *agent.Codex
	Claude    *agent.Claude
	Lab       *labview.View
	Monitor   *monitor.Monitor
	planMu    sync.Mutex
	plans     map[string]confirmation
	Policy    *agent.Policy
	LabDir    string
	Version   string
	// BaseURL is how links in phone alerts reach this app.
	BaseURL string

	failMu sync.Mutex
	fails  map[string][]time.Time

	notifyMu    sync.Mutex
	notifyErr   string // why phone alerts don't arrive, or ""
	notifySince time.Time
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	files := http.FileServerFS(sub)
	mux.Handle("GET /static/", http.StripPrefix("/static/", files))
	index := func(w http.ResponseWriter, r *http.Request) {
		b, _ := fs.ReadFile(sub, "index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
	}
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /setup", index)

	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("POST /api/setup", s.setupPassword)

	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.authed(h)) }
	api("GET /api/state", s.state)
	api("GET /api/homie/release", s.homieRelease)
	api("POST /api/homie/release", s.homieRelease)
	api("POST /api/homie/install", s.homieInstall)
	api("POST /api/settings", s.saveSettings)
	api("POST /api/settings/test-notify", s.testNotify)
	api("POST /api/settings/password", s.changePassword)
	api("GET /api/runtimes", s.runtimes)
	api("POST /api/runtimes/{name}/refresh", s.runtimeRefresh)
	api("POST /api/runtimes/{name}/login", s.runtimeLogin)
	api("POST /api/runtimes/{name}/logout", s.runtimeLogout)
	api("POST /api/runtimes/claude/code", s.claudeCode)
	api("POST /api/runtimes/claude/token", s.claudeToken)
	api("GET /api/models", s.models)

	api("GET /api/conversations", s.listConvs)
	api("POST /api/conversations", s.newConv)
	api("GET /api/conversations/{id}", s.getConv)
	api("PATCH /api/conversations/{id}", s.patchConv)
	api("DELETE /api/conversations/{id}", s.deleteConv)
	api("POST /api/conversations/{id}/messages", s.sendMessage)
	api("POST /api/conversations/{id}/stop", s.stopConv)
	api("POST /api/conversations/{id}/decide", s.decide)
	api("GET /api/conversations/{id}/events", s.events)
	api("GET /api/conversations/{id}/images/{image}", s.chatImage)

	api("GET /api/lab", s.lab)
	api("POST /api/lab/plan", s.labPlan)
	api("POST /api/lab/run", s.labRun)
	api("GET /api/alerts", s.alerts)
	api("POST /api/updates", s.updateDecision)
	api("POST /api/updates/policy", s.saveUpdatePolicy)
	api("POST /api/updates/scan", s.scanUpdates)
	api("GET /api/updates/scan", s.scanUpdates)
	api("POST /api/alerts/dismiss", s.dismiss)
	api("GET /api/monitor", s.monitor)
	api("GET /api/audit", s.audit)

	api("GET /api/learn", s.learnState)
	api("POST /api/learn/start", s.learnStart)
	api("POST /api/learn/skill", s.learnSkill)
	api("POST /api/learn/standards", s.learnStandards)
	api("POST /api/learn/done", s.learnDone)
	api("POST /api/check/run", s.runCheckNow)

	return secure(mux)
}

func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		// JSON writes must come from our own page: a cross-site form can't
		// set this header.
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("X-Homie") != "1" {
			http.Error(w, "missing X-Homie header", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- passwords and sessions

const iterations = 600_000

func HashPassword(pw string) string {
	salt := store.RandomHex(16)
	key, _ := pbkdf2.Key(sha256.New, pw, []byte(salt), iterations, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, salt, hex.EncodeToString(key))
}

func CheckPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n < 1000 {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, []byte(parts[2]), n, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

const cookieName = "homie_session"

func (s *Server) sign(exp int64) string {
	cfg := s.Store.Config()
	m := hmac.New(sha256.New, []byte(cfg.SessionKey))
	// The password hash is part of the signature, so a new password signs
	// everyone out.
	fmt.Fprintf(m, "%d|%s", exp, cfg.PasswordHash)
	return fmt.Sprintf("%d.%s", exp, hex.EncodeToString(m.Sum(nil)))
}

func (s *Server) valid(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	expS, _, ok := strings.Cut(c.Value, ".")
	exp, err := strconv.ParseInt(expS, 10, 64)
	if !ok || err != nil || time.Now().Unix() > exp {
		return false
	}
	if !hmac.Equal([]byte(c.Value), []byte(s.sign(exp))) {
		return false
	}
	_, out := s.Store.Config().SignedOut[cookieSum(c.Value)]
	return !out
}

func cookieSum(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(30 * 24 * time.Hour).Unix()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.sign(exp), Path: "/", HttpOnly: true,
		Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, Expires: time.Unix(exp, 0)})
}

func (s *Server) authed(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.valid(r) {
			jsonErr(w, http.StatusUnauthorized, errors.New("sign in first"))
			return
		}
		if r.Method != http.MethodGet && r.Pattern != "POST /api/homie/install" {
			if !s.beginWork() {
				jsonErr(w, http.StatusConflict, errors.New("Homie is updating. Retry after it restarts."))
				return
			}
			defer s.work.RUnlock()
		}
		h(w, r)
	})
}

func (s *Server) throttled(r *http.Request) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if s.fails == nil {
		s.fails = map[string][]time.Time{}
	}
	var recent []time.Time
	for _, t := range s.fails[ip] {
		if time.Since(t) < 15*time.Minute {
			recent = append(recent, t)
		}
	}
	s.fails[ip] = recent
	return len(recent) >= 10
}

func (s *Server) failed(r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.failMu.Lock()
	if s.fails == nil {
		s.fails = map[string][]time.Time{}
	}
	s.fails[ip] = append(s.fails[ip], time.Now())
	s.failMu.Unlock()
	time.Sleep(time.Second)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	cfg := s.Store.Config()
	writeJSON(w, map[string]any{
		"authed":      s.valid(r),
		"needs_setup": cfg.PasswordHash == "",
		"learn_done":  cfg.LearnDone,
		"version":     s.Version,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	if s.throttled(r) {
		jsonErr(w, http.StatusTooManyRequests, errors.New("too many tries; wait 15 minutes"))
		return
	}
	cfg := s.Store.Config()
	if cfg.PasswordHash == "" || !CheckPassword(cfg.PasswordHash, in.Password) {
		s.failed(r)
		jsonErr(w, http.StatusUnauthorized, errors.New("wrong password"))
		return
	}
	s.setSession(w, r)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if s.valid(r) {
		// Forgetting the cookie isn't enough: a copy of it must stop working.
		c, _ := r.Cookie(cookieName)
		expS, _, _ := strings.Cut(c.Value, ".")
		exp, _ := strconv.ParseInt(expS, 10, 64)
		if err := s.Store.UpdateConfig(func(cfg *store.Config) {
			now := time.Now().Unix()
			out := map[string]int64{cookieSum(c.Value): exp}
			for k, v := range cfg.SignedOut {
				if v > now {
					out[k] = v
				}
			}
			cfg.SignedOut = out
		}); err != nil {
			jsonErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) setupPassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Password string }
	if !readJSON(w, r, &in) {
		return
	}
	if s.throttled(r) {
		jsonErr(w, http.StatusTooManyRequests, errors.New("too many tries; wait 15 minutes"))
		return
	}
	cfg := s.Store.Config()
	if cfg.PasswordHash != "" {
		jsonErr(w, http.StatusConflict, errors.New("Homie already has a password; sign in"))
		return
	}
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	if code == "" {
		jsonErr(w, http.StatusBadRequest, errors.New("enter the setup code the installer printed. Lost it? In Homie's container run: jq -r .setup_code /var/lib/homie/config.json"))
		return
	}
	if cfg.SetupCode == "" || subtle.ConstantTimeCompare([]byte(code), []byte(cfg.SetupCode)) != 1 {
		s.failed(r)
		jsonErr(w, http.StatusForbidden, errors.New("that setup code doesn't match; use the link the installer printed"))
		return
	}
	if len(in.Password) < 8 {
		jsonErr(w, http.StatusBadRequest, errors.New("use at least 8 characters"))
		return
	}
	hash := HashPassword(in.Password)
	s.Store.UpdateConfig(func(c *store.Config) { c.PasswordHash, c.SetupCode = hash, "" })
	s.setSession(w, r)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Old, New string }
	if !readJSON(w, r, &in) {
		return
	}
	if s.throttled(r) {
		jsonErr(w, http.StatusTooManyRequests, errors.New("too many tries; wait 15 minutes"))
		return
	}
	if !CheckPassword(s.Store.Config().PasswordHash, in.Old) {
		s.failed(r)
		jsonErr(w, http.StatusForbidden, errors.New("the current password is wrong"))
		return
	}
	if len(in.New) < 8 {
		jsonErr(w, http.StatusBadRequest, errors.New("use at least 8 characters"))
		return
	}
	hash := HashPassword(in.New)
	s.Store.UpdateConfig(func(c *store.Config) { c.PasswordHash = hash })
	s.setSession(w, r)
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		jsonErr(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return false
	}
	return true
}

// Notify sends a phone alert if a destination is set.
func (s *Server) Notify(title, body, link string, priority int) {
	dest := s.Store.Config().Notify
	if dest == "" {
		return
	}
	if link != "" && s.BaseURL != "" {
		link = strings.TrimRight(s.BaseURL, "/") + link
	}
	go s.deliver(dest, notify.Message{Title: title, Body: body, Link: link, Priority: priority})
}

// notifyWaits are the pauses between tries to deliver a phone alert.
var notifyWaits = []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute}

// deliver sends one alert, trying again when the service or the connection
// is down. The Alerts page says so when alerts keep failing.
func (s *Server) deliver(dest string, m notify.Message) {
	for try := 0; ; try++ {
		err := notify.Send(context.Background(), dest, m)
		if err != nil {
			log.Printf("notify: %v", err)
		}
		if s.Store.Config().Notify != dest {
			return // alerts go somewhere else now
		}
		if err == nil {
			s.notifyResult(nil)
			return
		}
		if notify.Permanent(err) || try >= len(notifyWaits) {
			s.notifyResult(err)
			return
		}
		time.Sleep(notifyWaits[try])
	}
}

// notifyResult records whether phone alerts arrive.
func (s *Server) notifyResult(err error) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if err == nil {
		s.notifyErr = ""
		return
	}
	if s.notifyErr == "" {
		s.notifySince = time.Now()
	}
	s.notifyErr = err.Error()
}
