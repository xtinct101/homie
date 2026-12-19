package labview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (v *View) proxmox(ctx context.Context) (*Lab, error) {
	raw, err := v.Out(ctx, "list", "--json")
	if err != nil {
		return nil, fmt.Errorf("lab list: %w", err)
	}
	var res []map[string]any
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, fmt.Errorf("lab list: %w", err)
	}
	if len(res) == 0 {
		return nil, errors.New("empty cluster inventory")
	}
	lab := &Lab{Updated: time.Now()}
	prot := v.protected()
	for _, r := range res {
		switch str(r, "type") {
		case "node":
			lab.Nodes = append(lab.Nodes, Node{Disk: int64(num(r, "disk")), MaxDisk: int64(num(r, "maxdisk")), Name: str(r, "node"), Status: str(r, "status"), CPU: num(r, "cpu"),
				Cores: int(num(r, "maxcpu")), Mem: int64(num(r, "mem")), MaxMem: int64(num(r, "maxmem"))})
		case "storage":
			lab.Storage = append(lab.Storage, Storage{Status: str(r, "status"), Name: str(r, "storage"), Node: str(r, "node"),
				Disk: int64(num(r, "disk")), MaxDisk: int64(num(r, "maxdisk"))})
		case "lxc", "qemu":
			if num(r, "template") == 1 {
				continue
			}
			g := Guest{ID: int(num(r, "vmid")), Name: str(r, "name"), Type: str(r, "type"), Status: str(r, "status"),
				Node: str(r, "node"), CPU: num(r, "cpu"), Cores: int(num(r, "maxcpu")), Mem: int64(num(r, "mem")),
				MaxMem: int64(num(r, "maxmem")), Disk: int64(num(r, "disk")), MaxDisk: int64(num(r, "maxdisk")),
				Uptime: int64(num(r, "uptime")), Tags: str(r, "tags")}
			g.counters = ioCounters(r)
			g.Self = v.Self != "" && strings.EqualFold(g.Name, v.Self)
			g.Protected = hit(g.Name, prot) != ""
			lab.Guests = append(lab.Guests, g)
		}
	}
	sort.Slice(lab.Guests, func(i, j int) bool { return lab.Guests[i].ID < lab.Guests[j].ID })
	if len(lab.Nodes) == 0 {
		return nil, errors.New("missing node in cluster inventory")
	}
	// One refresh runs at a time. The published snapshot is immutable.
	v.mu.Lock()
	previous := v.cur
	v.mu.Unlock()
	if previous != nil {
		guestRates(lab, previous)
	}
	v.drives(ctx, lab, previous)
	v.fillIPs(ctx, lab.Guests)
	v.backups(ctx, lab)

	return lab, nil
}

func ioCounters(r map[string]any) *[4]int64 {
	var counters [4]int64
	for i, key := range []string{"netin", "netout", "diskread", "diskwrite"} {
		n, ok := r[key].(float64)
		if !ok || n < 0 {
			return nil
		}
		counters[i] = int64(n)
	}
	return &counters
}

func guestRates(l, previous *Lab) {
	seconds := l.Updated.Sub(previous.Updated).Seconds()
	if seconds < 1 || seconds > 150 || previous.Stale {
		return
	}
	old := map[int]Guest{}
	for _, g := range previous.Guests {
		old[g.ID] = g
	}
	for i := range l.Guests {
		g := &l.Guests[i]
		before := old[g.ID]
		if g.counters == nil || before.counters == nil || g.Status != "running" || before.Status != "running" || g.Uptime < before.Uptime || g.Node != before.Node || g.Name != before.Name {
			continue
		}
		var rates [4]float64
		valid := true
		for k, n := range g.counters {
			delta := n - before.counters[k]
			if delta < 0 {
				valid = false
				break
			}
			rates[k] = float64(delta) / seconds
		}
		if valid {
			g.Rates = &rates
		}
	}
}

// SMART queries can wake disks, so reuse a recent successful reading.
func (v *View) drives(ctx context.Context, l, previous *Lab) {
	for i := range l.Nodes {
		n := &l.Nodes[i]
		if n.Status != "online" {
			continue
		}
		if previous != nil {
			for _, old := range previous.Nodes {
				if old.Name == n.Name && old.DriveError == "" && time.Since(old.DrivesAt) < 10*time.Minute {
					n.Drives, n.DrivesAt = old.Drives, old.DrivesAt
				}
			}
			if !n.DrivesAt.IsZero() {
				continue
			}
		}
		read, cancel := context.WithTimeout(ctx, 8*time.Second)
		rows, err := v.pveRows(read, "/nodes/"+n.Name+"/disks/list")
		cancel()
		if err != nil || len(rows) == 0 {
			n.DriveError = "Physical drive inventory unavailable"
			continue
		}
		n.DrivesAt = time.Now()
		for _, r := range rows {
			health := strings.ToUpper(str(r, "health"))
			if health == "" {
				health = "UNKNOWN"
			}
			n.Drives = append(n.Drives, Drive{Device: str(r, "devpath"), Model: str(r, "model"), Size: int64(num(r, "size")), Health: health})
		}
	}
}

