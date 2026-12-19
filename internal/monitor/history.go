// Package monitor records the lab's numeric history and incident transitions.
// One sampler writes. Readers request a single resource over a bounded range.
package monitor

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"homie/internal/labview"
)

const retention = 7 * 24 * time.Hour

type Monitor struct {
	mu       sync.RWMutex
	dir      string
	series   map[string][]Point
	active   map[string]Alert
	resolved []Alert
	pending  map[string]int
	updated  int64
	problem  string
	day      string
}

// Negative values are missing measurements, never zero usage.
type values [3]float32 // CPU %, memory %, disk %
type batch struct {
	T    int64             `json:"t"`
	Data map[string]values `json:"data"`
}
type Point struct {
	T      int64  `json:"t"`
	Values values `json:"values"`
}

type Status struct {
	Updated int64   `json:"updated"`
	Active  []Alert `json:"active"`
	History []Alert `json:"history"`
	Error   string  `json:"error,omitempty"`
}

func Open(data string) (*Monitor, error) { return open(data, true) }

// ReadStatus is the CLI fast path. Alert queries don't need to load charts.
func ReadStatus(data string) (Status, error) {
	m, err := open(data, false)
	if err != nil {
		return Status{}, err
	}
	return m.Status(), nil
}

func open(data string, loadHistory bool) (*Monitor, error) {
	dir := filepath.Join(data, "monitor")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	m := &Monitor{dir: dir, series: map[string][]Point{}, active: map[string]Alert{}, pending: map[string]int{}}
	var status Status
	if b, err := os.ReadFile(filepath.Join(dir, "alerts.json")); err == nil {
		if err = json.Unmarshal(b, &status); err != nil {
			return nil, err
		}
		m.updated = status.Updated
		for _, a := range status.Active {
			m.active[a.ID] = a
		}
		m.resolved = status.History
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if !loadHistory {
		return m, nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "????-??-??.jsonl"))
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-retention)
	for _, path := range files {
		if filepath.Base(path) < dayFile(cutoff) {
			continue
		}
		if err := m.load(path, cutoff.UnixMilli()); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func dayFile(t time.Time) string { return t.UTC().Format("2006-01-02") + ".jsonl" }
func (m *Monitor) load(path string, cutoff int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var b batch
		if json.Unmarshal(sc.Bytes(), &b) == nil && b.T >= cutoff {
			m.add(b)
		}
	}
	return sc.Err()
}
func (m *Monitor) add(b batch) {
	for k, v := range b.Data {
		m.series[k] = append(m.series[k], Point{b.T, v})
	}
}

// Record is called once per interval, independent of open browsers.
func (m *Monitor) Record(l *labview.Lab, now time.Time) ([]Alert, error) {
	b, checks := observe(l, now)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updated = b.T
	m.problem = ""
	m.add(b)
	changed := m.evaluate(checks, b.T)
	err := m.save(b, now)
	if err != nil {
		m.problem = "Could not save monitoring history: " + err.Error()
	}
	return changed, err
}

func (m *Monitor) save(b batch, now time.Time) error {
	day := dayFile(now)
	if m.day != day {
		cutoff := now.Add(-retention)
		for k, pts := range m.series {
			for len(pts) > 0 && pts[0].T < cutoff.UnixMilli() {
				pts = pts[1:]
			}
			if len(pts) == 0 {
				delete(m.series, k)
			} else {
				m.series[k] = pts
			}
		}
		files, _ := filepath.Glob(filepath.Join(m.dir, "????-??-??.jsonl"))
		for _, path := range files {
			if filepath.Base(path) < dayFile(cutoff) {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
		m.day = day
	}
	path := filepath.Join(m.dir, "alerts.json")
	js, err := json.Marshal(m.status())
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".tmp", js, 0600); err != nil {
		return err
	}
	if err = os.Rename(path+".tmp", path); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(m.dir, day), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(b)
}

func (m *Monitor) Status() Status { m.mu.RLock(); defer m.mu.RUnlock(); return m.status() }
func (m *Monitor) status() Status {
	s := Status{Updated: m.updated, History: append([]Alert{}, m.resolved...), Error: m.problem}
	for _, a := range m.active {
		s.Active = append(s.Active, a)
	}
	return s
}

func (m *Monitor) Chart(key, rng string, now time.Time) ([]Point, error) {
	d := map[string]time.Duration{"1h": time.Hour, "4h": 4 * time.Hour, "12h": 12 * time.Hour, "24h": 24 * time.Hour, "7d": retention}[rng]
	if d == 0 || strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("provide a resource key and range (1h, 4h, 12h, 24h, 7d)")
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	from := now.Add(-d).UnixMilli()
	samples := m.series[key]
	if len(samples) > 0 {
		d = min(d, now.Sub(time.UnixMilli(samples[0].T)))
	}
	step := max(int64(time.Minute/time.Millisecond), d.Milliseconds()/144)
	points := []Point{}
	var bucket int64 = -1
	for _, p := range samples {
		if p.T < from || p.T > now.UnixMilli() {
			continue
		}
		idx := (p.T - from) / step
		if idx != bucket {
			points = append(points, p)
			bucket = idx
			continue
		}
		last := &points[len(points)-1]
		for j, v := range p.Values {
			last.Values[j] = max(last.Values[j], v)
		}
	}
	return points, nil
}
