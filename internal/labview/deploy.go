package labview

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"homie/internal/registry"
)

//go:embed deploy.py
var deployScript string

// Only non-secret metadata may appear in the confirmation, audit or Git.
type Deployment struct {
	Host        int           `json:"host"`
	Project     string        `json:"project"`
	Service     string        `json:"service"`
	Container   string        `json:"container"`
	From        string        `json:"from"`
	OldID       string        `json:"old_id"`
	To          string        `json:"to"`
	Target      string        `json:"target"`
	Files       []string      `json:"files"`
	SourceHash  string        `json:"source_hash"`
	Include     string        `json:"include,omitempty"`
	Mounts      []UpdateMount `json:"mounts,omitempty"`
	RuntimeOnly bool          `json:"runtime_only,omitempty"`
	Automatic   bool          `json:"automatic,omitempty"`
}

// Data lists the folders that are archived before the update, leaving out
// media libraries that stay as they are.
func (d *Deployment) Data() (own []UpdateMount) {
	for _, m := range d.Mounts {
		if !m.External {
			own = append(own, m)
		}
	}
	return own
}

var serviceName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")

// includePattern matches an entry of a Compose include list that names the
// service's own file, plain or as "path:", with or without quotes and a
// comment after it. deploy.py accepts the same forms.
func includePattern(service string) string {
	return `^[[:space:]]*-[[:space:]]+(path:[[:space:]]+)?["']?([.]/)?compose/` + regexp.QuoteMeta(service) + `[.]ya?ml["']?([[:space:]]+#.*|[[:space:]]*)$`
}

// includedFile returns the one file named by the matching include lines,
// relative to the project, or "".
func includedFile(lines, service string) string {
	file := regexp.MustCompile("compose/" + regexp.QuoteMeta(service) + "[.]ya?ml")
	entry := regexp.MustCompile(includePattern(service))
	found := ""
	for _, line := range strings.Split(lines, "\n") {
		if !entry.MatchString(line) {
			continue
		}
		if found != "" {
			return "" // listed twice
		}
		found = file.FindString(line)
	}
	return found
}

