package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"homie/internal/notify"
	"homie/internal/release"
	"homie/internal/store"
)

func (s *Server) releaseLoop(ctx context.Context) {
	if s.Releases == nil {
		return
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			last := s.Releases.Status().Checked
			age := time.Since(time.UnixMilli(last))
			if s.Store.Config().PasswordHash != "" && (age < 0 || age >= 6*time.Hour) {
				if _, err := s.checkRelease(ctx, nil); err != nil && ctx.Err() == nil {
					log.Printf("Homie release check: %v", err)
				}
			}
			timer.Reset(time.Minute)
		}
	}
}

func (s *Server) checkRelease(ctx context.Context, token *string) (release.Status, error) {
	var send func(release.Status) error
	if dest := s.Store.Config().Notify; dest != "" {
		send = func(st release.Status) error {
			body := "Installed " + st.Installed + ". Review the release in Settings → Updates."
			if st.Development {
				body = "You're running a development build. Compare the stable release in Settings → Updates."
			}
			link := st.URL
			if s.BaseURL != "" {
				link = strings.TrimRight(s.BaseURL, "/") + "/#settings/updates"
			}
			return notify.Send(ctx, dest, notify.Message{Title: "Homie " + st.Latest + " available", Body: body, Link: link, Priority: 2})
		}
	}
	return s.Releases.Check(ctx, token, send)
}

func (s *Server) homieRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Releases == nil {
		jsonErr(w, 503, errors.New("release checks unavailable"))
		return
	}
	if r.Method == http.MethodGet {
		s.releaseStatus(w, s.Releases.Status())
		return
	}
	var in struct {
		Token *string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	status, err := s.checkRelease(r.Context(), in.Token)
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	s.releaseStatus(w, status)
}

func (s *Server) releaseStatus(w http.ResponseWriter, status release.Status) {
	var job release.Job
	if s.Installer != nil {
		job = s.Installer.Last()
	}
	request := release.Request{Version: status.Latest, Digest: status.Digest}
	writeJSON(w, struct {
		release.Status
		Installable bool        `json:"installable"`
		Job         release.Job `json:"job"`
	}{status, s.Installer != nil && s.Installer.Enabled() && request.Matches(status) && !job.Active(), job})
}

// Keep new work from starting between the idle check and worker acknowledgement.
// After handoff the worker's state survives the web service restart.
func (s *Server) beginWork() bool {
	if !s.work.TryRLock() {
		return false
	}
	if s.Installer != nil && s.Installer.Last().Active() {
		s.work.RUnlock()
		return false
	}
	return true
}

func (s *Server) homieInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		release.Request
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if s.Releases == nil || s.Installer == nil || !s.Installer.Enabled() {
		jsonErr(w, 503, errors.New("In-app updates are unavailable. Use the manual update guide."))
		return
	}
	if !s.work.TryLock() {
		jsonErr(w, 409, errors.New("Another operation is running. Wait for it to finish and retry."))
		return
	}
	defer s.work.Unlock()
	if !in.Confirm || !in.Request.Matches(s.Releases.Status()) {
		jsonErr(w, 409, errors.New("Check for updates and confirm the exact release again."))
		return
	}
	if s.Installer.Last().Active() || (s.Agents != nil && s.Agents.Busy()) || (s.Lab != nil && s.Lab.ScanStatus().Running) {
		jsonErr(w, 409, errors.New("Wait for active chats, approvals, scans and updates to finish."))
		return
	}
	job, err := s.Installer.Start(in.Request)
	if err != nil {
		log.Printf("update worker: %v", err)
		jsonErr(w, 503, errors.New("Could not confirm the updater started. Refresh the status before retrying."))
		return
	}
	s.Store.Audit(store.Audit{Who: "you", Target: "Homie", Command: "Install " + in.Version, Note: "Update requested"})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, job)
}
