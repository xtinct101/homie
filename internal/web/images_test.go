package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homie/internal/agent"
	"homie/internal/store"
)

func screenshot(t *testing.T, width int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 5))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestChatImageValidation(t *testing.T) {
	pngBytes := screenshot(t, 20)
	for name, images := range map[string][][]byte{
		"invalid":   {[]byte("not an image")},
		"truncated": {pngBytes[:len(pngBytes)-8]},
		"too many":  {pngBytes, pngBytes, pngBytes, pngBytes, pngBytes},
		"too wide":  {screenshot(t, 2049)},
		"too large": {append(pngBytes, make([]byte, 2<<20)...)},
	} {
		t.Run(name, func(t *testing.T) {
			body, _ := json.Marshal(chatInput{Images: images})
			req := httptest.NewRequest("POST", "/", bytes.NewReader(body))
			w := httptest.NewRecorder()
			if readChat(w, req, &chatInput{}) || w.Code != 400 {
				t.Fatalf("got %d", w.Code)
			}
		})
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat(" ", (12<<20)+1)))
	w := httptest.NewRecorder()
	if readChat(w, req, &chatInput{}) || w.Code != 413 {
		t.Fatal(w.Code)
	}
}

type imageRuntime struct {
	agent.Runtime
	sent chan agent.Message
}

func (rt imageRuntime) Name() string { return "codex" }
func (rt imageRuntime) Run(ctx context.Context, turn *agent.Turn) error {
	rt.sent <- turn.Message
	return nil
}

func TestConversationImages(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := imageRuntime{sent: make(chan agent.Message, 2)}
	s := &Server{Store: st, Agents: agent.NewManager(st, nil, rt)}
	h := s.Handler()
	request := func(method, path string, body []byte, authed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("X-Homie", "1")
		if authed {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: s.sign(time.Now().Add(time.Hour).Unix())})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	data := screenshot(t, 10)
	body, _ := json.Marshal(chatInput{Model: "test", Images: [][]byte{data}})
	const root = "/api/conversations"
	if w := request("POST", root, body, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := request("POST", root, body, true)
	var c store.Conv
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	path := root + "/" + c.ID
	var imagePath string
	for _, caption := range []string{"", "look here"} {
		if caption != "" {
			body, _ = json.Marshal(chatInput{Text: caption, Images: [][]byte{data}})
			if w = request("POST", path+"/messages", body, true); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		select {
		case msg := <-rt.sent:
			if msg.Text != caption || len(msg.Images) != 1 || !bytes.Equal(msg.Images[0].Data, data) {
				t.Fatal("missing message or image")
			}
			imagePath = path + "/images/" + msg.Images[0].ID
		case <-time.After(2 * time.Second):
			t.Fatal("image never reached the agent")
		}
		deadline := time.Now().Add(2 * time.Second)
		for s.Agents.Busy() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if s.Agents.Busy() {
			t.Fatal("turn did not finish")
		}
	}
	events, err := st.Events(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	var users int
	for _, raw := range events {
		if bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(data))) {
			t.Fatal("image bytes in history")
		}
		var ev agent.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Type == "user" {
			users++
			if len(ev.Images) != 1 {
				t.Fatal("missing image ID")
			}
		}
	}
	if users != 2 {
		t.Fatal(users)
	}
	if request("GET", imagePath, nil, false).Code != 401 {
		t.Fatal("image visible without sign-in")
	}
	other, _ := st.NewConv("other", "codex", "", "")
	if request("GET", strings.Replace(imagePath, c.ID, other.ID, 1), nil, true).Code != 404 {
		t.Fatal("image returned for another chat")
	}
	if w = request("GET", imagePath, nil, true); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal("image not restored")
	}
	if w = request("DELETE", path, nil, true); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), "conversations", c.ID+".images")); !os.IsNotExist(err) {
		t.Fatal("orphaned image folder")
	}
	if request("GET", imagePath, nil, true).Code != 404 {
		t.Fatal("deleted image still visible")
	}
}
