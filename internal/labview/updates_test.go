package labview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homie/internal/registry"
)

type testRegistry map[string]string

func (f testRegistry) Digest(_ context.Context, r registry.Ref) (string, error) { return f[r.Tag], nil }
func (f testRegistry) Tags(context.Context, registry.Ref) ([]string, error) {
	return []string{"1.1", "1.2", "1.3-rc1", "2.1"}, nil
}

func TestUpdateWorkflow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	old, remote, newer, major, id := "sha256:"+Digest("old"), "sha256:"+Digest("remote"), "sha256:"+Digest("next"), "sha256:"+Digest("major"), "sha256:"+Digest("running")
	fixture, _ := filepath.Abs("../web/testdata/lab")
	bin := filepath.Join(dir, "lab")
	// docker ps shows a stale tag. Inspect by immutable image ID and tolerate
	// an incomplete batch (including an unrelated first row).
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
 *"docker inspect --format {{.Id}} {{.Image}}"*) echo 'aa123 %s catalog:1.1 media_default []';;
 *"docker image inspect"*) test "$9" = '%s' || exit 1
 echo 'other []'
 echo '%s ["catalog@%s"]'
 exit 1;;
 *"sha256sum"*) echo "hash $(cat "$HOME/source")"; if [ -f "$HOME/include" ];then cat "$HOME/include";fi;;
 *"{{json .Mounts}}"*) if [ -f "$HOME/mounts" ];then cat "$HOME/mounts";else echo '[]';fi;;
 *"grep -hE "*) cat "$HOME/image" 2>/dev/null || echo '    image: catalog:1.1';;
 *"grep -E "*) if [ -f "$HOME/include" ];then echo '  - compose/catalog.yml # pinned here';fi;;
 *) exec "%s" "$@";;
