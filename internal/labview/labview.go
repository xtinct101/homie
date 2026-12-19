// Package labview reads the lab for the admin pages (guests, stacks, Docker
// containers) and runs their buttons, all through the `lab` command, so the
// web app and the agent reach the lab the same way.
package labview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homie/internal/registry"
)

type Drive struct {
	Device string `json:"device"`
	Model  string `json:"model"`
	Health string `json:"health"`
	Size   int64  `json:"size"`
}

type Node struct {
	Disk       int64     `json:"disk"`
	MaxDisk    int64     `json:"maxdisk"`
	Drives     []Drive   `json:"drives,omitempty"`
	DriveError string    `json:"drive_error,omitempty"`
	DrivesAt   time.Time `json:"drives_at"`

	Name    string  `json:"name"`
	Status  string  `json:"status"`
	CPU     float64 `json:"cpu"`
	Cores   int     `json:"cores"`
	Mem     int64   `json:"mem"`
	MaxMem  int64   `json:"maxmem"`
	Version string  `json:"version,omitempty"`
}

type Storage struct {
	Status  string `json:"status"`
	Name    string `json:"name"`
	Node    string `json:"node"`
	Disk    int64  `json:"disk"`
	MaxDisk int64  `json:"maxdisk"`
}

// Cumulative network receive/transmit and disk read/write bytes in Proxmox order.
type Guest struct {
	counters *[4]int64
	Rates    *[4]float64 `json:"rates,omitempty"`

	StatsError  string  `json:"stats_error,omitempty"`
	DockerError string  `json:"docker_error,omitempty"`
	Backup      int64   `json:"backup,omitempty"`
	DailyBackup bool    `json:"daily_backup,omitempty"`
	OnBoot      bool    `json:"onboot,omitempty"`
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	Type        string  `json:"type"` // lxc or qemu
	Status      string  `json:"status"`
	Node        string  `json:"node"`
	CPU         float64 `json:"cpu"` // 0..1 of its cores
	Cores       int     `json:"cores"`
	Mem         int64   `json:"mem"`
	MaxMem      int64   `json:"maxmem"`
	Disk        int64   `json:"disk"`
	MaxDisk     int64   `json:"maxdisk"`
	Uptime      int64   `json:"uptime"`
	IP          string  `json:"ip,omitempty"`
	Tags        string  `json:"tags,omitempty"`
	Docker      bool    `json:"docker"`
	Apps        int     `json:"apps"`
	Protected   bool    `json:"protected,omitempty"`
	Self        bool    `json:"self,omitempty"` // Homie runs here
}

type Stack struct {
	Name      string   `json:"name"`
	GuestID   int      `json:"guest_id"`
	Guest     string   `json:"guest"`
	Status    string   `json:"status"`
	Files     []string `json:"files"`
	Dir       string   `json:"dir"`
	Running   int      `json:"running"`
	Total     int      `json:"total"`
	Updates   int      `json:"updates"`
	Protected bool     `json:"protected,omitempty"`
}

type Container struct {
	ID        string `json:"id"`
	Health    string `json:"health,omitempty"`
	Ports     string `json:"ports,omitempty"`
	Stats     *Stats `json:"stats,omitempty"`
	Restarts  *int   `json:"restarts,omitempty"`
	Checked   bool   `json:"checked"`
	Name      string `json:"name"`
	GuestID   int    `json:"guest_id"`
	Guest     string `json:"guest"`
	Stack     string `json:"stack,omitempty"`
	Service   string `json:"service,omitempty"`
	Image     string `json:"image"`
	State     string `json:"state"`  // running, restarting, exited...
	Status    string `json:"status"` // "Up 3 hours (healthy)"
	Update    bool   `json:"update,omitempty"`
	Protected bool   `json:"protected,omitempty"`
}

// Lab is a snapshot of everything the admin pages show.
type Lab struct {
	Scan        UpdateReport `json:"scan"`
	Stale       bool         `json:"stale,omitempty"`
	BackupError string       `json:"backup_error,omitempty"`
	BackupAt    time.Time    `json:"backup_at"`
	Nodes       []Node       `json:"nodes"`
	Storage     []Storage    `json:"storage"`
	Guests      []Guest      `json:"guests"`
	Stacks      []Stack      `json:"stacks"`
	Containers  []Container  `json:"containers"`
	Updated     time.Time    `json:"updated"`
	Errors      []string     `json:"errors,omitempty"`
}

