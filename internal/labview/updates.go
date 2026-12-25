package labview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homie/internal/registry"
)

type imageRegistry interface {
	Digest(context.Context, registry.Ref) (string, error)
	Tags(context.Context, registry.Ref) ([]string, error)
}

type Candidate struct {
	FirstSeen int64   `json:"first_seen"`
	Changed   int64   `json:"changed,omitempty"`
	Key       string  `json:"key"`
	Tag       string  `json:"tag"`
	Digest    string  `json:"digest"`
	Change    string  `json:"change"`
	Skip      bool    `json:"skip,omitempty"`
	Until     int64   `json:"until,omitempty"`
	Review    *Review `json:"review,omitempty"`
}

type Review struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	Urgent  bool   `json:"urgent,omitempty"`
}

type ImageCheck struct {
	Manual     string      `json:"manual,omitempty"`  // why no schedule may update it
	AIOnly     string      `json:"ai_only,omitempty"` // why only AI managed may update it
	Workload   string      `json:"workload,omitempty"`
	ID         string      `json:"id"`
	Host       int         `json:"host"`
	Name       string      `json:"name"`
	Image      string      `json:"image"`
	ImageID    string      `json:"image_id,omitempty"`
	Local      string      `json:"local,omitempty"`
	Version    string      `json:"version,omitempty"` // tag a digest pin stands for
	Problem    string      `json:"problem,omitempty"`
	Excluded   string      `json:"excluded,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"`
}

// Keep decisions across transient gaps in registry or guest coverage.
// They are persisted alongside the scan but never presented as current results.
type savedDecision struct {
	Candidate
	Seen int64 `json:"seen"`
}
type diskReport struct {
	UpdateReport
	Saved map[string]savedDecision `json:"saved,omitempty"`
}
type UpdateReport struct {
	At       int64        `json:"at"`
	Error    string       `json:"error,omitempty"`
	Checks   []ImageCheck `json:"checks"`
	Notified string       `json:"notified,omitempty"`
}

func (r UpdateReport) Fresh() bool {
	age := time.Since(time.UnixMilli(r.At))
	return r.Error == "" && age >= 0 && age < 12*time.Hour
}
func (c Candidate) Active() bool { return !c.Skip && c.Until <= time.Now().UnixMilli() }

func ReadUpdates(dir string) (UpdateReport, error) {
	r, err := readReport(dir)
	return r.UpdateReport, err
}

func readReport(dir string) (diskReport, error) {
	var r diskReport
	b, err := os.ReadFile(filepath.Join(dir, "updates.json"))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	return r, err
}

func (v *View) LoadUpdates(dir string) error {
	v.updateDir = dir
	r, err := readReport(dir)
	if err == nil {
		v.saved = r.Saved
		v.updates = r.UpdateReport
	}
	return err
}

// Caller holds v.mu. Publish immutable snapshots, including to the CLI.
func (v *View) publish(r UpdateReport) error {
	saved := make(map[string]savedDecision)
	for k, d := range v.saved {
		if time.Since(time.UnixMilli(d.Seen)) < 30*24*time.Hour {
			saved[k] = d
		}
	}
	for _, x := range r.Checks {
		for _, c := range x.Candidates {
			if c.Skip || c.Review != nil || c.Until > time.Now().UnixMilli() {
				saved[c.Key] = savedDecision{c, r.At}
			} else {
				delete(saved, c.Key)
			}
		}
	}
	if v.updateDir != "" {
		b, err := json.Marshal(diskReport{r, saved})
		if err != nil {
			return err
		}
		f, err := os.CreateTemp(v.updateDir, ".updates-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err = os.Rename(f.Name(), filepath.Join(v.updateDir, "updates.json")); err != nil {
			return err
		}
	}
	v.saved = saved
	v.updates = r
	v.attempted = time.Time{}
	return nil
}

func (v *View) Report() UpdateReport {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.updates
}

