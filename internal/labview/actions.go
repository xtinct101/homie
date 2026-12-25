package labview

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Plan is what a button will run, shown on the confirm sheet first.
type Plan struct {
	Blocked   []string    `json:"blocked,omitempty"`
	Update    *Deployment `json:"update,omitempty"`
	Token     string      `json:"token,omitempty"`
	Scope     string      `json:"-"`
	created   time.Time
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	Command   string   `json:"command"` // as shown, starting with "lab"
	Protected string   `json:"protected,omitempty"`
	ReadOnly  bool     `json:"read_only,omitempty"`
	args      []string // arguments to the lab command
}

// Action names a button: what (guest, stack, container), which one, and do.
type Action struct {
	Candidate string  `json:"candidate,omitempty"`
	What      string  `json:"what"`
	Guest     int     `json:"guest"`
	Name      string  `json:"name,omitempty"` // stack or container
	File      string  `json:"file,omitempty"`
	Revision  string  `json:"revision,omitempty"`
	Content   *string `json:"content,omitempty"`
	Do        string  `json:"do"`
	Automatic bool    `json:"-"` // set by scheduled maintenance only
}

// Plan works out the command for an action from the current snapshot.
func (v *View) Plan(ctx context.Context, a Action) (*Plan, error) {
	return v.plan(ctx, a, 0, time.Now())
}

func (v *View) Preview(ctx context.Context, a Action) (*Plan, error) {
	return v.plan(ctx, a, 90*time.Second, time.Now())
}

// Recheck a preview without changing a generated snapshot name across a minute boundary.
func (v *View) Recheck(ctx context.Context, a Action, p *Plan) (*Plan, error) {
	fresh, err := v.plan(ctx, a, 0, p.created)
	if err != nil {
		return nil, err
	}
	if len(p.Blocked) > 0 || len(fresh.Blocked) > 0 || fresh.Command != p.Command || fresh.Scope != p.Scope || fresh.Protected != p.Protected || fresh.Summary != p.Summary || fresh.ReadOnly {
		return nil, errors.New("target or plan changed, refresh and review again")
	}
	return fresh, nil
}