func (v *View) updatePlan(ctx context.Context, l *Lab, p *Plan, c Container, a Action) (*Plan, error) {
	if c.State != "running" || !serviceName.MatchString(c.Service) {
		return nil, errors.New("requires a running Compose service")
	}
	noCheck := c.Health == "" || c.Health == "none"
	if !noCheck && c.Health != "healthy" {
		p.Blocked = append(p.Blocked, "The Docker health check is not passing. Restore service health before updating.")
	}
	var project *Stack
	for i, s := range l.Stacks {
		if s.GuestID == c.GuestID && s.Name == c.Stack {
			project = &l.Stacks[i]
		}
	}
	if project == nil || validProject(project) != nil {
		return nil, errors.New("missing Compose source")
	}
	names := v.updateExclusions()
	if c.Protected || project.Protected || hit(strings.Join([]string{c.Guest, c.Name, c.Stack, c.Service, c.Image, strings.Join(project.Files, " ")}, " "), names) != "" {
		return nil, errors.New("protected workload or project excluded from updates")
	}
	for _, other := range l.Containers {
		if other.GuestID == c.GuestID && other.Stack == c.Stack {
			if other.Protected || hit(other.Name+" "+other.Service+" "+other.Image, names) != "" {
				return nil, errors.New("protected project excluded")
			}
			if other.Service == c.Service && other.ID != c.ID {
				return nil, errors.New("scaled services require manual review")
			}
		}
	}
	r := v.Report()
	if !r.Fresh() {
		return nil, errors.New("fresh scan required")
	}
	var d Deployment
	for _, x := range r.Checks {
		if x.Host != c.GuestID || x.ID != c.ID || x.Excluded != "" || x.Name != c.Name {
			continue
		}
		for _, u := range x.Candidates {
			if u.Key != a.Candidate || !u.Active() {
				continue
			}
			if u.Change == "Major" {
				return nil, errors.New("major releases require a separate migration plan")
			}
			ref, err := registry.Parse(x.Image)
			name, pin := x.Image, ""
			if r, digest, pinErr := registry.ParsePinned(x.Image); pinErr == nil {
				ref, err = r, nil
				name, pin = strings.TrimSuffix(x.Image, "@"+digest), "@"+u.Digest
				if name = strings.TrimSuffix(name, ":"+r.Tag); r.Tag == "" {
					ref.Tag = x.Version
				}
				if ref.Tag == "" {
					return nil, errors.New("unknown current version")
				}
			}
			if err != nil || !shaDigest.MatchString(u.Digest) || !shaDigest.MatchString(x.ImageID) || hit(x.Image, names) != "" {
				return nil, errors.New("invalid or protected update")
			}
			to := x.Image
			if pin != "" {
				// Stay pinned, and name the version so it can be read.
				to = name + ":" + u.Tag + pin
			}
			if ref.Tag != u.Tag {
				minor, _ := registry.Newer(ref.Tag, []string{u.Tag})
				if minor == "" || !serviceName.MatchString(u.Tag) {
					return nil, errors.New("incompatible version")
				}
				if pin == "" {
					to = strings.TrimSuffix(x.Image, ":"+ref.Tag) + ":" + u.Tag
				}
			}
			ref.Tag = u.Tag
			req, cancel := context.WithTimeout(ctx, 20*time.Second)
			digest, err := v.reg.Digest(req, ref)
			cancel()
			if err != nil || digest != u.Digest {
				return nil, errors.New("registry target changed or unavailable, scan again")
			}
			d = Deployment{Host: c.GuestID, Project: c.Stack, Service: c.Service, Container: c.ID, From: x.Image, OldID: x.ImageID, To: to, Target: digest, Files: project.Files}
		}
	}
	if d.Target == "" {
		return nil, errors.New("candidate no longer available for this container")
	}
	// Bind the verification level to the reviewed container and confirmation.
	// A failing or starting health check never qualifies for this path.
	d.RuntimeOnly = noCheck
	d.Automatic = a.Automatic
	id := strconv.Itoa(c.GuestID)
	sources := project.Files
	if d.From != d.To && len(project.Files) == 1 {
		// Only discover a literal service include in this project's compose/ directory.
		// Execution validates its membership again before modifying the file.
		if lines, err := v.Out(ctx, "ro", id, "--", "grep", "-E", includePattern(c.Service), project.Files[0]); err == nil {
			if rel := includedFile(lines, c.Service); rel != "" {
				d.Include = path.Join(project.Dir, rel)
				sources = append([]string{project.Files[0]}, d.Include)
			}
		}
	}
	if d.From != d.To {
		// The guest edits exactly one literal image line. Say so now if there
		// isn't one, instead of failing after the confirmation.
		where := sources
		if d.Include != "" {
			where = []string{d.Include}
		}
		pattern := "^[[:space:]]*image:[[:space:]]*[\"']?" + regexp.QuoteMeta(d.From) + "[\"']?[[:space:]]*(#.*)?$"
		lines, _ := v.Out(ctx, append([]string{"ro", id, "--", "grep", "-hE", "--", pattern}, where...)...)
		if n := len(strings.FieldsFunc(lines, func(r rune) bool { return r == '\n' })); n != 1 {
			found := "couldn't find the line that sets"
			if n > 1 {
				found = "found more than one line that sets"
			}
			p.Blocked = append(p.Blocked, "Homie "+found+" image: "+d.From+" in "+strings.Join(where, ", ")+". Change the version in the Compose file that sets it, then deploy the stack.")
		}
	}
	hashes, err := v.Out(ctx, append([]string{"ro", id, "--", "sha256sum", "--"}, sources...)...)
	if err != nil || len(strings.Split(strings.TrimSpace(hashes), "\n")) != len(sources) {
		return nil, errors.New("cannot verify Compose files")
	}
	d.SourceHash = Digest(hashes)
	raw, err := v.Out(ctx, "ro", id, "--", "docker", "inspect", "--format", "{{json .Mounts}}", c.ID)
	if err != nil {
		return nil, errors.New("cannot verify data mounts")
	}
	d.Mounts, err = reviewMounts(raw, project.Dir)
	if err != nil {
		return nil, err
	}
	p.Title = "Review " + c.Service
	p.Summary = fmt.Sprintf("%s on %s · %s → %s", c.Stack, c.Guest, d.From, d.To)
	p.Update = &d
	for _, m := range d.Mounts {
		if !m.Supported && !m.External {
			p.Blocked = append(p.Blocked, "Homie cannot safely archive "+m.Destination+". Check whether this path is shared and how to back it up before updating manually.")
		}
	}
	if len(p.Blocked) > 0 {
		return p, nil
	}
	p.Title = "Update " + c.Service
	if d.RuntimeOnly {
		p.Summary += ". Recreates only this service, then checks that it stays up and that its web page still responds, if it has one."
	} else {
		p.Summary += ". Recreates only this service and checks Docker health."
	}
	if len(d.Data()) > 0 {
		p.Summary += " Homie stops the service and backs up its data first. If the checks fail, it restores the old version together with that data."
	} else {
		p.Summary += " If the checks fail, Homie restores the old version."
	}
	if len(d.Data()) < len(d.Mounts) {
		p.Summary += " Media folders are not backed up or changed by Homie."
	}
	b, _ := json.Marshal(d)
	p.Scope += "/" + a.Candidate + "/" + Digest(string(b))
	p.Command = "lab sh " + id + " · " + c.Stack + "/" + c.Service + " · " + d.From + " (" + d.OldID + ") → " + d.To + " (" + d.Target + ") · back up, deploy, verify"
	p.args = []string{"sh", id, "python3 -c " + shq(deployScript) + " " + shq(string(b))}
	return p, nil
}

