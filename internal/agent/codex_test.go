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