type View struct {
	Bin       string // the lab command
	Self      string // this guest's hostname
	Protected func() []string

	mu          sync.Mutex
	cur         *Lab
	attempted   time.Time
	backupAt    time.Time
	backupError string
	backup      map[int]int64
	backupJobs  []map[string]any
	boot        map[int]bool
	loading     chan struct{}
	ips         map[int]string
	ipsAt       time.Time
	updates     UpdateReport
	updateDir   string
	saved       map[string]savedDecision
	scan        ScanStatus
	reg         imageRegistry
}

func New(bin, self string, protected func() []string) *View {
	if bin == "" {
		bin = "lab"
	}
	return &View{Bin: bin, Self: self, Protected: protected, ips: map[int]string{}, reg: &registry.Client{}}
}

// Get returns the cached snapshot, refreshing it when older than maxAge.
func (v *View) Get(ctx context.Context, maxAge time.Duration) (*Lab, error) {
	v.mu.Lock()
	cur := v.cur
	if cur != nil && time.Since(v.attempted) < maxAge {
		v.mu.Unlock()
		return cur, nil
	}
	ch := v.loading
	if ch == nil {
		ch = make(chan struct{})
		v.loading = ch
		go v.refresh(ch)
	}
	v.mu.Unlock()
	select {
	case <-ch:
	case <-ctx.Done():
		if cur != nil {
			return cur, nil
		}
		return nil, ctx.Err()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cur == nil {
		return nil, errors.New("couldn't read the lab")
	}
	return v.cur, nil
}

// Forget drops the snapshot so the next Get reads the lab again.
func (v *View) Forget() {
	v.mu.Lock()
	v.attempted = time.Time{}
	v.mu.Unlock()
}

func (v *View) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	lab, err := v.read(ctx)
	v.mu.Lock()
	v.attempted = time.Now()
	if err != nil {
		log.Printf("lab: %v", err)
		if v.cur != nil {
			old := *v.cur
			old.Errors = []string{err.Error()}
			old.Stale = true
			v.cur = &old
		} else {
			v.cur = &Lab{Errors: []string{err.Error()}, Stale: true}
		}
	} else {
		v.attachUpdates(lab)
		v.cur = lab
	}
	v.loading = nil
	v.mu.Unlock()
	close(done)
}

// Out runs `lab args...` and returns its output.
func (v *View) Out(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, v.Bin, args...)
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

func (v *View) read(ctx context.Context) (*Lab, error) {
	lab, err := v.proxmox(ctx)
	if err != nil {
		return nil, err
	}
	limit := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range lab.Guests {
		g := &lab.Guests[i]
		if g.Status != "running" {
			continue
		}
		limit <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-limit }()
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			stacks, ctrs, err := v.docker(ctx, *g)
			var statsErr error
			if err == nil && len(ctrs) > 0 {
				statsErr = v.stats(ctx, g.ID, ctrs)
			}
			mu.Lock()
			defer mu.Unlock()
			if statsErr != nil {
				g.StatsError = statsErr.Error()
				lab.Errors = append(lab.Errors, g.Name+": "+statsErr.Error())
			}
			if err != nil {
				if !errors.Is(err, errNoDocker) {
					g.DockerError = err.Error()
					lab.Errors = append(lab.Errors, fmt.Sprintf("%s: %v", g.Name, err))
				}
				if ctrs == nil {
					return
				}
			}
			g.Docker = true
			g.Apps = len(ctrs)
			for _, c := range ctrs {
				if c.Protected {
					g.Protected = true
				}
			}
			lab.Stacks = append(lab.Stacks, stacks...)
			lab.Containers = append(lab.Containers, ctrs...)
		}()
	}
	wg.Wait()
	sort.Slice(lab.Stacks, func(i, j int) bool {
		if lab.Stacks[i].GuestID != lab.Stacks[j].GuestID {
			return lab.Stacks[i].GuestID < lab.Stacks[j].GuestID
		}
		return lab.Stacks[i].Name < lab.Stacks[j].Name
	})
	sort.Slice(lab.Containers, func(i, j int) bool {
		a, b := lab.Containers[i], lab.Containers[j]
		if a.GuestID != b.GuestID {
			return a.GuestID < b.GuestID
		}
		return a.Name < b.Name
	})
	return lab, nil
}

func (v *View) protected() []string {
	if v.Protected == nil {
		return nil
	}
	return v.Protected()
}

func hit(s string, names []string) string {
	low := strings.ToLower(s)
	for _, n := range names {
		if n != "" && low != "" && strings.Contains(low, strings.ToLower(n)) {
			return n
		}
	}
	return ""
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) float64 {
	switch x := m[k].(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}
