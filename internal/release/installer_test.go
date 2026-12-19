package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func bundle(t *testing.T, entries ...string) string {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	for _, name := range entries {
		body := "example"
		if name == "VERSION" {
			body = "v0.1.5\n"
		}
		h := &tar.Header{Name: "homie-v0.1.5-linux-amd64/" + name, Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if name == "link" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = "../homie"
			h.Size = 0
			body = ""
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func TestRejectInvalidBundles(t *testing.T) {
	for _, names := range [][]string{
		{"homie", "VERSION"}, {"homie", "VERSION", "lab", "lab"}, {"homie", "VERSION", "lab", "link"},
		{"homie", "VERSION", "lab", "../outside"}, {"homie", "VERSION", "lab", "unexpected"},
	} {
		dir := t.TempDir()
		if unpack(strings.NewReader(bundle(t, names...)), dir, "homie-v0.1.5-linux-amd64", "v0.1.5") == nil {
			t.Fatal(names)
		}
	}
	if unpack(strings.NewReader(bundle(t, "homie", "VERSION", "lab")), t.TempDir(), "homie-v0.1.5-linux-amd64", "v0.1.6") == nil {
		t.Fatal("wrong version")
	}
}

func TestInstallWorker(t *testing.T) {
	body := bundle(t, "homie", "lab", "VERSION", "replace.sh", "transfer.sh", "update.sh", "SHA256SUMS")
	r := Request{Version: "v0.1.5", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}
	for _, v := range []string{"v0.1.5", "v0.1.6", "dev", ""} {
		if r.valid(v) {
			t.Fatalf("invalid starting version %s", v)
		}
	}
	for _, mode := range []string{"success", "moved", "damaged", "rollback", "failed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			// Keep Unix socket paths below platform length limits.
			socketDir, err := os.MkdirTemp("/tmp", "homie-test-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(socketDir)
			i := Installer{filepath.Join(socketDir, "job.sock"), filepath.Join(dir, "status.json")}
			listener, err := net.Listen("unix", i.socket)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if !i.Enabled() {
				t.Fatal("worker missing")
			}
			c := New(dir, "v0.1.4")
			c.client.Transport = transport(func(req *http.Request) *http.Response {
				if req.Header.Get("Authorization") != "" {
					t.Error("worker sent credentials")
				}
				switch req.URL.Host {
				case "api.github.com":
					digest := r.Digest
					if mode == "moved" {
						digest = "sha256:" + strings.Repeat("a", 64)
					}
					return reply(200, fmt.Sprintf(`[{"tag_name":"v0.1.5","published_at":"now","assets":[{"name":"homie-v0.1.5-linux-amd64.tar.gz","digest":"%s"}]}]`, digest))
				case "github.com":
					if mode == "moved" || req.URL.String() != downloads+"/download/v0.1.5/homie-v0.1.5-linux-amd64.tar.gz" {
						t.Error(req.URL)
					}
					if mode == "damaged" {
						return reply(200, "corrupt")
					}
					return reply(200, body)
				default:
					t.Error(req.URL)
					return reply(404, "")
				}
			})
			want := "failed"
			script := "exit 1"
			switch mode {
			case "success", "moved", "damaged":
				if mode == "success" {
					want = "complete"
				}
				script = `test "$1" = --worker && test "$2" = v0.1.4 && test -f homie && test -f lab && test ! -e replace.sh && echo "Homie v0.1.5 is running."`
			case "rollback":
				want = "rollback"
				script = `echo "Verified v0.1.4 after rollback.";exit 1`
			}
			done := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				done <- c.runWorker(conn, "v0.1.4", i.state, script)
			}()
			job, err := i.Start(r)
			if err != nil || !job.Active() {
				t.Fatal(job, err)
			}
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			if last := i.Last(); last.Phase != want || last.Version != r.Version || last.Active() {
				t.Fatal(last)
			}
			if files, _ := os.ReadDir(dir); len(files) != 1 {
				t.Fatal("left staging files", files)
			}
		})
	}
}

func TestInterruptedInstall(t *testing.T) {
	i := Installer{state: filepath.Join(t.TempDir(), "job")}
	if err := saveJob(i.state, Job{Phase: "install", Updated: time.Now().Add(-time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if i.Last().Phase != "failed" {
		t.Fatal("abandoned job is still active")
	}
}

func TestWorkerReadinessDoesNotInstall(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "status.json")
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- new(Checker).runWorker(server, "v0.1.4", state, "exit 1") }()
	if _, err := client.Write([]byte(`{"probe":true}`)); err != nil {
		t.Fatal(err)
	}
	var job Job
	if err := json.NewDecoder(client).Decode(&job); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || job.Phase != "ready" || job.Version != "v0.1.4" {
		t.Fatal(job, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("probe changed installation state", files, err)
	}
}

func TestRefreshAfterUpgrade(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "homie-release.json"), []byte(`{"installed":"v0.1.2","latest":"v0.1.3","checked":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	if New(dir, "v0.1.2").Status().Checked != 123 || New(dir, "v0.1.4").Status().Checked != 0 {
		t.Fatal("wrong refresh schedule")
	}
}
