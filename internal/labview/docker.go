package labview

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path"
	"strconv"
	"strings"
)

var errNoDocker = errors.New("no Docker")

func (v *View) docker(ctx context.Context, g Guest) ([]Stack, []Container, error) {
	id := strconv.Itoa(g.ID)
	out, err := v.Out(ctx, "ro", id, "--", "docker", "ps", "-a", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "not found") || strings.Contains(low, "no such file") || strings.Contains(low, "failed to exec") {
			return nil, nil, errNoDocker
		}
		return nil, nil, err
	}
	prot := v.protected()
	var ctrs []Container
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var p struct {
			ID, Names, Image, State, Status, Labels, HealthStatus, Ports string
		}
		if json.Unmarshal(sc.Bytes(), &p) != nil || p.ID == "" || p.Names == "" {
			return nil, nil, errors.New("incomplete Docker inventory")
		}
		labels := parseLabels(p.Labels)
		if p.HealthStatus == "" {
			for _, state := range []string{"unhealthy", "healthy", "health: starting"} {
				if strings.Contains(p.Status, "("+state+")") {
					p.HealthStatus = strings.TrimPrefix(state, "health: ")
				}
			}
		}
		c := Container{ID: p.ID, Health: p.HealthStatus, Ports: p.Ports, Name: p.Names, GuestID: g.ID, Guest: g.Name, Image: p.Image, State: p.State, Status: p.Status,
			Stack: labels["com.docker.compose.project"], Service: labels["com.docker.compose.service"]}
		c.Protected = hit(c.Name, prot) != "" || hit(c.Service, prot) != "" || hit(c.Stack, prot) != ""
		ctrs = append(ctrs, c)
	}
	if sc.Err() != nil {
		return nil, nil, sc.Err()
	}
	out, err = v.Out(ctx, "ro", id, "--", "docker", "compose", "ls", "--all", "--format", "json")
	var stacks []Stack
	if err == nil {
		var ls []struct {
			Name, Status, ConfigFiles string
		}
		err = json.Unmarshal([]byte(out), &ls)
		for _, s := range ls {
			st := Stack{Name: s.Name, GuestID: g.ID, Guest: g.Name, Status: s.Status, Protected: hit(s.Name, prot) != ""}
			for _, f := range strings.Split(s.ConfigFiles, ",") {
				if f = strings.TrimSpace(f); f != "" {
					st.Files = append(st.Files, f)
				}
			}
			if len(st.Files) > 0 {
				st.Dir = path.Dir(st.Files[0])
			}
			for _, c := range ctrs {
				if c.Stack != s.Name {
					continue
				}
				st.Total++
				if c.State == "running" {
					st.Running++
				}
				if c.Protected {
					st.Protected = true
				}
			}
			stacks = append(stacks, st)
		}
	}
	if err != nil {
		for _, c := range ctrs {
			if c.Stack != "" {
				return nil, ctrs, errors.New("Compose discovery failed")
			}
		}
	}
	return stacks, ctrs, nil
}

func parseLabels(s string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

// Stats comes from one non-streaming read per host. Keep the Docker units
// for display and normalized numeric values for history.
type Stats struct {
	CPU     float64 `json:"cpu"`
	Memory  float64 `json:"memory"`
	Usage   string  `json:"usage"`
	Network string  `json:"network"`
	IO      string  `json:"io"`
}

func percent(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
	return v, err == nil && strings.HasSuffix(s, "%") && v >= 0 && !math.IsInf(v, 0)
}

func (v *View) stats(ctx context.Context, id int, cs []Container) error {
	byID := map[string]*Container{}
	base := []string{"ro", strconv.Itoa(id), "--", "docker"}
	inspect := append(base, "inspect", "--format", "{{.Id}} {{.RestartCount}}")
	for i := range cs {
		byID[cs[i].ID] = &cs[i]
		inspect = append(inspect, cs[i].ID)
	}
	// Request only counts, never the environment or full inspect response.
	out, inspectErr := v.Out(ctx, inspect...)
	for _, line := range strings.Split(out, "\n") {
		key, n, _ := strings.Cut(line, " ")
		if c := byID[key]; c != nil {
			if num, err := strconv.Atoi(n); err == nil {
				c.Restarts = &num
			}
		}
	}
	out, err := v.Out(ctx, append(base, "stats", "--no-stream", "--no-trunc", "--format", "{{json .}}")...)
	if err != nil {
		return errors.New("Docker metrics unavailable")
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var r struct{ ID, CPUPerc, MemPerc, MemUsage, NetIO, BlockIO string }
		if json.Unmarshal([]byte(line), &r) != nil {
			return errors.New("invalid Docker stats")
		}
		cpu, ok := percent(r.CPUPerc)
		mem, valid := percent(r.MemPerc)
		if c := byID[r.ID]; c != nil && ok && valid {
			c.Stats = &Stats{cpu, mem, r.MemUsage, r.NetIO, r.BlockIO}
		}
	}
	for _, c := range cs {
		if c.State == "running" && c.Stats == nil {
			return errors.New("missing Docker stats")
		}
	}
	if inspectErr != nil {
		return errors.New("restart counts unavailable")
	}
	return nil
}
