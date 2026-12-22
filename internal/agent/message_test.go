package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"homie/internal/store"
)

func TestProviderImageInput(t *testing.T) {
	data := []byte("\x89PNG\r\n\x1a\n")
	encoded := base64.StdEncoding.EncodeToString(data)
	msg := Message{Text: "check this", Images: []store.Image{{ID: "one", Data: data}}}
	for _, initial := range []bool{true, false} {
		codex := msg.codexInput(initial)
		if len(codex) != 2 || codex[1]["type"] != "image" || codex[1]["url"] != "data:image/png;base64,"+encoded {
			t.Fatal(codex)
		}
		claude := msg.claudeContent(initial).([]map[string]any)
		source := claude[0]["source"].(map[string]string)
		if source["type"] != "base64" || source["data"] != encoded || source["media_type"] != "image/png" {
			t.Fatal(claude)
		}
		for _, part := range []any{claude[1]["text"], codex[0]["text"]} {
			text := part.(string)
			if !strings.Contains(text, msg.Text) || strings.Contains(text, Capabilities) != initial {
				t.Fatal(text)
			}
		}
	}
	if got := (Message{Text: "hello"}).claudeContent(false); got != "hello" {
		t.Fatal(got)
	}
}

type pictureRuntime struct {
	Runtime
	got     chan Message
	release chan struct{}
	steer   bool
}

func (rt pictureRuntime) Name() string { return "pictures" }
func (rt pictureRuntime) Run(ctx context.Context, turn *Turn) error {
	if rt.steer {
		turn.SetSteer(func(m Message) error { rt.got <- m; return nil })
	}
	rt.got <- turn.Message
	select {
	case <-ctx.Done():
	case <-rt.release:
	}
	return nil
}

func TestImagesWhileRunning(t *testing.T) {
	for _, steer := range []bool{false, true} {
		st, _ := store.Open(t.TempDir())
		rt := pictureRuntime{got: make(chan Message, 4), release: make(chan struct{}), steer: steer}
		m := NewManager(st, nil, rt)
		c, _ := st.NewConv("chat", rt.Name(), "", "")
		if err := m.Send(c.ID, "initial", false); err != nil {
			t.Fatal(err)
		}
		<-rt.got
		for _, id := range []string{"first", "second"} {
			if err := m.SendMessage(c.ID, Message{Text: id, Images: []store.Image{{ID: id}}}); err != nil {
				t.Fatal(err)
			}
		}
		close(rt.release)
		for _, id := range []string{"first", "second"} {
			select {
			case got := <-rt.got:
				if got.Text != id || len(got.Images) != 1 || got.Images[0].ID != id {
					t.Fatal(got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("missing image follow-up")
			}
		}
		waitIdle(t, m, c.ID)
		events, _ := st.Events(c.ID)
		var users int
		for _, raw := range events {
			var ev Event
			if json.Unmarshal(raw, &ev) == nil && ev.Type == "user" {
				users++
			}
		}
		if users != 3 {
			t.Fatalf("expected three user messages, got %d", users)
		}
	}
}
