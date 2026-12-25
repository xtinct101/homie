package labview

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The guest runs grep with this pattern and deploy.py checks the result
// again; tests/test_deploy.py reads the same cases.
func TestIncludeForms(t *testing.T) {
	b, err := os.ReadFile("../../tests/compose_includes.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string][]string
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	find := func(text string) string {
		cmd := exec.Command("grep", "-E", includePattern("app"))
		cmd.Stdin = strings.NewReader(text)
		out, _ := cmd.Output() // exits 1 without a match
		return includedFile(string(out), "app")
	}
	for _, text := range cases["listed"] {
		if got := find(text); got != "compose/app.yml" {
			t.Errorf("%q: got %q", text, got)
		}
	}
	for _, text := range cases["not_listed"] {
		if got := find(text); got != "" {
			t.Errorf("%q: got %q", text, got)
		}
	}
	if got := find("include:\n  - compose/app.yml\n  - compose/app.yaml\n"); got != "" {
		t.Errorf("two files: got %q", got)
	}
}