// Show the container path. Bind the confirmation to the host path without
// copying that path into prompts, command arguments or the Git record.
type UpdateMount struct {
	Type        string `json:"type"`
	Destination string `json:"destination"`
	SourceHash  string `json:"source_hash"`
	Supported   bool   `json:"supported"`
	External    bool   `json:"external,omitempty"` // a media library, left as it is
}

// Folder names that hold a media library instead of an app's own state.
var mediaFolder = regexp.MustCompile("(?i)^(media|movies?|films?|tv|tv[-_ ]?shows|shows|series|anime|music|books|ebooks|audiobooks|podcasts|comics|manga|downloads?|torrents?|usenet|nzb|(in)?complete)$")

func reviewMounts(raw, dir string) ([]UpdateMount, error) {
	var entries []struct {
		Type, Source, Destination, Driver string
		RW                                *bool
	}
	invalid := errors.New("cannot verify data mounts")
	if json.Unmarshal([]byte(raw), &entries) != nil || entries == nil {
		return nil, invalid
	}
	hasConfig := false
	for _, m := range entries {
		hasConfig = hasConfig || m.Destination == "/config"
	}
	var mounts []UpdateMount
	for _, m := range entries {
		if m.RW == nil {
			return nil, invalid
		}
		if !*m.RW {
			continue
		}
		if m.Destination == "" || strings.ContainsAny(m.Destination, "\n\r") {
			return nil, invalid
		}
		ok := m.Type == "volume" && m.Driver == "local"
		clean := path.IsAbs(m.Source) && path.Clean(m.Source) == m.Source && m.Source != "/"
		external := false
		if m.Type == "bind" {
			inside := dir != "" && strings.HasPrefix(m.Source, dir+"/")
			ok = m.Destination == "/config" || inside
			// Apps that keep their settings in /config use /data for the
			// library. On its own, /data is more likely the app's state.
			external = clean && m.Destination != "/config" && !strings.HasPrefix(dir+"/", m.Source+"/") &&
				(mediaFolder.MatchString(path.Base(m.Destination)) ||
					!inside && (mediaFolder.MatchString(path.Base(m.Source)) || hasConfig && m.Destination == "/data"))
			external = external || m.Source == "/etc/localtime" || m.Source == "/etc/timezone"
		}
		mounts = append(mounts, UpdateMount{m.Type, m.Destination, Digest(m.Source), ok && clean && !external, external})
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Destination < mounts[j].Destination })
	return mounts, nil
}
