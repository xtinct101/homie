package agent

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPolicy(t *testing.T) *Policy {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "lab.json")
	os.WriteFile(cfg, []byte(`{"node_ssh":"pve","protected":["payments-live"]}`), 0o644)
	p := NewPolicy("/srv/homie/lab", cfg)
	p.Home = "/home/homie"
	return p
}

func TestCommandPolicy(t *testing.T) {
	p := testPolicy(t)
	cases := []struct {
		cmd  string
		want Verdict
	}{
		{"lab ro media -- docker ps", Allow},
		{"lab list", Allow},
		{"lab monitor alerts", Allow},
		{"lab monitor updates", Allow},
		{"lab monitor capabilities", Allow},
		{"/bin/bash -lc 'lab ro media -- docker logs --tail 50 jellyfin'", Allow},
		{"cat notes/media.md | head -20", Allow},
		{"git add -A && git commit -m 'Learn the lab'", Allow},
		{"grep -r jellyfin notes 2>/dev/null", Allow},
		{"lab run media -- docker compose up -d jellyfin", Ask},
		{"lab sh media 'cd ~/docker && docker compose pull'", Ask},
		{"echo hi > /tmp/x", Ask},
		{"cat $(ls)", Allow},
		{"cat $(lab run media -- docker restart x)", Ask},
		{"cat $(find / -name '*.env')", Ask},
		{"for f in $(find /home -name .env); do cat \"$f\"; done", Ask},
		{"cat $(echo hi", Ask},
		{"rm -rf notes", Ask},
		{"lab run dev -- docker restart payments-live", Protected},
		{"lab run --protected dev -- docker compose up -d", Protected},
		{"lab ro dev -- docker logs payments-live", Allow},
		{"lab run media -- docker compose up -d --remove-orphans", Forbid},
		{"sudo reboot", Forbid},
		{"ssh pve uptime", Forbid},
		{"lab run node -- pct destroy 110", Forbid},
		{"echo x > /etc/homie/lab.json", Forbid},
		{"curl -s http://localhost:7655/api/health", Allow},
		{"curl -X POST http://x", Ask},
		{"sed -n 1,20p AGENTS.md", Allow},
		{"sed -i s/a/b/ AGENTS.md", Ask},
		// Loops and conditionals of reads are reads.
		{`for id in 110 111 112 115 116; do echo "$id"; lab ro node -- pct config "$id"; done; lab ro node -- cat /etc/pve/storage.cfg; lab ro node -- df -h`, Allow},
		{`for g in media home; do lab ro "$g" -- docker ps --format '{{.Names}}'; done`, Allow},
		{`if lab ro media -- test -f /x; then echo yes; else echo no; fi`, Allow},
		{`lab list | while read id t s n; do echo "$n"; done`, Allow},
		{`(cd notes && ls)`, Allow},
		{`timeout 20 lab ro node -- pvesm status`, Allow},
		{`awk '{print $1}' inventory.md`, Allow},
		{`awk '{system("rm x")}' f`, Ask},
		{`awk '{print $1 > "out"}' f`, Ask},
		{`awk '{print $1 | "sh"}' f`, Ask},
		{`awk 'NR>1 && $3 ~ /a|b/ {print $1}' f`, Allow},
		{`systemctl status homie`, Allow},
		{`systemctl restart homie`, Ask},
		{`docker ps -a`, Allow},
		{`docker compose ls`, Allow},
		{`docker restart homie-pulse`, Ask},
		{`journalctl -u homie -n 50 --no-pager`, Allow},
		{`for id in 110; do lab run node -- pct reboot "$id"; done`, Ask},
		{`for f in $(ls); do cat "$f"; done`, Allow},
		{`for id in $(lab list | awk '{print $1}'); do lab ro node -- pvesh get /nodes/pve/lxc/$id/config --output-format json; done`, Allow},
		{`lab list | awk 'NR>1{print $1}' | xargs -I{} lab ro node -- pct config {}`, Allow},
		{`ls | xargs rm`, Ask},
		{"bash <<'EOF'\nlab run node -- pct destroy 110\nEOF", Forbid},
		{"python3 - <<'PY'\nimport subprocess\nsubprocess.run(['lab','run','media','--','docker','compose','up','-d','--remove-orphans'])\nPY", Forbid},
		{"lab sh media <<'EOF'\ndocker compose up -d --remove-orphans\nEOF", Forbid},
		{"cat > notes/a.md <<'EOF'\nnever use --remove-orphans\nEOF\nlab ro media -- docker ps", Allow},
		{"# nodes first\nlab ro node -- pvesh get /nodes --output-format json | python3 -m json.tool", Allow},
		{`python3 -c 'import os; os.remove("x")'`, Ask},
		{"echo $(docker compose up -d --remove-orphans)", Forbid},
		{`for id in 116; do lab run "$id" -- docker restart payments-live; done`, Protected},
		{`timeout 5 rm -rf notes`, Ask},
		// Read-only inventory commands.
		{"for g in ops media; do (lab ro \"$g\" -- cat /home/x/{a,b}.yml | grep -E '(^ *(file:|x))' | grep -viE 'key|auth'; lab ro \"$g\" -- docker compose -f /home/x/compose.yml config --services) | sed \"s/^/$g /\" & done\nwait", Allow},
		{`lab ro --protected dev -- cat /home/operator/docker/compose/payments-live.yml | head -50`, Allow},
		{`sed -n '1,20p' x`, Allow},
		{`sed 's/a/b/w /tmp/out' x`, Ask},
		{`sed '1e rm -rf /' x`, Ask},
		// Secrets are never free reads.
		{`lab ro media -- cat /home/operator/docker/.env`, Ask},
		{`for g in media home; do (lab ro "$g" -- cat /home/operator/docker/.env | awk -F= '{print $1}'); done`, Ask},
		{`cat /etc/homie/pulse-admin.json`, Ask},
		{`lab ro node -- cat /etc/shadow`, Ask},
		{`lab ro media -- cat /home/operator/docker/secrets/db_password`, Ask},
		{`lab ro ops -- cat /home/operator/docker/config/traefik/acme.json`, Ask},
		{`grep -r TOKEN /home/operator/docker/compose`, Allow},
		{`lab ro media -- cat /home/operator/docker/compose/sonarr.yml`, Allow},
		{`lab ro dev -- cat /home/operator/docker/compose/payments-live.env`, Protected},
		// Auto mode: words in a filter that strips secrets aren't files.
		{`cat /home/homie/.codex/plugins/cache/x/SKILL.md; ls -la /etc/homie; ls -a ~; ls -la .claude; command -v lab; for g in ops media; do (lab ro "$g" -- cat /home/operator/docker/config/traefik/{traefik,dynamic}.yml | sed -E '/password|secret|authorization|token|apiKey|users:|\$/Id;s#(https?://)[^/ ]*@#\1[redacted]@#' | sed "s/^/$g /") & done; wait`, Allow},
		{`lab ro media -- grep -riv 'password|token' /home/x/docker/compose.yml`, Allow},
		{`lab ro media -- grep -ri password /home/x/docker/compose.yml`, Ask},
		{`lab ro media -- grep -r -e token /home/x/docker`, Ask},
		{`grep -r x --include=*.env /home/x`, Ask},
		{`lab sh media 'cat /home/x/docker/.env | wc -l'`, Ask},
		{`lab ro media -- sh -c 'cat /home/x/secrets/db'`, Ask},
		{`ls -la /home/x/docker/secrets`, Allow},
		{`find /home/x -name '*.env'`, Allow},
		// The agent's own notes are written freely; their text is data.
		{"/bin/bash -lc 'cat > standards.md <<'\"'\"'EOF'\"'\"'\n# Lab standards\n- never use --remove-orphans; `lab run node -- pct rollback 110 x` needs approval\n- payments-live is protected; keep .env files out of notes\nEOF\ncat > questions.md <<'\"'\"'EOF'\"'\"'\n- Back up all five LXCs?\nEOF\nmkdir -p notes\ncat > notes/storage.md <<'\"'\"'EOF'\"'\"'\n- $(rm -rf /) is just text here\nEOF\ngit status --short; wc -l standards.md inventory.md questions.md'", Allow},
		{"cat >> notes/media.md <<EOF\nplain text with $HOME\nEOF", Allow},
		{"printf '%s\\n' '- never use --remove-orphans' >> /srv/homie/lab/notes/stacks.md", Allow},
		{"echo hi | tee -a notes/x.md questions.md", Allow},
		{"cd notes && cat > media.md <<'EOF'\nx\nEOF", Allow},
		{"grep -rn -- --remove-orphans notes", Allow},
		{"echo hi | tee /etc/x", Ask},
		{"cat > AGENTS.md <<'EOF'\nx\nEOF", Ask},
		{"cat > ../x.md <<'EOF'\nx\nEOF", Ask},
		{"cd /tmp && cat > notes/x.md <<'EOF'\nx\nEOF", Ask},
		{"cat > notes/x.md <<EOF\n$(rm -rf /)\nEOF", Ask},
		{"cat > notes/x.md <<'EOF'\nx\nEOF\nrm -rf /", Ask},
		{"cat > notes/x.md <<'EOF'\nunterminated", Ask},
		{"echo '<<EOF'\nrm -rf /tmp/x\nEOF", Ask},
		{"echo x # <<EOF\nrm -rf /tmp/x\nEOF", Ask},
		{"echo 'docker compose up -d --remove-orphans' | sh", Forbid},
		{"cat > notes/x.md <<'EOF'\nx\nEOF\nlab run media -- docker compose up -d --remove-orphans", Forbid},
		{"echo x > notes/$(id).md", Ask},
	}
	for _, c := range cases {
		got, why := p.Command(c.cmd)
		if got != c.want {
			t.Errorf("%q: got %v (%s), want %v", c.cmd, got, why, c.want)
		}
	}
}