func (v *View) attachUpdates(l *Lab) {
	l.Scan = v.updates
	if !l.Scan.Fresh() {
		return
	}
	index := map[string]ImageCheck{}
	for _, x := range l.Scan.Checks {
		index[x.ID] = x
	}
	for i := range l.Containers {
		c := &l.Containers[i]
		x, ok := index[c.ID]
		if !ok || x.Host != c.GuestID || c.State != "running" {
			continue
		}
		c.Checked = x.Problem == "" && x.Excluded == ""
		for _, u := range x.Candidates {
			if u.Active() {
				c.Update = true
				break
			}
		}
		if c.Update {
			for j := range l.Stacks {
				s := &l.Stacks[j]
				if s.GuestID == x.Host && s.Name == c.Stack {
					s.Updates++
				}
			}
		}
	}
}

// Change just one candidate, keeping an old snapshot safe for readers.
func (v *View) SetCandidate(key, action string, review *Review) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.updates
	for i, x := range r.Checks {
		for j, c := range x.Candidates {
			if c.Key != key {
				continue
			}
			if action != "review" {
				c.Changed = time.Now().UnixMilli()
			}
			switch action {
			case "skip":
				c.Skip = true
				c.Until = 0
			case "later":
				c.Until = time.Now().Add(7 * 24 * time.Hour).UnixMilli()
				c.Skip = false
			case "reset":
				c.Skip = false
				c.Until = 0
			case "review":
				if review == nil || c.Review != nil || !r.Fresh() || !c.Active() {
					return errors.New("review no longer needed")
				}
				c.Review = review
			default:
				return errors.New("unknown update decision")
			}
			r.Checks = append([]ImageCheck(nil), r.Checks...)
			x.Candidates = append([]Candidate(nil), x.Candidates...)
			x.Candidates[j] = c
			r.Checks[i] = x
			return v.publish(r)
		}
	}
	return errors.New("candidate has changed, refresh updates")
}

func (v *View) DailySummary(now time.Time) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.updates
	day := now.Format("2006-01-02")
	if !r.Fresh() || r.Notified == day {
		return "", nil
	}
	summary, needed := r.Summary()
	if !needed {
		return "", nil
	}
	r.Notified = day
	return summary, v.publish(r)
}

func (r UpdateReport) Summary() (string, bool) {
	if !r.Fresh() {
		return "Awaiting a fresh image scan", false
	}
	n, major, unknown, urgent := 0, 0, 0, 0
	for _, x := range r.Checks {
		if x.Problem != "" {
			unknown++
		}
		for _, c := range x.Candidates {
			if !c.Active() {
				continue
			}
			n++
			if c.Change == "Major" {
				major++
			}
			if c.Review != nil && c.Review.Urgent {
				urgent++
			}
		}
	}
	return fmt.Sprintf("%d image changes · %d major · %d urgent reviews · %d incomplete checks", n, major, urgent, unknown), n+unknown > 0
}

var shaDigest = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

type ScanStatus struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	At      int64  `json:"at"`
	Error   string `json:"error,omitempty"`
}

func (v *View) ScanStatus() ScanStatus {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.scan
	st.At = v.updates.At
	if st.Error == "" && !st.Running {
		st.Error = v.updates.Error
	}
	return st
}

func (v *View) beginScan() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.scan.Running {
		return false
	}
	v.scan = ScanStatus{Running: true}
	return true
}

// StartScan shares one job with scheduled and post-deployment checks.
// Its caller supplies the server lifetime, never a browser request.
func (v *View) StartScan(ctx context.Context) {
	if v.beginScan() {
		go v.scanImages(ctx)
	}
}

func (v *View) CheckUpdates(ctx context.Context) error {
	if !v.beginScan() {
		return errors.New("scan already running")
	}
	return v.scanImages(ctx)
}

// Keep live workloads out of both scans and deployment plans, even if
// the configured protection list is empty or temporarily unreadable.
func (v *View) updateExclusions() []string {
	return append([]string{"-live", "live-trading"}, v.protected()...)
}

