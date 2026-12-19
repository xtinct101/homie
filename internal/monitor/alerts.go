package monitor

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"homie/internal/labview"
)

type Alert struct {
	Detail   string `json:"detail,omitempty"`
	ID       string `json:"id"`
	Key      string `json:"key"`
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Level    string `json:"level"`
	Title    string `json:"title"`
	Where    string `json:"where"`
	Route    string `json:"route"`
	Since    int64  `json:"since"`
	Resolved int64  `json:"resolved,omitempty"`
}

// A check absent from this sample is unknown. Only explicit observations
// can open or resolve incidents.
type check struct {
	Alert
	bad bool
}

func observe(l *labview.Lab, now time.Time) (batch, []check) {
	b := batch{now.UnixMilli(), map[string]values{}}
	var checks []check
	test := func(id, route, kind, where, title string, bad, critical bool) {
		source := "Proxmox"
		if strings.HasPrefix(route, "docker") {
			source = "Docker"
		}
		level := "warning"
		if critical {
			level = "critical"
		}
		checks = append(checks, check{Alert{ID: id, Source: source, Kind: kind, Level: level, Title: title, Where: where, Route: route}, bad})
	}
	stale := l == nil || l.Stale
	test("source", "proxmox", "Unavailable", "Proxmox", "Cannot refresh cluster inventory", stale, true)
	if stale {
		return b, checks
	}
	record := func(key, route, name string, v values) {
		b.Data[key] = v
		for i, kind := range []string{"CPU", "Memory", "Disk"} {
			if v[i] < 0 {
				continue
			}
			threshold := float32(90)
			if i == 2 {
				threshold = 85
			}
			test(key+"/"+kind, route, kind, name, fmt.Sprintf("%s at %.0f%%", kind, v[i]), v[i] >= threshold, v[i] >= 95)
		}
	}
	pct := func(n, total int64) float32 {
		if total <= 0 {
			return -1
		}
		return 100 * float32(n) / float32(total)
	}
	for _, n := range l.Nodes {
		k := "node/" + n.Name
		test(k, "proxmox", "Node", n.Name, "Node is "+n.Status, n.Status != "online", true)
		if n.Status == "online" {
			record(k, "proxmox", n.Name, values{100 * float32(n.CPU), pct(n.Mem, n.MaxMem), pct(n.Disk, n.MaxDisk)})
			test(k+"/drives", "proxmox", "Drives", n.Name, n.DriveError, n.DriveError != "", false)
			for _, drive := range n.Drives {
				if drive.Health == "UNKNOWN" || drive.Health == "" {
					continue
				}
				test(k+"/drive/"+drive.Device, "proxmox", "SMART", n.Name+" · "+drive.Device, "Drive health: "+drive.Health, drive.Health != "PASSED" && drive.Health != "OK", true)
			}
		}
	}
	for _, s := range l.Storage {
		k := "storage/" + s.Node + "/" + s.Name
		test(k, "proxmox", "Storage", s.Name, "Storage unavailable", s.Status != "available", true)
		if s.Status == "available" {
			record(k, "proxmox", s.Name, values{-1, -1, pct(s.Disk, s.MaxDisk)})
		}
	}
	test("backups", "proxmox", "Backups", "Proxmox", "Backup inventory unavailable", l.BackupError != "", false)
	for _, g := range l.Guests {
		id := strconv.Itoa(g.ID)
		k, route := "guest/"+id, "proxmox/"+id
		if g.OnBoot || g.Status == "running" {
			test(k, route, "Guest", g.Name, "Autostart guest stopped", g.Status != "running", true)
		}
		if l.BackupError == "" && g.DailyBackup {
			test(k+"/backup", route, "Backups", g.Name, "No archive found in the last 26 hours", b.T-g.Backup > int64(26*time.Hour/time.Millisecond), false)
		}
		if g.Status != "running" {
			continue
		}
		disk := pct(g.Disk, g.MaxDisk)
		if g.Type == "qemu" && g.Disk == 0 {
			disk = -1
		}
		record(k, route, g.Name, values{float32(g.CPU * 100), pct(g.Mem, g.MaxMem), disk})
		test(k+"/docker", "docker/host/"+id, "Unavailable", g.Name, "Cannot inspect Docker", g.DockerError != "" || g.StatsError != "", false)
	}
	for _, c := range l.Containers {
		id := strconv.Itoa(c.GuestID)
		k, route := "container/"+id+"/"+c.ID, "docker/container/"+id+"/"+c.ID
		bad := c.Health == "unhealthy" || c.State == "restarting" || c.State == "dead" || (c.State == "exited" && !strings.HasPrefix(c.Status, "Exited (0)"))
		where := c.Guest + " / " + c.Name
		test("service/"+id+"/"+c.Name, route, "Container", where, c.Status, bad, false)
		if c.Stats != nil {
			b.Data[k] = values{float32(c.Stats.CPU), float32(c.Stats.Memory), -1}
		}
	}
	return b, checks
}

func (m *Monitor) evaluate(checks []check, t int64) []Alert {
	var changes []Alert
	pending := map[string]int{}
	for _, c := range checks {
		a, open := m.active[c.ID]
		if c.bad {
			if !open {
				pending[c.ID] = m.pending[c.ID] + 1
				if pending[c.ID] < 2 {
					continue
				}
				a.Since = t
				a.Key = fmt.Sprintf("%s@%d", c.ID, t)
			}
			c.Key, c.Since = a.Key, a.Since
			m.active[c.ID] = c.Alert
			if !open || a.Level != c.Level {
				changes = append(changes, c.Alert)
			}
		} else if open {
			delete(m.active, c.ID)
			a.Resolved = t
			m.resolved = append([]Alert{a}, m.resolved...)
			if len(m.resolved) > 100 {
				m.resolved = m.resolved[:100]
			}
			changes = append(changes, a)
		}
	}
	m.pending = pending
	return changes
}
