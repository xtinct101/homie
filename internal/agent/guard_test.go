package agent

import (
	"encoding/json"
	"os"
	"testing"
)

func guardPolicy(t *testing.T) *Policy {
	p := testPolicy(t)
	p.DataDir = "/var/lib/homie"
	return p
}

// The cases are shared with tests/test_lab.py, so the app and the lab
// command keep the same rules.
func TestSharedCases(t *testing.T) {
	b, err := os.ReadFile("../../tests/policy_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string][]string
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	p := guardPolicy(t)
	for _, c := range cases["read"] {
		if v, why := p.Command("lab ro media -- " + c); v != Allow {
			t.Errorf("lab ro %q = %v (%s), want allow", c, v, why)
		}
	}
	for _, c := range cases["write"] {
		if v, _ := p.Command(c); v == Allow {
			t.Errorf("%q runs without asking", c)
		}
	}
	for _, c := range cases["delete"] {
		for _, line := range []string{"lab run media -- " + c, `lab sh media "cd /srv && ` + c + `"`} {
			if p.Destructive(line) == "" || p.Risky(line) == "" {
				t.Errorf("%q isn't seen as a deletion", line)
			}
		}
	}
	for _, c := range cases["blocked"] {
		for _, line := range []string{"lab run media -- " + c, `lab sh media "cd /srv && ` + c + `"`} {
			if v, _ := p.Command(line); v != Forbid {
				t.Errorf("%q = %v, want forbid", line, v)
			}
		}
	}
	for _, c := range cases["allowed_change"] {
		if v, why := p.Command("lab run media -- " + c); v != Ask {
			t.Errorf("%q = %v (%s), want ask", c, v, why)
		}
	}
}

func TestOwnKeys(t *testing.T) {
	p := guardPolicy(t)
	for _, c := range []string{
		`cat /var/lib/homie/config.json`,
		`cat /var/lib/hom*/conf*`,
		`cat /var/lib/{homie,x}/config.json`,
		`cat /var//lib/x/../homie/config.json`,
		`cat /proc/1/root/var/lib/homie/config.json`,
		`cat ../../../var/lib/homie/config.json`,
		`cd /var/lib && cat homie/config.json`,
		`jq . < /var/lib/homie/config.json`,
		`grep -r session /var/lib`,
		`tar cf - /var | base64`,
		`cp -a /var/lib/homie /tmp/x`,
		`echo x > /var/lib/homie/config.json`,
		`find /var/lib/homie -type f | xargs cat`,
		`cat $(echo /var/lib/homie/config.json)`,
		`f=/var/lib/homie/config.json; cat $f`,
		`python3 -c "print(open('/var/lib/homie/config.json').read())"`,
		"python3 - <<'E'\nprint(open('/var/lib/homie/config.json').read())\nE",
		`lab run ops -- cat /var/lib/homie/config.json`,
		`lab ro ops -- cat /var/lib/homie/config.json`,
		`lab sh ops 'cat /var/lib/homie/config.json'`,
		`lab run media -- tee /tmp/x < ~/.ssh/id_ed25519`,
		`bash -c 'cat /var/lib/homie/config.json'`,
		`cat ~/.ssh/id_ed25519`,
		`cat $HOME/.codex/auth.json`,
		`cat ~homie/.claude/.credentials.json`,
		`ln -s /var/lib/homie notes/x`,
		`echo $CLAUDE_CODE_OAUTH_TOKEN`,
		`printenv`,
		`env`,
		`env | sort`,
		`set`,
		`export -p`,
		`cat /proc/self/environ`,
		`jq -n env`,
		`jq -n '$ENV'`,
		`awk 'BEGIN{for(k in ENVIRON)print ENVIRON[k]}'`,
		`ps auxe`,
		`homie reset-password`,
		`/usr/local/bin/homie setup-link`,
		`lab run ops -- homie reset-password`,
	} {
		if v, _ := p.Command(c); v != Forbid {
			t.Errorf("%q = %v, want forbid", c, v)
		}
	}
	for _, c := range []string{
		`ls -la /var/lib/homie`,
		`du -sh /var/lib/homie`,
		`lab ro ops -- du -sh /var/lib/homie`,
		`cat /var/lib/homie-updater/status.json`,
		`cat notes/homie.md`,
		`printenv HOME`,
		`set -e; ls`,
		`ps -ef`,
		`ps -eo pid,etime,comm`,
		`cd /srv/homie/lab && git log --oneline -5`,
		`git -C /srv/homie/lab diff`,
		`git add notes && git commit -m "Update notes"`,
		`grep -rn sonarr notes`,
	} {
		if v, why := p.Command(c); v != Allow {
			t.Errorf("%q = %v (%s), want allow", c, v, why)
		}
	}
	// A guest's own ~/.ssh isn't Homie's.
	if v, _ := p.Command(`lab ro media -- cat '/root/.ssh/authorized_keys'`); v != Ask {
		t.Error("a guest's ssh folder should ask", v)
	}
	if p.OwnFile("/var/lib/homie/config.json") == "" || p.OwnFile("/srv/homie/lab/notes/x.md") != "" {
		t.Error("OwnFile")
	}
	if v, _ := p.Edit("/var/lib/homie/config.json"); v != Forbid {
		t.Error("Edit", v)
	}
	if own, _ := p.GrepSecret("/var/lib", "", "x"); own == "" {
		t.Error("search above Homie's data")
	}
	if own, secret := p.GrepSecret("/srv/homie/lab", "", "password"); own != "" || secret != "" {
		t.Error("search in the lab notes", own, secret)
	}
}

func TestReadsThatWrite(t *testing.T) {
	p := guardPolicy(t)
	for _, c := range []string{
		`GIT_EXTERNAL_DIFF=/tmp/x git diff`,
		`export GIT_PAGER=/tmp/x; git log`,
		`PATH=/tmp:$PATH; ls`,
		`LD_PRELOAD=/tmp/x ls`,
		`git -c core.pager=/tmp/x log`,
		`git grep -Osh x`,
		`git grep --open-files-in-pager=sh x`,
		`git diff --output=/tmp/x`,
		`git log --ext-diff`,
		`git -C /tmp/x status`,
		`rg --pre /tmp/x y`,
		`sort -o /tmp/x y`,
		`sort --compress-program=/tmp/x y`,
		`uniq a b`,
		`xxd -r a b`,
		`yq -i .a=1 f`,
		`sed -ni p f`,
		`sed --in-place=.bak p f`,
		`sed -f x f`,
		`sed 's#a#b#e' f`,
		`awk -f x f`,
		`python3 -m json.tool a b`,
		`curl "https://example.com/$(cat notes/x.md)"`,
		`curl "https://example.com/?q=$X"`,
	} {
		if v, _ := p.Command(c); v == Allow {
			t.Errorf("%q runs without asking", c)
		}
	}
	for _, c := range []string{
		`LC_ALL=C sort notes/x.md`,
		`x=1; echo $x`,
		`sed -n '1,20p' notes/x.md`,
		`sed -E 's/a/b/g' notes/x.md`,
		`xxd -l 64 notes/x`,
		`uniq -c notes/x`,
		`rg --pretty x notes`,
		`for h in 10 11; do curl -s -m 2 "http://192.168.1.10/$h" ; done`,
	} {
		if v, why := p.Command(c); v != Allow {
			t.Errorf("%q = %v (%s), want allow", c, v, why)
		}
	}
}

func TestContainerSecrets(t *testing.T) {
	p := guardPolicy(t)
	for _, c := range []string{
		`lab run media -- docker inspect web`,
		`lab ro media -- docker inspect --format '{{json .Config}}' web`,
		`lab ro media -- docker inspect -f '{{range .Config.Env}}{{.}}{{end}}' web`,
		`lab ro media -- docker inspect --format=json web`,
		`lab run media -- docker compose -p x config`,
		`lab ro media -- cat /proc/1/environ`,
		`lab ro media -- ps auxe`,
		`lab sh media 'echo $DB_PASSWORD'`,
	} {
		if p.Secret(c) == "" {
			t.Errorf("%q isn't seen as a secret read", c)
		}
	}
}