func (v *View) plan(ctx context.Context, a Action, age time.Duration, created time.Time) (*Plan, error) {
	lab, err := v.Get(ctx, age)
	if err != nil {
		return nil, err
	}
	if lab.Stale || ctx.Err() != nil {
		return nil, errors.New("inventory unavailable, refresh and try again")
	}
	var g *Guest
	for i := range lab.Guests {
		if lab.Guests[i].ID == a.Guest {
			g = &lab.Guests[i]
		}
	}
	if g == nil {
		return nil, fmt.Errorf("no guest %d", a.Guest)
	}
	id := strconv.Itoa(g.ID)
	pct := "pct"
	if g.Type == "qemu" {
		pct = "qm"
	}
	p := &Plan{created: created, Scope: fmt.Sprintf("%s/%s/%d/%s", g.Node, g.Type, g.ID, g.Name)}
	prot := hit(g.Name, v.protected())
	if a.Do != "logs" && a.Do != "view" && g.DockerError != "" && a.Do != "snapshot" && a.Do != "start" {
		return nil, errors.New("cannot verify protected workloads on this guest")
	}
	switch a.What {
	case "guest":
		if g.Protected {
			prot = protectedName(lab, g.ID)
		}
		switch a.Do {
		case "start":
			p.Title, p.Summary = "Start "+g.Name, "Starts container "+g.Name+" ("+id+")."
			p.args = []string{"run", "node", "--", pct, "start", id}
		case "shutdown":
			p.Title, p.Summary = "Shut down "+g.Name, "Shuts down "+g.Name+" ("+id+") cleanly. Everything in it stops."
			p.args = []string{"run", "node", "--", pct, "shutdown", id}
		case "reboot":
			p.Title, p.Summary = "Restart "+g.Name, "Restarts "+g.Name+" ("+id+"). Its apps are down for about a minute."
			p.args = []string{"run", "node", "--", pct, "reboot", id}
		case "snapshot":
			name := "homie-" + created.Format("20060102-1504")
			p.Title, p.Summary = "Snapshot "+g.Name, "Takes a snapshot named "+name+" you can roll back to in Proxmox."
			p.args = []string{"run", "node", "--", pct, "snapshot", id, name}
			prot = "" // a snapshot doesn't touch what runs
		default:
			return nil, fmt.Errorf("unknown guest action %q", a.Do)
		}
		if g.Self && (a.Do == "shutdown" || a.Do == "reboot") {
			p.Summary += " Homie runs here, so this page goes away until it is back."
		}
	case "stack":
		var s *Stack
		for i := range lab.Stacks {
			if lab.Stacks[i].GuestID == g.ID && lab.Stacks[i].Name == a.Name {
				s = &lab.Stacks[i]
			}
		}
		if s == nil {
			return nil, fmt.Errorf("no stack %s on %s", a.Name, g.Name)
		}
		if err := validProject(s); err != nil {
			return nil, err
		}
		for _, member := range lab.Containers {
			if member.GuestID == g.ID && member.Stack == s.Name {
				p.Scope += "/" + member.ID
			}
		}
		p.Scope += "/" + Digest(strings.Join(s.Files, "\x00"))
		if s.Protected {
			prot = protectedIn(lab, g.ID, s.Name)
		}
		compose := "docker compose -p " + shq(s.Name)
		for _, f := range s.Files {
			compose += " -f " + shq(f)
		}
		cd := "cd " + shq(s.Dir) + " && "
		switch a.Do {
		case "view", "save":
			return v.composePlan(p, s, a, prot)
		case "start", "stop", "deploy":
			verb := map[string]string{"start": "Start", "stop": "Stop", "deploy": "Deploy"}[a.Do]
			sub := a.Do
			if a.Do == "deploy" {
				sub = "up -d"
			}
			p.Title = verb + " " + s.Name
			p.Summary = fmt.Sprintf("%s the Compose project on %s (%d discovered containers).", verb, g.Name, s.Total)
			if a.Do == "deploy" {
				p.Summary += " Applies saved configuration and may recreate containers."
			}
			p.args = []string{"sh", id, cd + compose + " " + sub}
		case "restart":
			p.Title = "Restart " + s.Name
			p.Summary = fmt.Sprintf("Restarts all %d apps in %s.", s.Total, s.Name)
			p.args = []string{"sh", id, cd + compose + " restart"}
		default:
			return nil, fmt.Errorf("unknown stack action %q", a.Do)
		}
	case "container":
		var c *Container
		for i := range lab.Containers {
			if lab.Containers[i].GuestID == g.ID && lab.Containers[i].Name == a.Name {
				c = &lab.Containers[i]
			}
		}
		if c == nil {
			return nil, fmt.Errorf("no container %s on %s", a.Name, g.Name)
		}
		p.Scope += "/" + c.ID
		if c.Protected {
			prot = c.Name
		}
		switch a.Do {
		case "update":
			return v.updatePlan(ctx, lab, p, *c, a)
		case "restart":
			p.Title, p.Summary = "Restart "+c.Name, "Restarts "+c.Name+" on "+g.Name+"."
			p.args = []string{"run", id, "--", "docker", "restart", c.ID}
		case "start":
			p.Title, p.Summary = "Start "+c.Name, "Starts "+c.Name+" on "+g.Name+"."
			p.args = []string{"run", id, "--", "docker", "start", c.ID}
		case "stop":
			p.Title, p.Summary = "Stop "+c.Name, "Stops "+c.Name+" on "+g.Name+" until you start it again."
			p.args = []string{"run", id, "--", "docker", "stop", c.ID}
		case "logs":
			p.Title, p.ReadOnly = "Logs of "+c.Name, true
			p.args = []string{"ro", id, "--", "docker", "logs", "--tail", "300", "--timestamps", c.ID}
			prot = ""
		default:
			return nil, fmt.Errorf("unknown container action %q", a.Do)
		}
	default:
		return nil, fmt.Errorf("unknown action %q", a.What)
	}
	if prot != "" {
		p.Protected = prot
		p.args = append([]string{p.args[0], "--protected"}, p.args[1:]...)
	}
	p.Command = "lab " + strings.Join(quoteAll(p.args), " ")
	return p, nil
}

// Run executes a plan and returns its output.
func (v *View) Run(ctx context.Context, p *Plan, input *string) (string, int, error) {
	if len(p.Blocked) > 0 || len(p.args) == 0 {
		return "", -1, errors.New("empty plan")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, v.Bin, p.args...)
	if input != nil {
		cmd.Stdin = strings.NewReader(*input)
	}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	if !p.ReadOnly {
		v.Forget()
	}
	return string(out), code, err
}

func protectedName(lab *Lab, guest int) string {
	for _, c := range lab.Containers {
		if c.GuestID == guest && c.Protected {
			return c.Name
		}
	}
	for _, g := range lab.Guests {
		if g.ID == guest {
			return g.Name
		}
	}
	return "protected"
}

func protectedIn(lab *Lab, guest int, stack string) string {
	for _, c := range lab.Containers {
		if c.GuestID == guest && c.Stack == stack && c.Protected {
			return c.Name
		}
	}
	return "protected"
}

func shq(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteAll(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = shq(a)
	}
	return out
}
