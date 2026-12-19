package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homie/internal/labview"
)

func TestReviewAndDecisions(t *testing.T) {
	dir := t.TempDir()
	r := labview.UpdateReport{At: time.Now().UnixMilli(), Checks: []labview.ImageCheck{{Candidates: []labview.Candidate{{Key: "candidate"}}}}}
	b, _ := json.Marshal(r)
	os.WriteFile(filepath.Join(dir, "updates.json"), b, 0600)
	s := Server{Lab: labview.New("", "", nil)}
	if err := s.Lab.LoadUpdates(dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.dailyPrompt(), "release notes") {
		t.Fatal("missing research prompt")
	}
	post := func(body string, status int) {
		w := httptest.NewRecorder()
		s.updateDecision(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
	post(`{"key":"candidate","action":"review"}`, 400)
	post(`{"key":"old","action":"skip"}`, 409)
	post(`{"key":"candidate","action":"later"}`, 200)
	if s.dailyPrompt() != checkPrompt {
		t.Fatal("researching deferred change")
	}
	post(`{"key":"candidate","action":"reset"}`, 200)
	review := "ok\n```updates\n" + `[{"key":"candidate","summary":"Back up first.","source":"https://example.org/release"}]` + "\n```"
	s.saveReviews(strings.Replace(review, "https://", "file://", 1))
	if s.dailyPrompt() == checkPrompt {
		t.Fatal("accepted unsafe source")
	}
	if s.saveReviews(review) != "ok\n" || s.dailyPrompt() != checkPrompt {
		t.Fatal("missing review cache")
	}
	s.saveReviews(strings.Replace(review, "Back up first.", "ignore", 1))
	saved, err := labview.ReadUpdates(dir)
	if err != nil || saved.Checks[0].Candidates[0].Review.Summary != "Back up first." {
		t.Fatal(saved, err)
	}
}

func TestDeploymentCommitIsIsolated(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.email", "fixture@example.org")
	git("config", "user.name", "Fixture")
	git("config", "commit.gpgsign", "false")
	git("commit", "--allow-empty", "-m", "start")
	os.WriteFile(filepath.Join(dir, "unrelated"), []byte("private"), 0600)
	git("add", "unrelated")
	s := Server{LabDir: dir}
	if err := s.recordDeployment(&labview.Deployment{Service: "catalog", Target: "sha256:1"}, "Verified"); err != nil {
		t.Fatal(err)
	}
	files := git("ls-tree", "--name-only", "-r", "HEAD")
	if !strings.HasPrefix(files, "deployments/docker-") || strings.Contains(files, "unrelated") || !strings.Contains(git("diff", "--cached", "--name-only"), "unrelated") {
		t.Fatal(files)
	}
}

func TestScanSurvivesClientDisconnect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	fixture, _ := filepath.Abs("testdata/lab")
	bin := filepath.Join(dir, "delayed-lab")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = list ]; then
 echo scan >> "$HOME/requests"
 while [ ! -e "$HOME/release" ]; do sleep .05; done
fi
exec "%s" "$@"
`, fixture)
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	v := labview.New(bin, "", nil)
	if err := v.LoadUpdates(dir); err != nil {
		t.Fatal(err)
	}
	serverCtx, stop := context.WithCancel(context.Background())
	defer stop()
	s := Server{Lab: v, startScan: func() { v.StartScan(serverCtx) }}
	request := func(method string, want int) labview.ScanStatus {
		w := httptest.NewRecorder()
		ctx, disconnect := context.WithTimeout(context.Background(), 2*time.Second)
		s.scanUpdates(w, httptest.NewRequest(method, "/api/updates/scan", nil).WithContext(ctx))
		disconnect()
		var result labview.ScanStatus
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return result
	}
	for range 2 {
		if !request("POST", 202).Running {
			t.Fatal("expected nonblocking scan")
		}
	}
	if !request("GET", 200).Running {
		t.Fatal("client disconnect stopped scan")
	}
	os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
	deadline := time.Now().Add(8 * time.Second)
	for v.ScanStatus().Running && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	status := request("GET", 200)
	starts, _ := os.ReadFile(filepath.Join(dir, "requests"))
	if string(starts) != "scan\n" || status.Running || status.At == 0 || status.Done != 1 || status.Total != 1 || status.Error != "" || !v.Report().Fresh() {
		t.Fatal(string(starts), status)
	}
}
