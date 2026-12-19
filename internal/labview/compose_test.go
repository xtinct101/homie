package labview

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestComposeSource(t *testing.T) {
	v := New("", "", func() []string { return []string{"important"} })
	dir := t.TempDir()
	file := filepath.Join(dir, "my compose.yml")
	s := &Stack{GuestID: 110, Name: "media", Dir: dir, Files: []string{file, filepath.Join(dir, "override.yml")}}
	content := "services:\n  important:\n    image: local\n"
	a := Action{Do: "save", File: "/unrelated/file.yml", Revision: Digest("before"), Content: &content}
	if _, err := v.composePlan(&Plan{}, s, a, ""); err == nil {
		t.Fatal("accepted unrelated file")
	}
	a.File = file
	p, err := v.composePlan(&Plan{}, s, a, "")
	if err != nil || p.Protected != "important" || strings.Contains(p.Command, content) || strings.Contains(strings.Join(p.args, " "), content) {
		t.Fatal(p, err)
	}
	if !strings.Contains(p.Command, "override.yml") {
		t.Fatal("lost additional files")
	}
}

func TestComposeReplace(t *testing.T) {
	// Exercise the generated guest script with a fake Compose validator.
	dir := t.TempDir()
	file := filepath.Join(dir, "my compose.yml")
	if err := os.WriteFile(file, []byte("original"), 0640); err != nil {
		t.Fatal(err)
	}
	writeTool := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+src), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeTool("docker", `test "$1" = compose && test "$6" = config && test "$7" = --quiet || exit 2
grep -q '^services:' "$5"`)
	if runtime.GOOS == "darwin" {
		writeTool("flock", "exit 0")
		writeTool("chmod", `/bin/chmod 640 "$2"`)
		writeTool("chown", "exit 0")
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	v := New("", "", nil)
	s := &Stack{Name: "media", GuestID: 110, Dir: dir, Files: []string{file}}
	save := func(current, content string, want int) {
		p, err := v.composePlan(&Plan{}, s, Action{Do: "save", File: file, Revision: Digest(current), Content: &content}, "")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", p.args[len(p.args)-1])
		cmd.Stdin = strings.NewReader(content)
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("want exit %d, got %v: %s", want, err, out)
		}
	}
	save("stale", "services: {}", 42)
	save("original", "invalid", 44)
	save("original", "services: {}", 0)
	save("original", "services: {changed: {}}", 42)
	b, _ := os.ReadFile(file)
	old, _ := filepath.Glob(file + ".bak.*")
	tmp, _ := filepath.Glob(file + ".homie.*")
	if string(b) != "services: {}" || len(old) != 1 || len(tmp) != 0 {
		t.Fatal(string(b), old, tmp)
	}
	before, _ := os.ReadFile(old[0])
	info, _ := os.Stat(old[0])
	if string(before) != "original" || info.Mode().Perm() != 0600 {
		t.Fatal("missing private backup")
	}
}
