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
			body := "Installed " + st.Installed + ". Review the release and manual update steps in Settings → Updates."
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
	if s.Releases == nil {
		jsonErr(w, 503, errors.New("release checks unavailable"))
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, s.Releases.Status())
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
	writeJSON(w, status)
}