var ipRe = regexp.MustCompile(`\bip=([0-9.]+)`)

func (v *View) fillIPs(ctx context.Context, gs []Guest) {
	v.mu.Lock()
	stale := time.Since(v.ipsAt) > 10*time.Minute
	v.mu.Unlock()
	if stale {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		ips := map[int]string{}
		boot := map[int]bool{}
		for _, g := range gs {
			tool := "pct"
			if g.Type == "qemu" {
				tool = "qm"
			}
			out, err := v.Out(ctx, "ro", "node", "--", tool, "config", strconv.Itoa(g.ID))
			if err != nil {
				continue
			}
			boot[g.ID] = strings.Contains(out, "onboot: 1")
			if m := ipRe.FindStringSubmatch(out); m != nil {
				ips[g.ID] = m[1]
			} else if strings.Contains(out, "ip=dhcp") {
				ips[g.ID] = "dhcp"
			}
		}
		v.mu.Lock()
		v.ips, v.boot, v.ipsAt = ips, boot, time.Now()
		v.mu.Unlock()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range gs {
		gs[i].OnBoot = v.boot[gs[i].ID]
		gs[i].IP = v.ips[gs[i].ID]
	}
}

// Check actual backup archives. Never infer success from a configured job.
func (v *View) backups(ctx context.Context, l *Lab) {
	if time.Since(v.backupAt) > 15*time.Minute {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		latest := map[int]int64{}
		var failures []string
		jobs, err := v.pveRows(ctx, "/cluster/backup")
		if err != nil {
			failures = append(failures, "job schedule")
		}
		v.backupJobs = jobs
		for _, n := range l.Nodes {
			base := "/nodes/" + n.Name + "/storage"
			rows, err := v.pveRows(ctx, base, "--content", "backup", "--enabled", "1")
			if err != nil {
				failures = append(failures, n.Name)
				continue
			}
			for _, pool := range rows {
				name := str(pool, "storage")
				items, err := v.pveRows(ctx, base+"/"+name+"/content", "--content", "backup")
				if err != nil {
					failures = append(failures, name)
					continue
				}
				for _, item := range items {
					id := int(num(item, "vmid"))
					latest[id] = max(latest[id], int64(num(item, "ctime"))*1000)
				}
			}
		}
		v.backupAt = time.Now()
		v.backup = latest
		v.backupError = ""
		if len(failures) > 0 {
			v.backupError = "Could not list backups on " + strings.Join(failures, ", ")
		}
	}
	l.BackupAt, l.BackupError = v.backupAt, v.backupError
	if l.BackupError != "" {
		l.Errors = append(l.Errors, l.BackupError)
	}
	for i, g := range l.Guests {
		l.Guests[i].Backup = v.backup[g.ID]
		l.Guests[i].DailyBackup = dailyBackup(v.backupJobs, g)
	}
}

func (v *View) pveRows(ctx context.Context, args ...string) ([]map[string]any, error) {
	cmd := append([]string{"ro", "node", "--", "pvesh", "get"}, args...)
	out, err := v.Out(ctx, append(cmd, "--output-format", "json")...)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	err = json.Unmarshal([]byte(out), &rows)
	return rows, err
}

// Only assign a daily deadline when the schedule and membership are clear.
// Other schedules still show their latest observed archive.
var dailySchedule = regexp.MustCompile(`^(daily|([0-9]|[01][0-9]|2[0-3]):[0-5][0-9])$`)

func dailyBackup(jobs []map[string]any, g Guest) bool {
	contains := func(list string) bool {
		for _, v := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
			if v == strconv.Itoa(g.ID) {
				return true
			}
		}
		return false
	}
	for _, j := range jobs {
		if num(j, "enabled") != 1 || !dailySchedule.MatchString(str(j, "schedule")) || str(j, "pool") != "" {
			continue
		}
		if node := str(j, "node"); node != "" && node != g.Node {
			continue
		}
		if !contains(str(j, "exclude")) && (num(j, "all") == 1 || contains(str(j, "vmid"))) {
			return true
		}
	}
	return false
}