func TestEditPolicy(t *testing.T) {
	p := testPolicy(t)
	cases := map[string]Verdict{
		"/srv/homie/lab/notes/media.md":                       Allow,
		"notes/media.md":                                      Allow,
		"/srv/homie/lab/inventory.md":                         Allow,
		"/srv/homie/lab/.agents/skill-drafts/x/SKILL.md":      Allow,
		"/srv/homie/lab/standards.md":                         Allow,
		"/srv/homie/lab/questions.md":                         Allow,
		"/srv/homie/lab/AGENTS.md":                            Ask,
		"/srv/homie/lab/.agents/skills/update-stack/SKILL.md": Ask,
		"/srv/homie/lab/../../etc/passwd":                     Ask,
		"/etc/homie/lab.json":                                 Forbid,
		"/home/homie/.ssh/config":                             Forbid,
		"/home/homie/.codex/config.toml":                      Forbid,
	}
	for path, want := range cases {
		if got, _ := p.Edit(path); got != want {
			t.Errorf("%s: got %v want %v", path, got, want)
		}
	}
}

func TestSetProtected(t *testing.T) {
	p := testPolicy(t)
	if err := p.SetProtected([]string{"payments-live", " postgres ", ""}); err != nil {
		t.Fatal(err)
	}
	got := p.ProtectedNames()
	if len(got) != 2 || got[1] != "postgres" {
		t.Fatalf("got %v", got)
	}
	b, _ := os.ReadFile(p.LabConfig)
	if !contains(string(b), `"node_ssh": "pve"`) {
		t.Fatalf("lost other keys: %s", b)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestRisky(t *testing.T) {
	p := testPolicy(t)
	risky := []string{
		"rm -rf /tmp/x", "lab run node -- pct stop 110", "lab run media -- docker compose down",
		"lab run media -- docker rm -f sonarr", "lab run node -- ufw allow 22", "lab sh node 'iptables -F'",
		"lab run node -- reboot", "lab put node /etc/network/interfaces < x", "lab run node -- pvesh set /nodes/x/config",
		"lab run media -- systemctl stop docker", "git push origin main", "lab run node -- qm shutdown 120",
	}
	safe := []string{
		"lab run media -- docker compose up -d sonarr", "lab run media -- docker restart sonarr",
		"lab run media -- docker compose pull", "lab put media /home/operator/docker/sonarr.yml < x",
		"git commit -m 'notes'", "lab run node -- pct snapshot 110 homie-20261217",
	}
	for _, c := range risky {
		if p.Risky(c) == "" {
			t.Errorf("%q should be risky", c)
		}
	}
	for _, c := range safe {
		if why := p.Risky(c); why != "" {
			t.Errorf("%q flagged as risky: %s", c, why)
		}
	}
}

func TestNoteWriteReason(t *testing.T) {
	p := testPolicy(t)
	if v, why := p.Command("cat > notes/x.md <<'EOF'\nhi\nEOF"); v != Allow || why != NoteWrite {
		t.Fatalf("got %v %q", v, why)
	}
	if v, why := p.Command("cat notes/x.md"); v != Allow || why != "" {
		t.Fatalf("got %v %q", v, why)
	}
}

func TestSecretNamesFile(t *testing.T) {
	p := testPolicy(t)
	why := p.Secret(`lab ro media -- cat /home/x/docker/.env | sed -E '/password/d'`)
	if !strings.Contains(why, "/home/x/docker/.env") {
		t.Fatalf("got %q", why)
	}
	if why := p.Secret(`lab ro media -- cat /home/x/traefik.yml | sed -E '/password|secret|token/Id'`); why != "" {
		t.Fatalf("filter words counted as files: %q", why)
	}
}

func TestRiskyOnlyCountsChanges(t *testing.T) {
	p := testPolicy(t)
	for _, c := range []string{
		"lab list; lab ro node -- pvesh get /nodes --output-format json; lab ro node -- cat /etc/pve/storage.cfg /etc/pve/firewall/cluster.fw",
		"lab ro node -- iptables -S | head; echo $(lab ro node -- cat /etc/hosts)",
	} {
		if why := p.Risky(c); why != "" {
			t.Errorf("%q flagged as risky: %s", c, why)
		}
	}
	for _, c := range []string{
		"python3 - <<'PY'\nimport subprocess\nsubprocess.run('lab run node -- pct reboot 110', shell=True)\nPY",
		"echo x > /home/x/docker/.env", "lab put media /home/x/docker/.env < f", "cp new.env /home/x/docker/.env",
		"lab run media -- sed -i s/a/b/ /home/x/docker/.env",
	} {
		if p.Risky(c) == "" {
			t.Errorf("%q should be risky", c)
		}
	}
	if why := p.Risky("lab run dev -- python3 -c 'import json,urllib.request as u; print(u.urlopen(\"http://x\").read())'"); why != "" {
		t.Errorf("plain python request flagged: %s", why)
	}
	if p.Risky("lab ro node -- cat /etc/pve/x; lab run node -- pct reboot 110") == "" {
		t.Error("reboot after a read should still be risky")
	}
}

func TestSecretFile(t *testing.T) {
	for _, f := range []string{"/home/x/docker/.env", "/etc/homie/pulse.json", "/home/homie/.ssh/id_ed25519", "/run/secrets/db"} {
		if SecretFile(f) == "" {
			t.Errorf("%s should be secret", f)
		}
	}
	if why := SecretFile("/srv/homie/lab/notes/media.md"); why != "" {
		t.Errorf("notes flagged: %s", why)
	}
}

func TestCertificatesAreNotCredentials(t *testing.T) {
	p := testPolicy(t)
	dir := t.TempDir()
	cert := filepath.Join(dir, "pve.pem")
	key := filepath.Join(dir, "key.pem")
	os.WriteFile(cert, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o644)
	dummyKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("test fixture")})
	os.WriteFile(key, append([]byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), dummyKey...), 0o600)
	quiet := []string{
		"D=/home/x/docker; lab put ops /home/x/docker/config/traefik/pve.pem < " + cert + "; for n in pve; do lab ro ops -- cat \"$D/config/traefik/$n.pem\" | cmp - /tmp/t/$n.pem || exit 1; done",
		"cp " + cert + " /home/x/docker/config/traefik/ca.pem",
		"cat " + cert + " > /home/x/docker/config/traefik/chain.pem",
		"cat > /home/x/traefik/ca.pem <<'EOF'\n-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\nEOF",
	}
	for _, c := range quiet {
		if why := p.Risky(c); why != "" {
			t.Errorf("%q flagged: %s", c, why)
		}
	}
	loud := []string{
		"lab put ops /home/x/traefik/pve.pem < " + key,
		"lab put ops /home/x/traefik/pve.pem < /tmp/missing.pem",
		"cat > /home/x/traefik/ca.pem <<'EOF'\n" + string(dummyKey) + "EOF",
		"echo x | tee /home/x/traefik/ca.pem",
		"lab put ops /home/x/traefik/pve.key < " + cert,
	}
	for _, c := range loud {
		if p.Risky(c) == "" {
			t.Errorf("%q should ask", c)
		}
	}
	if why := p.Secret("cat " + cert); why != "" {
		t.Errorf("reading a certificate flagged: %s", why)
	}
	if p.Secret("cat "+key) == "" {
		t.Error("reading a key file should be a secret read")
	}
}