esac
`, id, id, id, old, fixture)
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "source"), []byte("v1"), 0600)
	reg := testRegistry{"1.1": remote, "1.2": newer, "2.1": major}
	v := New(bin, "", nil)
	v.reg = reg
	if err := v.LoadUpdates(dir); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := v.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	r := v.Report()
	if len(r.Checks) != 1 || len(r.Checks[0].Candidates) != 3 {
		t.Fatalf("%+v", r)
	}
	x := r.Checks[0]
	if x.Local != old || x.ImageID != id || x.Candidates[0].Change != "Digest changed" || x.Candidates[1].Change != "Minor" || x.Candidates[2].Change != "Major" {
		t.Fatal(x)
	}
	a := Action{What: "container", Do: "update", Guest: 110, Name: "catalog", Candidate: x.Candidates[1].Key}
	p, err := v.Preview(ctx, a)
	if err != nil || p.Update.To != "catalog:1.2" || p.Update.Target != newer || strings.Contains(p.Command, "python3") {
		t.Fatal(p, err)
	}
	if _, err = v.Recheck(ctx, a, p); err != nil {
		t.Fatal(err)
	}
	// Check the common lab layout with a service-specific include and
	// a nonstandard in-container config destination.
	include := filepath.Join(dir, "include")
	mounts := filepath.Join(dir, "mounts")
	os.WriteFile(include, []byte("initial include hash"), 0600)
	os.WriteFile(mounts, []byte(`[{"Type":"bind","Source":"/srv/media/config/catalog","Destination":"/app/config","RW":true},{"Type":"bind","Source":"/private","Destination":"/secret","RW":false}]`), 0600)
	review, err := v.Preview(ctx, a)
	if err != nil || len(review.Blocked) != 0 || review.Update.Include != "/srv/media/compose/catalog.yml" || len(review.Update.Mounts) != 1 || !review.Update.Mounts[0].Supported {
		t.Fatal(review, err)
	}
	// Without one literal image line the guest can't make the edit, so the
	// review says so before anything can be confirmed.
	image := filepath.Join(dir, "image")
	for lines, want := range map[string]string{"": "couldn't find", "image: catalog:1.1\nimage: catalog:1.1\n": "more than one"} {
		os.WriteFile(image, []byte(lines), 0600)
		p, err := v.Preview(ctx, a)
		if err != nil || len(p.Blocked) != 1 || !strings.Contains(p.Blocked[0], want) || !strings.Contains(p.Blocked[0], "/srv/media/compose/catalog.yml") || len(p.args) != 0 {
			t.Fatal(p, err)
		}
	}
	os.Remove(image)
	os.WriteFile(include, []byte("changed include hash"), 0600)
	if _, err = v.Recheck(ctx, a, review); err == nil {
		t.Fatal("included source changed")
	}
	os.WriteFile(mounts, []byte(`[{"Type":"bind","Source":"/mnt/db","Destination":"/var/lib/db","RW":true}]`), 0600)
	blocked, err := v.Preview(ctx, a)
	if err != nil || len(blocked.Blocked) != 1 || !strings.Contains(blocked.Blocked[0], "/var/lib/db") || len(blocked.args) != 0 {
		t.Fatal(blocked, err)
	}
	if _, _, err = v.Run(ctx, blocked, nil); err == nil {
		t.Fatal("ran blocked review")
	}
	os.Remove(include)
	os.Remove(mounts)
	os.WriteFile(filepath.Join(dir, "source"), []byte("v2"), 0600)
	if _, err = v.Recheck(ctx, a, p); err == nil {
		t.Fatal("changed source")
	}
	reg["1.2"] = major
	if _, err = v.Plan(ctx, a); err == nil {
		t.Fatal("changed digest")
	}
	reg["1.2"] = newer
	v.Protected = func() []string { return []string{"indexer"} }
	if _, err = v.Plan(ctx, a); err == nil {
		t.Fatal("protected sibling")
	}
	v.Protected = nil
	a.Candidate = x.Candidates[2].Key
	if _, err = v.Plan(ctx, a); err == nil {
		t.Fatal("major")
	}
	if _, err = v.Plan(ctx, Action{What: "stack", Do: "update", Guest: 110, Name: "media"}); err == nil {
		t.Fatal("broad pull allowed")
	}
	if err = v.SetCandidate(x.Candidates[1].Key, "skip", nil); err != nil {
		t.Fatal(err)
	}
	if err = v.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if seen := v.Report().Checks[0].Candidates[1].FirstSeen; seen == 0 || seen != x.Candidates[1].FirstSeen {
		t.Fatal("observation time not preserved")
	}
	delete(reg, "1.2")
	if err = v.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if v.Report().Checks[0].Problem == "" {
		t.Fatal("registry outage masked")
	}
	if err = v.LoadUpdates(dir); err != nil {
		t.Fatal(err)
	}
	reg["1.2"] = newer
	if err = v.CheckUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if x.Candidates[1].Skip {
		t.Fatal("mutated published scan")
	}
	r, err = ReadUpdates(dir)
	if err != nil || !r.Checks[0].Candidates[1].Skip {
		t.Fatal(r, err)
	}
	if r.Checks[0].Candidates[1].FirstSeen != r.At {
		t.Fatal("coverage gap did not reset observation time")
	}
	now := time.Now()
	if msg, err := v.DailySummary(now); err != nil || !strings.Contains(msg, "2 image changes") {
		t.Fatal(msg, err)
	}
	if msg, err := v.DailySummary(now); err != nil || msg != "" {
		t.Fatal(msg, err)
	}
	os.WriteFile(filepath.Join(dir, "offline"), nil, 0600)
	if err = v.CheckUpdates(ctx); err != nil || v.Report().Fresh() {
		t.Fatal(err, "inventory failure treated as current")
	}
}

func TestIncompleteAndExcluded(t *testing.T) {
	d := "sha256:" + Digest("image")
	s := scanCache{testRegistry{}, map[string]string{}, map[string][]string{}}
	for _, ref := range []string{"redis:7", "redis:latest", "redis@" + d} {
		x := ImageCheck{Image: ref}
		s.compare(context.Background(), &x, installedImage{Digests: []string{"redis@" + d}})
		if len(x.Candidates) != 0 || (x.Problem == "" && x.Excluded == "") {
			t.Fatal(x)
		}
	}
}

func TestUpdateExclusions(t *testing.T) {
	v := &View{}
	for _, name := range []string{"payments-LIVE", "live-trading"} {
		if hit(name, v.updateExclusions()) == "" {
			t.Fatalf("%s must remain excluded without configuration", name)
		}
	}
	v.Protected = func() []string { return []string{"accounting"} }
	if hit("accounting", v.updateExclusions()) == "" || hit("catalog", v.updateExclusions()) != "" {
		t.Fatal("configured update exclusions")
	}
}

type fakeRegistry struct {
	digests map[string]string
	heads   int
}

func (f *fakeRegistry) Digest(_ context.Context, r registry.Ref) (string, error) {
	f.heads++
	return f.digests[r.Tag], nil
}
func (f *fakeRegistry) Tags(context.Context, registry.Ref) ([]string, error) {
	var out []string
	for t := range f.digests {
		out = append(out, t)
	}
	return out, nil
}

func TestPinnedByDigest(t *testing.T) {
	sha := func(s string) string { return "sha256:" + Digest(s) }
	many := map[string]string{"latest": sha("1.40.0")}
	for i := range 41 {
		v := fmt.Sprintf("1.%d.0", i)
		many[v] = sha(v)
	}
	for _, c := range []struct {
		image, label, version, want string
		problem                     bool
	}{
		{image: "app@" + sha("1.38.0"), version: "1.38.0", want: "1.40.0"},
		{image: "app@" + sha("1.40.0"), version: "1.40.0"},
		// An inherited label must not be believed; a correct one saves requests.
		{image: "app@" + sha("1.38.0"), label: "1.2.0", version: "1.38.0", want: "1.40.0"},
		{image: "app@" + sha("1.3.0"), label: "1.3.0", version: "1.3.0", want: "1.40.0"},
		{image: "app@" + sha("1.3.0"), problem: true},
		{image: "app:1.3.0@" + sha("1.3.0"), want: "1.40.0"},
	} {
		reg := &fakeRegistry{digests: many}
		x := ImageCheck{Image: c.image}
		scanCache{reg, map[string]string{}, map[string][]string{}}.compare(context.Background(), &x, installedImage{Label: c.label})
		got := ""
		if len(x.Candidates) > 0 {
			got = x.Candidates[len(x.Candidates)-1].Tag
		}
		if x.Version != c.version || got != c.want || (x.Problem != "") != c.problem || x.Excluded != "" || reg.heads > 20 {
			t.Errorf("%+v: %d requests, %+v", c, reg.heads, x)
		}
	}
}

func TestReviewMounts(t *testing.T) {
	const own, media, blocked = "own", "media", "blocked"
	for _, c := range []struct{ source, dest, want string }{
		{"/srv/stack/appdata/app", "/app/data", own},
		{"/srv/stack/app", "/app/data", own},
		{"/opt/radarr", "/config", own},
		{"/mnt/media", "/config", own},
		{"/mnt/tank/Movies", "/data2", media},
		{"/mnt/tank/x", "/movies", media},
		{"/srv/stack/downloads", "/downloads", media},
		{"/srv/stack/media", "/var/lib/app", own}, // only the name in the app counts here
		{"/srv/other/pgdata", "/var/lib/postgresql/data", blocked},
		{"/srv/other/vault", "/data", blocked},
		{"/srv", "/media", blocked}, // holds the project itself
		{"/srv/stack", "/media", blocked},
		{"/var/run/docker.sock", "/var/run/docker.sock", blocked},
		{"/etc/localtime", "/etc/localtime", media},
		{"/srv/stack/../other", "/app/data", blocked},
	} {
		got, err := reviewMounts(fmt.Sprintf(`[{"Type":"bind","RW":true,"Source":%q,"Destination":%q}]`, c.source, c.dest), "/srv/stack")
		if err != nil || len(got) != 1 {
			t.Fatal(c, got, err)
		}
		is := blocked
		if got[0].Supported {
			is = own
		} else if got[0].External {
			is = media
		}
		if is != c.want || got[0].Supported && got[0].External {
			t.Errorf("%s at %s: %s, want %s", c.source, c.dest, is, c.want)
		}
	}
	got, err := reviewMounts(`[{"Type":"bind","RW":true,"Source":"/opt/app","Destination":"/config"},{"Type":"bind","RW":true,"Source":"/mnt/tank/data","Destination":"/data"}]`, "/srv/stack")
	if err != nil || !got[0].Supported || !got[1].External {
		t.Fatal("library next to /config", got, err)
	}
}

// Every reason to hold a service is decided in the scan, so Settings can show it.
func TestScanClassifiesServices(t *testing.T) {
	id := "sha256:" + Digest("id")
	for _, c := range []struct{ image, status, network, mounts, manual, ai string }{
		{"catalog:1.1", "(healthy)", "x", "[]", "", ""},
		{"catalog:1.1", "", "x", "[]", "", "No Docker health check"},
		{"catalog:1.1", "", "x", `[{"Type":"bind","RW":true,"Source":"/srv/media/catalog","Destination":"/config"}]`, "", "No Docker health check · Writable data"},
		{"catalog:1.1", "(healthy)", "x", `[{"Type":"bind","RW":true,"Source":"/var/db","Destination":"/db"}]`, "No safe backup for /db", "Writable data"},
		{"catalog:1.1", "(unhealthy)", "x", "[]", "Passing health check required", ""},
		{"catalog:1.1", "(healthy)", "x", "null", "Data mounts unknown", ""},
		{"catalog:1.1", "(healthy)", "container:aa123", "[]", "Other containers use its network", ""},
		{"catalog:latest", "(healthy)", "x", "[]", "Tracking tag", ""},
		{"catalog:latest@" + id, "(healthy)", "x", "[]", "Tracking tag", "Pinned by digest"},
		{"catalog@" + id, "(healthy)", "x", "[]", "", "Pinned by digest"},
	} {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		fixture, _ := filepath.Abs("../web/testdata/lab")
		bin := filepath.Join(dir, "lab")
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
 *"docker ps "*) "%s" "$@" | sed 's/(healthy)/%s/';;
 *"docker inspect --format {{.Id}} {{.Image}}"*) echo 'aa123 %s %s %s %s';;
 *"docker image inspect"*) ;;
 *) exec "%s" "$@";;
esac
`, fixture, c.status, id, c.image, c.network, c.mounts, fixture)
		if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		v := New(bin, "", nil)
		v.reg = testRegistry{}
		if err := v.CheckUpdates(context.Background()); err != nil {
			t.Fatal(err)
		}
		if x := v.Report().Checks[0]; x.Manual != c.manual || x.AIOnly != c.ai || x.Workload == "" {
			t.Errorf("%+v: manual %q, ai %q", c, x.Manual, x.AIOnly)
		}
	}
}

