// Package notify sends phone alerts to one destination, given as one URL:
// an ntfy topic (https://ntfy.sh/my-topic or just my-topic), a Discord
// webhook, or a Telegram sendMessage URL with chat_id.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Message struct {
	Title    string
	Body     string
	Link     string // full URL to open
	Priority int    // 1..5, ntfy style; 4 and up is urgent
}

// Kind names the destination type of a notify URL, or "" when it is empty.
func Kind(dest string) (string, error) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", nil
	}
	if !strings.Contains(dest, "://") {
		if strings.ContainsAny(dest, " /?#") {
			return "", errors.New("give an ntfy topic name, or a full ntfy, Discord or Telegram URL")
		}
		return "ntfy", nil
	}
	u, err := url.Parse(dest)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("not a valid http(s) URL")
	}
	switch {
	case strings.HasSuffix(u.Host, "discord.com") || strings.HasSuffix(u.Host, "discordapp.com"):
		return "discord", nil
	case u.Host == "api.telegram.org":
		if u.Query().Get("chat_id") == "" {
			return "", errors.New("add ?chat_id=<your chat id> to the Telegram URL")
		}
		return "telegram", nil
	}
	return "ntfy", nil
}

// StatusError is a refusal from the notification service.
type StatusError struct {
	Kind string
	Code int
	Text string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s answered HTTP %d: %s", e.Kind, e.Code, e.Text)
}

// Permanent says whether sending the same message again can't help, such as
// after a wrong token or a deleted webhook.
func Permanent(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code < 500 && se.Code != http.StatusTooManyRequests && se.Code != http.StatusRequestTimeout
}

// Send delivers m to dest.
func Send(ctx context.Context, dest string, m Message) error {
	kind, err := Kind(dest)
	if err != nil || kind == "" {
		return err
	}
	dest = strings.TrimSpace(dest)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var req *http.Request
	switch kind {
	case "ntfy":
		if !strings.Contains(dest, "://") {
			dest = "https://ntfy.sh/" + dest
		}
		req, err = http.NewRequestWithContext(ctx, "POST", dest, strings.NewReader(m.Body))
		if err != nil {
			return err
		}
		req.Header.Set("Title", oneLine(m.Title))
		if m.Link != "" {
			req.Header.Set("Click", m.Link)
		}
		if m.Priority > 0 {
			req.Header.Set("Priority", fmt.Sprint(m.Priority))
		}
		req.Header.Set("Tags", "house")
	case "discord":
		text := "**" + m.Title + "**\n" + m.Body
		if m.Link != "" {
			text += "\n" + m.Link
		}
		req, err = jsonReq(ctx, dest, map[string]any{"content": clip(text, 1900), "username": "Homie"})
	case "telegram":
		u, _ := url.Parse(dest)
		chat := u.Query().Get("chat_id")
		q := u.Query()
		q.Del("chat_id")
		u.RawQuery = q.Encode()
		text := m.Title + "\n" + m.Body
		if m.Link != "" {
			text += "\n" + m.Link
		}
		req, err = jsonReq(ctx, u.String(), map[string]any{"chat_id": chat, "text": clip(text, 4000), "disable_web_page_preview": true})
	}
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		// The address holds the bot token or webhook key: leave it out.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", kind, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return &StatusError{kind, res.StatusCode, strings.TrimSpace(string(b))}
	}
	return nil
}

func jsonReq(ctx context.Context, u string, v any) (*http.Request, error) {
	b, _ := json.Marshal(v)
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func oneLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
	// HTTP headers must be ASCII for ntfy; drop the rest.
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r < 127 {
			b.WriteRune(r)
		} else if r == '…' {
			b.WriteString("...")
		}
	}
	return clip(b.String(), 200)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