func (v *View) scanImages(parent context.Context) (result error) {
	defer func() {
		v.mu.Lock()
		v.scan.Running = false
		if result != nil && parent.Err() == nil {
			v.scan.Error = "Registry scan failed. Check the server log and retry."
			log.Printf("image scan: %v", result)
		}
		v.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	l, err := v.Get(ctx, 0)
	if parent.Err() != nil {
		return parent.Err()
	}
	if err != nil || l.Stale || ctx.Err() != nil {
		v.mu.Lock()
		defer v.mu.Unlock()
		r := v.updates
		r.Error = "Inventory unavailable. Last results are stale."
		return v.publish(r)
	}
	r := UpdateReport{}
	names := v.updateExclusions()
	type job struct {
		index int
		image installedImage
	}
	groups := map[string][]job{}
	var pending int
	for _, g := range l.Guests {
		if g.DockerError != "" {
			r.Checks = append(r.Checks, ImageCheck{Host: g.ID, Name: g.Name, Problem: "Docker inventory unavailable"})
			continue
		}
		var ids []string
		for _, c := range l.Containers {
			if c.GuestID == g.ID && c.State == "running" {
				ids = append(ids, c.ID)
			}
		}
		if len(ids) == 0 {
			continue
		}
		installed := v.installedImages(ctx, g.ID, ids)
		// Recreating a container cuts off the ones that borrow its network.
		lender := map[string]bool{}
		for _, im := range installed {
			if id, ok := strings.CutPrefix(im.Network, "container:"); ok {
				lender[id] = true
			}
		}
		for _, c := range l.Containers {
			if c.GuestID != g.ID || c.State != "running" {
				continue
			}
			x := ImageCheck{Host: g.ID, ID: c.ID, Name: c.Name, Image: c.Image}
			im := installed[c.ID]
			switch {
			case c.Protected || hit(c.Name+" "+c.Stack+" "+c.Service+" "+g.Name+" "+im.Ref, names) != "":
				x.Excluded = "Protected"
			case im.Ref == "":
				x.Problem = "Container inspection failed"
			default:
				x.Image = im.Ref
				x.ImageID = im.ID
				ref, parseErr := registry.Parse(im.Ref)
				var care []string
				pinned := false
				if pin, _, err := registry.ParsePinned(im.Ref); err == nil {
					ref, parseErr, pinned = pin, nil, true
					care = append(care, "Pinned by digest")
				}
				if parseErr == nil && c.Stack != "" && c.Service != "" {
					dir := ""
					for _, project := range l.Stacks {
						if project.GuestID == g.ID && project.Name == c.Stack {
							dir = project.Dir
							if project.Protected {
								x.Manual = "Protected project"
							}
						}
					}
					if c.Health == "" || c.Health == "none" {
						care = append(care, "No Docker health check")
					}
					mounts, err := reviewMounts(im.Mounts, dir)
					if len(mounts) > 0 {
						care = append(care, "Writable data")
					}
					switch {
					case x.Manual != "":
					case err != nil:
						x.Manual = "Data mounts unknown"
					case c.Health != "" && c.Health != "none" && c.Health != "healthy":
						x.Manual = "Passing health check required"
					case lender[c.ID]:
						x.Manual = "Other containers use its network"
					// A bare digest gets its version from the registry below.
					case !registry.Versioned(ref.Tag) && !(pinned && ref.Tag == ""):
						x.Manual = "Tracking tag"
					}
					for _, m := range mounts {
						if x.Manual == "" && !m.Supported && !m.External {
							x.Manual = "No safe backup for " + m.Destination
						}
					}
					x.AIOnly = strings.Join(care, " · ")
					x.Workload = fmt.Sprintf("%d/%s/%s/%s/%s/%s", g.ID, g.Name, c.Stack, c.Service, ref.Registry, ref.Repo)
				}
				repo := ref.Registry + "/" + ref.Repo
				groups[repo] = append(groups[repo], job{len(r.Checks), im})
				pending++
			}
			r.Checks = append(r.Checks, x)
		}
	}
	// Keep tags and digests cached per repository. Workers write only
	// their own indices in the fully allocated results slice.
	v.mu.Lock()
	v.scan.Total = len(r.Checks)
	v.scan.Done = len(r.Checks) - pending
	v.mu.Unlock()
	jobs := make(chan []job, len(groups))
	for _, batch := range groups {
		jobs <- batch
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(4, len(groups)) {
		wg.Go(func() {
			cache := scanCache{v.reg, map[string]string{}, map[string][]string{}}
			for batch := range jobs {
				for _, j := range batch {
					if ctx.Err() != nil {
						return
					}
					cache.compare(ctx, &r.Checks[j.index], j.image)
					v.mu.Lock()
					v.scan.Done++
					v.mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	if parent.Err() != nil {
		return parent.Err()
	}
	r.At = time.Now().UnixMilli()
	if ctx.Err() != nil {
		v.mu.Lock()
		defer v.mu.Unlock()
		r := v.updates
		r.Error = "Registry scan timed out after 15 minutes. Last results are stale."
		if err := v.publish(r); err != nil {
			return err
		}
		return ctx.Err()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	// Merge decisions made while network requests were in flight.
	r.Notified = v.updates.Notified
	// First seen is continuous observation of this exact image pair. A gap
	// in successful scans restarts the waiting period.
	first := map[string]int64{}
	if v.updates.Fresh() {
		for _, x := range v.updates.Checks {
			for _, c := range x.Candidates {
				first[c.Key] = c.FirstSeen
			}
		}
	}
	for _, x := range r.Checks {
		for i, c := range x.Candidates {
			if old, ok := v.saved[c.Key]; ok && time.Since(time.UnixMilli(old.Seen)) < 30*24*time.Hour {
				x.Candidates[i] = old.Candidate
			}
			since := first[c.Key]
			if since <= 0 || since > r.At {
				since = r.At
			}
			x.Candidates[i].FirstSeen = since
		}
	}
	return v.publish(r)
}

type installedImage struct {
	ID, Ref string
	Network string
	Mounts  string // JSON as Docker reports it
	Digests []string
	Label   string // version the image says it is, unverified
}

// Join by IDs even when one container disappears during a batch.
func (v *View) installedImages(ctx context.Context, host int, ids []string) map[string]installedImage {
	base := []string{"ro", strconv.Itoa(host), "--", "docker"}
	data, _ := v.Out(ctx, append(append(base, "inspect", "--format", "{{.Id}} {{.Image}} {{.Config.Image}} {{.HostConfig.NetworkMode}} {{json .Mounts}}"), ids...)...)
	images := map[string]installedImage{}
	result := map[string]installedImage{}
	var keys []string
	for line := range strings.Lines(data) {
		f := strings.SplitN(strings.TrimSpace(line), " ", 5)
		if len(f) != 5 || !shaDigest.MatchString(f[1]) {
			continue
		}
		result[f[0]] = installedImage{ID: f[1], Ref: f[2], Network: f[3], Mounts: f[4]}
		if _, ok := images[f[1]]; !ok {
			images[f[1]] = installedImage{}
			keys = append(keys, f[1])
		}
	}
	if len(keys) == 0 {
		return result
	}
	data, _ = v.Out(ctx, append(append(base, "image", "inspect", "--format", "{{.Id}} {{json .RepoDigests}} {{json .Config}}"), keys...)...)
	for line := range strings.Lines(data) {
		id, raw, _ := strings.Cut(line, " ")
		var found installedImage
		dec := json.NewDecoder(strings.NewReader(raw))
		if dec.Decode(&found.Digests) != nil {
			continue
		}
		// Ask for the whole config: Docker omits Labels when an image has
		// none, and a template naming it would then fail for the whole batch.
		var config struct{ Labels map[string]string }
		if dec.Decode(&config) == nil {
			found.Label = config.Labels["org.opencontainers.image.version"]
		}
		images[id] = found
	}
	for id, im := range result {
		im.Digests, im.Label = images[im.ID].Digests, images[im.ID].Label
		result[id] = im
	}
	return result
}

type scanCache struct {
	reg     imageRegistry
	digests map[string]string
	tags    map[string][]string
}

func (s scanCache) digest(ctx context.Context, ref registry.Ref) string {
	if d, ok := s.digests[ref.String()]; ok {
		return d
	}
	req, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	d, err := s.reg.Digest(req, ref)
	if err != nil || !shaDigest.MatchString(d) {
		d = ""
	}
	s.digests[ref.String()] = d
	return d
}

func (s scanCache) versions(ctx context.Context, ref registry.Ref) []string {
	key := ref.Registry + "/" + ref.Repo
	if list, ok := s.tags[key]; ok {
		return list
	}
	req, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	list, err := s.reg.Tags(req, ref)
	if err != nil {
		list = nil
	}
	s.tags[key] = list
	return list
}

// identify finds the version tag that points to one of the digests. The
// image's own label is only a hint: some images inherit it from their base,
// so every guess is checked against the registry. A sample of the newest
// versions bounds the cost for an image that matches nothing.
func (s scanCache) identify(ctx context.Context, ref registry.Ref, label string, versions []string, matches map[string]bool) string {
	var guesses []string
	for _, tag := range []string{label, "v" + label} {
		if label != "" && registry.Versioned(tag) && slices.Contains(versions, tag) {
			guesses = append(guesses, tag)
		}
	}
	guesses = append(guesses, registry.Sample(versions, 15)...)
	for _, tag := range guesses {
		ref.Tag = tag
		if matches[s.digest(ctx, ref)] {
			return tag
		}
	}
	return ""
}

func (s scanCache) compare(ctx context.Context, x *ImageCheck, im installedImage) {
	matches := map[string]bool{}
	ref, err := registry.Parse(x.Image)
	if pin, digest, pinErr := registry.ParsePinned(x.Image); pinErr == nil && shaDigest.MatchString(digest) {
		ref, err = pin, nil
		matches[digest] = true
		x.Local = digest
	}
	if err != nil || strings.HasPrefix(x.Image, "sha256:") {
		x.Excluded = "Untagged image"
		return
	}
	for _, l := range im.Digests {
		name, d, _ := strings.Cut(l, "@")
		r, err := registry.Parse(name)
		if err == nil && r.Registry == ref.Registry && r.Repo == ref.Repo && shaDigest.MatchString(d) {
			matches[d] = true
			x.Local = d
		}
	}
	if len(matches) == 0 {
		x.Problem = "No matching repository digest. Local build or missing metadata."
		return
	}
	if ref.Tag == "" {
		versions := s.versions(ctx, ref)
		if len(versions) == 0 {
			x.Problem = "Version list unavailable"
			return
		}
		ref.Tag = s.identify(ctx, ref, im.Label, versions, matches)
		if ref.Tag == "" {
			x.Problem = "Pinned by digest. No recent version tag matches it, so newer versions can't be compared."
			return
		}
		x.Version = ref.Tag
	}
	tags := []string{ref.Tag}
	if registry.Versioned(ref.Tag) {
		versions := s.versions(ctx, ref)
		if len(versions) == 0 {
			x.Problem = "Version list unavailable"
		}
		minor, major := registry.Newer(ref.Tag, versions)
		if registry.Change(ref.Tag, minor) == "Minor" {
			if patch := registry.LatestPatch(ref.Tag, versions); patch != "" {
				tags = append(tags, patch)
			}
		}
		tags = append(tags, minor, major)
	}
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		target := ref
		target.Tag = tag
		d := s.digest(ctx, target)
		if d == "" {
			x.Problem = "Registry digest unavailable for " + tag
			continue
		}
		if matches[d] {
			if tag == ref.Tag {
				x.Local = d
			}
			continue
		}
		key := Digest(fmt.Sprintf("%d/%s/%s/%s/%s/%s", x.Host, x.Name, x.ImageID, x.Image, tag, d))
		x.Candidates = append(x.Candidates, Candidate{Key: key, Tag: tag, Digest: d, Change: registry.Change(ref.Tag, tag)})
	}
}