func TestPinnedPlanStaysPinned(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	sha := func(s string) string { return "sha256:" + Digest(s) }
	fixture, _ := filepath.Abs("../web/testdata/lab")
	bin := filepath.Join(dir, "lab")
	for from, version := range map[string]string{"catalog@" + sha("1.1"): "1.1", "catalog:1.1@" + sha("1.1"): ""} {
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
 *"docker inspect --format {{.Id}} {{.Image}}"*) echo 'aa123 %s %s media_default []';;
 *"docker image inspect"*) echo '%s [] {"Labels":{"org.opencontainers.image.version":"24.04"}}';;
 *"sha256sum"*) echo hash;;
 *"{{json .Mounts}}"*) echo '[]';;
 *"grep -hE "*) echo 'image: x';;
 *"grep -E "*) ;;
 *) exec "%s" "$@";;
esac
`, sha("id"), from, sha("id"), fixture)
		if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		v := New(bin, "", nil)
		v.reg = testRegistry{"1.1": sha("1.1"), "1.2": sha("1.2"), "2.1": sha("2.1")}
		ctx := context.Background()
		if err := v.CheckUpdates(ctx); err != nil {
			t.Fatal(err)
		}
		x := v.Report().Checks[0]
		if len(x.Candidates) != 2 || x.Version != version || x.Manual != "" || x.AIOnly != "Pinned by digest" || x.Workload == "" {
			t.Fatalf("%+v", x)
		}
		p, err := v.Preview(ctx, Action{What: "container", Do: "update", Guest: 110, Name: "catalog", Candidate: x.Candidates[0].Key})
		if err != nil || p.Update.From != from || p.Update.To != "catalog:1.2@"+sha("1.2") {
			t.Fatalf("%+v %v", p, err)
		}
	}
}
