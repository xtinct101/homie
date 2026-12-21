package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLogWriterLast(t *testing.T) {
	w := &logWriter{prefix: "codex: "}
	w.Write([]byte("WARNING: something\n\x1b[31mError:\x1b[0m approval_policy = \"untrusted\" is no longer supported\n\n"))
	if got, want := w.Last(), `Error: approval_policy = "untrusted" is no longer supported`; got != want {
		t.Fatalf("Last() = %q, want %q", got, want)
	}
}

// A fake app-server that is slow to initialize and refuses anything sent
// before it, like Codex right after Homie restarts.
const slowInitServer = `#!/usr/bin/env python3
import sys, json, time
ready = False
for line in sys.stdin:
    m = json.loads(line)
    if "id" not in m:
        if m.get("method") == "initialized": ready = True
        continue
    if m["method"] == "initialize":
        time.sleep(0.5)
        print(json.dumps({"id": m["id"], "result": {"userAgent": "fake"}}), flush=True)
    elif not ready:
        print(json.dumps({"id": m["id"], "error": {"code": -32600, "message": "Not initialized"}}), flush=True)
    else:
        print(json.dumps({"id": m["id"], "result": {"thread": {"id": m["params"].get("threadId", "t")}}}), flush=True)
`

func TestCodexWaitsForInitialize(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	bin := filepath.Join(t.TempDir(), "codex")
	os.WriteFile(bin, []byte(slowInitServer), 0o755)
	c := NewCodex(bin, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.call(ctx, "thread/resume", map[string]any{"threadId": "th-1"}); err != nil {
		t.Fatalf("first call after start: %v", err)
	}
}

// This provider keeps returning Free until asked to refresh the account.
// Changing plans and signing back in must bypass both of Homie's caches.
const accountServer = `#!/usr/bin/env python3
import json, sys
plan = "free"
def send(**msg):
    print(json.dumps(msg), flush=True)
for line in sys.stdin:
    msg = json.loads(line)
    if 'id' not in msg: continue
    method, params = msg['method'], msg.get('params', {})
    result = {}
    if method == 'account/read':
        if params.get('refreshToken') and plan == 'free': plan = 'plus'
        result = {'account': {'type':'chatgpt','email':'test@example.org','planType':plan} if plan else None}
    elif method == 'model/list':
        result = {'data':[{'id':plan+'-model','displayName':plan.title()+' model','isDefault':True}]} if plan else {'data':[]}
    elif method == 'account/logout':
        plan = None
    elif method == 'account/login/start':
        plan = 'pro'
        result = {'loginId':'test','verificationUrl':'https://example.org','userCode':'DEMO'}
    send(id=msg['id'],result=result)
    if method == 'account/login/start':
        send(method='account/login/completed',params={'success':True})
`

func TestCodexAccountAndModelRefresh(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	for _, manual := range []bool{true, false} {
		dir := t.TempDir()
		bin := filepath.Join(dir, "codex")
		if err := os.WriteFile(bin, []byte(accountServer), 0755); err != nil {
			t.Fatal(err)
		}
		c := NewCodex(bin, dir)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		check := func(want string) {
			t.Helper()
			st := c.Status(ctx)
			if !st.SignedIn || st.Account != "test@example.org ("+want+")" {
				t.Fatalf("want %s, got %+v", want, st)
			}
			list, err := c.Models(ctx)
			if err != nil || len(list) != 1 || list[0].ID != want+"-model" {
				t.Fatalf("want %s models, got %+v, %v", want, list, err)
			}
		}
		check("free")
		if manual {
			c.Refresh(ctx)
		} else {
			c.mu.Lock()
			c.refreshed = time.Now().Add(-16 * time.Minute)
			c.mu.Unlock()
		}
		check("plus")
		c.dispatch(rpcMsg{Method: "account/updated"})
		c.mu.Lock()
		cached := c.models != nil
		c.mu.Unlock()
		if cached {
			t.Fatal("account/updated retained models")
		}
		check("plus")
		if err := c.Logout(ctx); err != nil {
			t.Fatal(err)
		}
		if st := c.Status(ctx); st.SignedIn || st.Account != "" {
			t.Fatal(st)
		}
		if _, err := c.Login(ctx); err != nil {
			t.Fatal(err)
		}
		for !c.Status(ctx).SignedIn && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		check("pro")
		c.mu.Lock()
		c.cmd.Process.Kill()
		c.mu.Unlock()
	}
}
