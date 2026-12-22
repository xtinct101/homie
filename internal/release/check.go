// Package release checks published Homie metadata. Installation requires
// a separately confirmed request to the local update worker.
package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const repository = "xtinct101/homie"
const downloads = "https://github.com/" + repository + "/releases"

type Status struct {
	Installed     string `json:"installed"`
	Latest        string `json:"latest,omitempty"`
	URL           string `json:"url"`
	Package       string `json:"package,omitempty"`
	Digest        string `json:"digest,omitempty"`
	Notes         string `json:"notes,omitempty"`
	Checked       int64  `json:"checked,omitempty"`
	Successful    int64  `json:"successful,omitempty"`
	Error         string `json:"error,omitempty"`
	Available     bool   `json:"available"`
	Development   bool   `json:"development"`
	DeliveryError string `json:"delivery_error,omitempty"`
}

type cache struct {
	Status
	Sent string `json:"sent,omitempty"`
}

type Checker struct {
	dir, version string
	client       *http.Client
	check        sync.Mutex
	mu           sync.RWMutex
	state        cache
}

func New(dir, version string) *Checker {
	c := &Checker{dir: dir, version: version, client: &http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	var saved cache
	if data, err := os.ReadFile(filepath.Join(dir, "homie-release.json")); err == nil && json.Unmarshal(data, &saved) == nil {
		c.state = saved
		if saved.Installed != version {
			// Refresh metadata on the first scheduled tick after an upgrade.
			c.state.Checked = 0
		}
	}
	c.compare(&c.state)
	return c
}

func (c *Checker) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state.Status
}

var tagRE = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func number(tag string) []int {
	m := tagRE.FindStringSubmatch(tag)
	if m == nil {
		return nil
	}
	parts := make([]int, 3)
	for i, v := range m[1:] {
		parts[i], _ = strconv.Atoi(v)
	}
	return parts
}

func (c *Checker) compare(s *cache) {
	s.Installed = c.version
	current := number(c.version)
	s.Development = current == nil
	s.URL = downloads
	s.Available = false
	if latest := number(s.Latest); latest != nil {
		s.URL += "/tag/" + s.Latest
		s.Available = !s.Development && slices.Compare(latest, current) > 0
	} else {
		s.Latest = ""
		s.Package = ""
		s.Digest = ""
		s.Notes = ""
	}
}

type githubRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Published  string `json:"published_at"`
	Body       string `json:"body"`
	Assets     []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (c *Checker) lookup(ctx context.Context) (githubRelease, error) {
	var best githubRelease
	for page := 1; page <= 5; page++ {
		endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", repository, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return best, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "Homie-release-check")
		res, err := c.client.Do(req)
		if err != nil {
			return best, errors.New("GitHub is unreachable. Check the connection and retry.")
		}
		var rows []githubRelease
		if res.StatusCode == 200 {
			err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&rows)
		}
		res.Body.Close()
		switch res.StatusCode {
		case 200:
			if err != nil || rows == nil {
				return best, errors.New("GitHub returned an invalid release list.")
			}
		case 401, 404:
			return best, errors.New("GitHub could not find the Homie releases. Retry later.")
		case 403, 429:
			return best, errors.New("GitHub denied the request or reached its rate limit. Retry later.")
		default:
			return best, fmt.Errorf("GitHub release check failed (HTTP %d).", res.StatusCode)
		}
		for _, r := range rows {
			if r.Draft || r.Prerelease || r.Published == "" || number(r.Tag) == nil {
				continue
			}
			if slices.Compare(number(r.Tag), number(best.Tag)) > 0 {
				best = r
			}
		}
		if !strings.Contains(res.Header.Get("Link"), `rel="next"`) {
			return best, nil
		}
	}
	return best, errors.New("GitHub returned too many releases to compare reliably.")
}

func writePrivate(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".release-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

func (c *Checker) save(s cache) error {
	b, err := json.Marshal(s)
	if err == nil {
		err = writePrivate(filepath.Join(c.dir, "homie-release.json"), b)
	}
	if err != nil {
		return errors.New("Could not save Homie release status.")
	}
	c.mu.Lock()
	c.state = s
	c.mu.Unlock()
	return nil
}

// Check serializes scheduled and manual checks. Releases are public, so it
// needs no sign-in.
func (c *Checker) Check(parent context.Context, send func(Status) error) (Status, error) {
	c.check.Lock()
	defer c.check.Unlock()
	s := c.state
	// Earlier versions could save a GitHub token here. Nothing reads it now.
	os.Remove(filepath.Join(c.dir, "release-token"))
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	best, err := c.lookup(ctx)
	if parent.Err() != nil {
		return s.Status, parent.Err()
	}
	s.Checked = time.Now().UnixMilli()
	if err != nil {
		s.Error = err.Error()
		return s.Status, c.save(s)
	}
	s.Error = ""
	s.DeliveryError = ""
	s.Successful = s.Checked
	s.Latest = best.Tag
	s.Notes = best.Body
	s.Package = ""
	s.Digest = ""
	if notes := []rune(s.Notes); len(notes) > 3000 {
		s.Notes = string(notes[:3000]) + "…"
	}
	for _, asset := range best.Assets {
		if asset.Name == "homie-"+best.Tag+"-linux-amd64.tar.gz" {
			s.Package = asset.Name
			s.Digest = asset.Digest
		}
	}
	c.compare(&s)
	if err = c.save(s); err != nil {
		return c.Status(), err
	}
	if send != nil && s.Latest != "" && (s.Available || s.Development) && s.Sent != s.Latest {
		if err = send(s.Status); err != nil {
			s.DeliveryError = "Release found. Notification failed and will retry on the next check."
			return s.Status, c.save(s)
		}
		s.Sent = s.Latest
		err = c.save(s)
	}
	return s.Status, err
}
