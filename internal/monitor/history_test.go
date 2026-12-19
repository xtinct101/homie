package monitor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"homie/internal/labview"
)

func TestHistoryAndRecovery(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-5 * time.Minute)
	old := filepath.Join(m.dir, dayFile(now.Add(-9*24*time.Hour)))
	os.WriteFile(old, []byte("expired"), 0600)
	l := &labview.Lab{Guests: []labview.Guest{{ID: 1, Name: "guest", Status: "running", CPU: .33, Disk: 94, MaxDisk: 100}},
		Containers: []labview.Container{{ID: "abc", GuestID: 1, State: "running", Health: "unhealthy", Stats: &labview.Stats{CPU: 124, Memory: 19}}}}
	sample := func(l *labview.Lab, n int) []Alert {
		a, err := m.Record(l, now)
		if err != nil || len(a) != n {
			t.Fatalf("want %d transitions: %+v %v", n, a, err)
		}
		now = now.Add(time.Minute)
		return a
	}
	sample(l, 0)
	sample(l, 2)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired file retained")
	}
	m, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sample(l, 0)
	sample(&labview.Lab{Stale: true}, 0)
	if len(m.Status().Active) != 2 {
		t.Fatal("resolved missing data")
	}
	l.Guests[0].Disk = 10
	l.Containers[0].Health = "healthy"
	sample(l, 2)
	if len(m.Status().History) != 2 || len(m.Status().Active) != 0 {
		t.Fatal(m.Status())
	}
	pts, err := m.Chart("guest/1", "1h", now)
	if err != nil || len(pts) != 4 || pts[0].Values[2] != 94 || pts[0].Values[1] != -1 {
		t.Fatal(pts, err)
	}
	pts, _ = m.Chart("container/1/abc", "24h", now)
	if len(pts) == 0 || pts[0].Values[0] != 124 {
		t.Fatal(pts)
	}
	if _, err = m.Chart("guest/1", "3d", now); err == nil {
		t.Fatal("invalid range accepted")
	}
}

func TestPeaksAndRetention(t *testing.T) {
	m, _ := Open(t.TempDir())
	now := time.Now()
	for i := 0; i < 12000; i++ {
		v := float32(30)
		if i == 327 {
			v = 98
		}
		m.add(batch{now.Add(time.Duration(i-12000) * time.Minute).UnixMilli(), map[string]values{"g": {v, 0, 0}}})
	}
	m.add(batch{now.UnixMilli(), map[string]values{"g": {71, 0, 0}}})
	pts, _ := m.Chart("g", "7d", now)
	if len(pts) > 145 || pts[0].T < now.Add(-retention).UnixMilli() {
		t.Fatal(len(pts))
	}
	var peak float32
	for _, p := range pts {
		peak = max(peak, p.Values[0])
	}
	if peak != 71 {
		t.Fatalf("outside range or lost peak: %v", peak)
	}
}

func TestPhysicalDrives(t *testing.T) {
	m, _ := Open(t.TempDir())
	now := time.Now()
	n := labview.Node{Name: "pve", Status: "online", Disk: 10, MaxDisk: 100, Drives: []labview.Drive{{Device: "/dev/sda", Health: "FAILED"}}}
	l := &labview.Lab{Nodes: []labview.Node{n}}
	for i, h := range []string{"FAILED", "FAILED", "UNKNOWN", "PASSED"} {
		l.Nodes[0].Drives[0].Health = h
		changes, err := m.Record(l, now.Add(time.Duration(i)*time.Minute))
		if err != nil || len(changes) != i%2 || (len(changes) > 0 && changes[0].Kind != "SMART") {
			t.Fatal(h, err, changes)
		}
	}
	pts, _ := m.Chart("node/pve", "1h", now.Add(4*time.Minute))
	if len(pts) == 0 || pts[0].Values[2] != 10 {
		t.Fatal(pts)
	}
}
