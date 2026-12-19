package labview

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
var revision = regexp.MustCompile(`^[a-f0-9]{64}$`)

func validProject(s *Stack) error {
	if !projectName.MatchString(s.Name) || len(s.Files) == 0 {
		return errors.New("missing Compose project or source")
	}
	for _, f := range s.Files {
		if !path.IsAbs(f) || path.Clean(f) != f || strings.ContainsAny(f, "\r\n\x00") {
			return errors.New("invalid Compose path")
		}
	}
	return nil
}

func Digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// Only source files declared by the discovered project can be opened.
// Bind the confirmation to the original revision AND the submitted bytes.
// Contents travel on stdin and never appear in arguments, audit, or Git.
func (v *View) composePlan(p *Plan, s *Stack, a Action, prot string) (*Plan, error) {
	file := a.File
	if path.Ext(file) != ".yaml" && path.Ext(file) != ".yml" {
		return nil, errors.New("select a YAML source file")
	}
	found := false
	validate := "docker compose -p " + shq(s.Name)
	for _, f := range s.Files {
		if f == file {
			found = true
			validate += ` -f "$tmp"`
		} else {
			validate += " -f " + shq(f)
		}
	}
	if !found {
		return nil, errors.New("file is outside this Compose project")
	}
	id := strconv.Itoa(a.Guest)
	p.Title = "View " + file
	if a.Do == "view" {
		p.ReadOnly = true
		p.args = []string{"ro", id, "--", "head", "-c", "262145", file}
		p.Command = "lab " + strings.Join(quoteAll(p.args), " ")
		return p, nil
	}
	if !revision.MatchString(a.Revision) || a.Content == nil || strings.TrimSpace(*a.Content) == "" || len(*a.Content) > 262144 || strings.ContainsRune(*a.Content, 0) {
		return nil, errors.New("invalid revision or empty/oversized Compose source")
	}
	if hitName := hit(file+"\n"+*a.Content, v.protected()); hitName != "" {
		prot = hitName
	}
	p.Protected = prot
	p.Title = "Save " + file
	p.Summary = "Validate " + s.Name + " on " + s.Guest + ", keep a private backup alongside the source and replace the file. Running containers stay unchanged until deployment."
	p.Scope += "/" + a.Revision + "/" + Digest(*a.Content)
	// Validate in the original directory so relative paths and includes work.
	// Lock the directory while validating and recheck the digest before rename.
	script := `set -eu
cd ` + shq(s.Dir) + `
file=` + shq(file) + `
[ -f "$file" ] && [ ! -L "$file" ] || exit 40
exec 9<"$(dirname "$file")"
flock -n 9 || exit 41
check() { test "$(sha256sum < "$file" | cut -d' ' -f1)" = ` + a.Revision + ` || exit 42; }
check
umask 077
tmp=$(mktemp "$file.homie.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
test "$(sha256sum < "$tmp" | cut -d' ' -f1)" = ` + Digest(*a.Content) + ` || exit 43
` + validate + ` config --quiet >/dev/null 2>&1 || exit 44
chown --reference="$file" "$tmp"
chmod --reference="$file" "$tmp"
check
backup=$(mktemp "$file.bak.XXXXXXXX")
cat "$file" > "$backup"
check
mv -f "$tmp" "$file"
printf 'Saved. Previous version: %s' "$backup"`
	p.Command = "lab sh " + id + " · " + validate + " config --quiet · replace " + file
	p.args = []string{"sh"}
	if prot != "" {
		p.args = append(p.args, "--protected")
	}
	p.args = append(p.args, "--stdin", id, script)
	return p, nil
}
