package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"homie/internal/store"
)

func TestAutoModeAsksOnlyForRisky(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, testPolicy(t))
	c, _ := st.NewConv("t", "codex", "chat", "")
	st.EditConv(c.ID, func(c *store.Conv) { c.Mode = "auto" })

	ev := Event{Type: "approval", ID: "a1", Kind: "command", Title: "lab ro media -- cat /x/.env", Secret: "reads /x/.env"}
	if d := m.ask(context.Background(), c.ID, ev, false); d.Action != "approve" {
		t.Fatalf("secret read in Auto: got %v", d.Action)
	}

	// Risky still waits for a person.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	ev = Event{Type: "approval", ID: "a2", Kind: "command", Title: "lab run node -- pct reboot 110", Risky: "reboots"}
	if d := m.ask(ctx, c.ID, ev, false); d.Action != "deny" {
		t.Fatalf("risky in Auto ran without asking: %v", d.Action)
	}

	// Ask mode stops for secret reads.
	st.EditConv(c.ID, func(c *store.Conv) { c.Mode = "ask" })
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	ev = Event{Type: "approval", ID: "a3", Kind: "command", Title: "cat /x/.env", Secret: "reads /x/.env"}
	if d := m.ask(ctx2, c.ID, ev, false); d.Action != "deny" {
		t.Fatalf("secret read in Ask ran without asking: %v", d.Action)
	}
}

func TestFullAccessAsksOnlyForDeletionsAndProtected(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	m := NewManager(st, testPolicy(t))
	c, _ := st.NewConv("t", "codex", "chat", "")
	st.EditConv(c.ID, func(c *store.Conv) { c.Mode = "full" })
	ev := Event{Type: "approval", ID: "a1", Kind: "command", Title: "lab run node -- pct reboot 110", Risky: "reboots"}
	if d := m.ask(context.Background(), c.ID, ev, false); d.Action != "approve" {
		t.Fatalf("risky step in Full access: %v", d.Action)
	}
	for _, ev := range []Event{
		{Type: "approval", ID: "a2", Kind: "command", Title: "rm -rf /x", Danger: "deletes folders"},
		{Type: "approval", ID: "a3", Kind: "command", Title: "lab run dev -- docker restart payments-live", Protected: "payments-live"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		if d := m.ask(ctx, c.ID, ev, false); d.Action != "deny" {
			t.Errorf("%s ran without asking in Full access", ev.Title)
		}
		cancel()
	}
}

func TestDestructive(t *testing.T) {
	p := testPolicy(t)
	for _, c := range []string{"rm -rf /home/x/old", "lab run node -- pct rollback 110 snap", "lab run media -- docker system prune -af", "git reset --hard HEAD~1", "python3 - <<'PY'\nimport os; os.system('rm -rf /x')\nPY"} {
		if p.Destructive(c) == "" {
			t.Errorf("%q should be destructive", c)
		}
	}
	for _, c := range []string{"lab run node -- pct reboot 110", "lab run node -- pvesh set /nodes/x/lxc/110/firewall/rules/4 --dport 80", "grep -r 'rm -rf' notes", "cat > notes/x.md <<'EOF'\nnever rm -rf\nEOF"} {
		if why := p.Destructive(c); why != "" {
			t.Errorf("%q flagged: %s", c, why)
		}
	}
}

// fakeRT runs a turn until released and records what it was given.
type fakeRT struct {
	release chan struct{}
	got     chan string
	steer   bool
}

func (f *fakeRT) Name() string                            { return "fake" }
func (f *fakeRT) Status(context.Context) Status           { return Status{} }
func (f *fakeRT) Models(context.Context) ([]Model, error) { return nil, nil }
func (f *fakeRT) Run(ctx context.Context, t *Turn) error {
	if f.steer {
		t.SetSteer(func(msg Message) error { f.got <- "steer:" + msg.Text; return nil })
		defer t.SetSteer(nil)
	}
	f.got <- "run:" + t.Text
	select {
	case <-f.release:
	case <-ctx.Done():
	}
	return nil
}

func TestSendWhileRunning(t *testing.T) {
	for _, steer := range []bool{true, false} {
		st, _ := store.Open(t.TempDir())
		rt := &fakeRT{release: make(chan struct{}), got: make(chan string, 10), steer: steer}
		m := NewManager(st, testPolicy(t), rt)
		c, _ := st.NewConv("t", "fake", "chat", "")
		if err := m.Send(c.ID, "first", false); err != nil {
			t.Fatal(err)
		}
		if g := <-rt.got; g != "run:first" {
			t.Fatalf("got %q", g)
		}
		if err := m.Send(c.ID, "yes, add the daily check", false); err != nil {
			t.Fatalf("send while running: %v", err)
		}
		if steer {
			if g := <-rt.got; g != "steer:yes, add the daily check" {
				t.Fatalf("got %q", g)
			}
			close(rt.release)
			waitIdle(t, m, c.ID)
			continue
		}
		// No steering: it runs as the next turn.
		rt.release <- struct{}{}
		select {
		case g := <-rt.got:
			if g != "run:yes, add the daily check" {
				t.Fatalf("got %q", g)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("queued message never ran")
		}
		close(rt.release)
		waitIdle(t, m, c.ID)
	}
}

func waitIdle(t *testing.T, m *Manager, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	m.Wait(ctx, id)
	time.Sleep(50 * time.Millisecond) // the last events are written after the turn ends
}

func TestConcurrentEventsSurviveRestart(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	m := NewManager(st, testPolicy(t))
	c, _ := st.NewConv("events", "fake", "", "")
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				m.Emit(c.ID, Event{Type: "text", Text: "sample"})
			}
		}()
	}
	wg.Wait()
	reopened, err := store.Open(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	events, err := reopened.Events(c.ID)
	if err != nil || len(events) != 100 || reopened.Conv(c.ID).Seq != 100 {
		t.Fatalf("reopened %d events: %v", len(events), err)
	}
	for i, line := range events {
		var ev Event
		if json.Unmarshal(line, &ev) != nil || ev.Seq != int64(i+1) {
			t.Fatalf("bad event %d: %s", i, line)
		}
	}
}

func TestReadOnlyOverridesPriorApprovalAndStopClearsQueue(t *testing.T) {
	st, _ := store.Open(t.TempDir())
	rt := &fakeRT{release: make(chan struct{}), got: make(chan string, 4)}
	m := NewManager(st, testPolicy(t), rt)
	c, _ := st.NewConv("review", "fake", "", "")
	if err := m.Send(c.ID, "first", false); err != nil {
		t.Fatal(err)
	}
	<-rt.got
	turn := m.get(c.ID).turn
	cmd := "lab run example -- docker restart example"
	turn.Allow(cmd)
	st.EditConv(c.ID, func(c *store.Conv) { c.Mode = "read" })
	d, _ := decideCommand(context.Background(), turn, "change", cmd, "")
	if d.Action != "deny" {
		t.Fatal("read-only allowed a cached approval")
	}
	if err := m.Send(c.ID, "queued", false); err != nil {
		t.Fatal(err)
	}
	m.Stop(c.ID)
	waitIdle(t, m, c.ID)
	close(rt.release)
	if len(rt.got) > 0 {
		t.Fatal("queued message ran after stop")
	}
}
