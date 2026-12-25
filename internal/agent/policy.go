package agent

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Verdict is what Homie does with an action the agent wants to take.
type Verdict int

const (
	Allow     Verdict = iota // runs on its own (reads, lab notes)
	Ask                      // waits for your approval
	Protected                // waits for your approval, on a red card
	Forbid                   // refused, with a reason the agent sees
)

func (v Verdict) String() string {
	return [...]string{"allow", "ask", "protected", "forbid"}[v]
}

// Policy decides about commands and file edits. Its protected names come
// from the lab command's config, so the web app and `lab` agree.
type Policy struct {
	LabDir     string
	LabConfig  string
	Home       string
	DataDir    string // Homie's own data, never the assistant's
	mu         sync.Mutex
	protected  []string
	loadedFrom time.Time
}

func NewPolicy(labDir, labConfig string) *Policy {
	home, _ := os.UserHomeDir()
	return &Policy{LabDir: filepath.Clean(labDir), LabConfig: labConfig, Home: home}
}

// ProtectedNames returns the protected list, reread when lab.json changes.
func (p *Policy) ProtectedNames() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, err := os.Stat(p.LabConfig)
	if err == nil && st.ModTime().After(p.loadedFrom) {
		var cfg struct {
			Protected []string `json:"protected"`
		}
		if b, err := os.ReadFile(p.LabConfig); err == nil && json.Unmarshal(b, &cfg) == nil {
			p.protected = cfg.Protected
			p.loadedFrom = st.ModTime()
		}
	}
	return append([]string(nil), p.protected...)
}

// SetProtected rewrites the protected list in lab.json, keeping its other keys.
func (p *Policy) SetProtected(names []string) error {
	cfg := map[string]any{}
	if b, err := os.ReadFile(p.LabConfig); err == nil {
		json.Unmarshal(b, &cfg)
	}
	clean := []string{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			clean = append(clean, n)
		}
	}
	cfg["protected"] = clean
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(p.LabConfig, append(b, '\n'), 0o664); err != nil {
		return err
	}
	p.mu.Lock()
	p.loadedFrom = time.Time{}
	p.mu.Unlock()
	return nil
}

// ProtectedHit returns the first protected name in text.
func (p *Policy) ProtectedHit(text string) string {
	low := strings.ToLower(text)
	for _, n := range p.ProtectedNames() {
		if n != "" && strings.Contains(low, strings.ToLower(n)) {
			return n
		}
	}
	if strings.Contains(text, "--protected") {
		return "protected"
	}
	return ""
}

// Same list as the lab command refuses, so the card can say why at once.
var blocked = []rule{
	{regexp.MustCompile(`--remove-orphans`), "never use --remove-orphans: stacks share projects through include: files"},
	{regexp.MustCompile(`\b(pct|qm)\s+destroy\b`), "deleting a guest is not allowed from Homie; do it in the Proxmox UI"},
	{regexp.MustCompile(`\bpvesh\s+delete\s[^\n]*/(lxc|qemu)/\d+/?(\s|$)`), "deleting a guest is not allowed from Homie; do it in the Proxmox UI"},
	{regexp.MustCompile(`\bdocker\s+system\s+prune\b[^\n]*--volumes`), "pruning volumes deletes data"},
	{regexp.MustCompile(`\b(docker\s+volume\s+(rm|remove|prune)|docker\s+compose\b[^\n]*\bdown\b[^\n]*(\s-\w*v\w*\b|--volumes))`), "removing Docker volumes deletes data"},
	{regexp.MustCompile(`\b(mkfs(\.\w+)?|wipefs|zpool\s+destroy|zfs\s+destroy|lvremove|vgremove|pvremove)\b`), "destroying disks, pools or volumes is not allowed from Homie"},
	{regexp.MustCompile(`\bdd\b[^\n]*\bof=/dev/`), "writing raw devices is not allowed"},
}

// destructive are the deletions that ask even in Full access mode.
var destructive = []rule{
	{regexp.MustCompile(`\brm\s([^\n;|&]*\s)?(-[a-zA-Z]*[rR][a-zA-Z]*|--rec\w*)(\s|$)`), "deletes folders"},
	{regexp.MustCompile(`\bfind\b[^\n]*\s(-delete\b|-(exec|ok)(dir)?\s+(\S*/)?rm\b)|\bxargs\b[^\n]*\brm\b`), "deletes every file it finds"},
	{regexp.MustCompile(`\brsync\b[^\n]*\s--(del|remove-)\w*`), "deletes files while copying"},
	{regexp.MustCompile(`\bdocker\s+(compose\b[^\n;|&]*\s|container\s+)?rm\b[^\n;|&]*\s(-[a-zA-Z]*v[a-zA-Z]*|--volumes)(\s|$)`), "deletes containers and their volumes"},
	{regexp.MustCompile(`\b(pct|qm)\s+(rollback|restore)\b`), "rolls a guest back, discarding changes since the snapshot"},
	{regexp.MustCompile(`\b(pct|qm)\s+(delsnapshot|del-snapshot)\b|\bpvesh\s+delete\b`), "deletes Proxmox snapshots or config"},
	{regexp.MustCompile(`\bdocker\s+(system|volume|image|container)\s+prune\b|\bdocker\s+(rmi|image\s+(rm|remove))\b`), "deletes Docker data or images"},
	{regexp.MustCompile(`\bgit\s+(reset\s+--hard|clean)\b|\btruncate\b|\bshred\b`), "wipes files or uncommitted work"},
}

// Destructive says why a command asks even in Full access mode, or "".
// Like Risky, only the parts that change something count.
func (p *Policy) Destructive(cmdline string) string {
	code, _ := codeOf(cmdline)
	parts, _, _ := parseShell(code)
	if fed := fedCode(cmdline, parts); fed != "" {
		if why := matchRule(destructive, sameDocker(fed)); why != "" {
			return why
		}
	}
	return p.destructiveIn(code, 0)
}

func (p *Policy) destructiveIn(code string, depth int) string {
	parts, subs, opaque := parseShell(code)
	if opaque || depth > 4 {
		return matchRule(destructive, sameDocker(code))
	}
	for _, sub := range subs {
		if why := p.destructiveIn(sub, depth+1); why != "" {
			return why
		}
	}
	cwd := p.LabDir
	for _, part := range parts {
		if v, _ := p.simple(append([]string(nil), part.args...), &cwd); v == Allow {
			continue
		}
		if why := matchRule(destructive, append(p.plainLines(part.args), sameDocker(strings.Join(part.args, " ")))...); why != "" {
			return why
		}
	}
	return ""
}

// risky are changes that ask even in Auto mode.
var risky = []rule{
	{regexp.MustCompile(`\brm\s([^\n;|&]*\s)?(-[a-zA-Z]*[rR][a-zA-Z]*|--rec\w*)(\s|$)`), "deletes folders"},
	{regexp.MustCompile(`\b(ufw|iptables|ip6tables|nft|firewall-cmd|pve-firewall)\b|/etc/pve/firewall|\.fw\b`), "changes a firewall"},
	{regexp.MustCompile(`\b(pct|qm)\s+(stop|shutdown|reboot|rollback|restore|resize|move[-_]volume|move[-_]disk|migrate|set|unlock|template)\b`), "stops, reboots or reshapes a guest"},
	{regexp.MustCompile(`\b(shutdown|reboot|poweroff|halt)\b`), "shuts down or reboots a machine"},
	{regexp.MustCompile(`\bdocker\s+(rm|rmi|kill|system\s+prune|image\s+(prune|rm|remove)|container\s+(prune|rm|remove|kill)|network\s+(rm|remove|prune))\b|\bdocker\s+compose\b[^\n;|&]*\b(down|rm|kill)\b`), "removes containers or images"},
	{regexp.MustCompile(`\bsystemctl\s+(stop|disable|mask|kill)\b`), "stops or disables a service"},
	{regexp.MustCompile(`\b(apt|apt-get)\s+(remove|purge|autoremove|dist-upgrade|full-upgrade)\b`), "removes or upgrades system packages"},
	{regexp.MustCompile(`\b(chmod|chown)\s+(-\w*R|--recursive)`), "changes permissions on a whole folder"},
	{regexp.MustCompile(`\bgit\s+(push|reset\s+--hard|clean)\b`), "rewrites or publishes git history"},
	{regexp.MustCompile(`\b(zfs|zpool)\s+(set|rollback|rename|export|import|create|offline|detach|replace)\b`), "changes storage pools"},
	{regexp.MustCompile(`\bpvesh\s+(create|set|delete)\b|\bpveum\b|\bpvesm\s+(add|set|remove|free)\b`), "changes Proxmox configuration"},
	{regexp.MustCompile(`/etc/(network/|pve/|hosts\b|fstab\b|ssh/sshd_config)|\bip\s+(link|addr|address|route)\s+(set|add|del|delete|flush)\b|\bif(up|down)\b`), "changes networking or system config"},
	{regexp.MustCompile(`\b(passwd|useradd|userdel|usermod|crontab\s+-r|truncate)\b`), "changes accounts or wipes a file"},
}

// awkWrites finds awk programs that run commands or write files; a > in a
// comparison (NR>1) is a read.
var awkWrites = regexp.MustCompile(`system\s*\(|\bprintf?\b[^;}\n]*(>|\|)|\|\s*getline|\|&|@\w+\s*\(`)

var sedWrites = regexp.MustCompile(`(^|[;{}\n])\s*[0-9,$/^.*\\]*\s*[weWR]\b|[/|,#@!:%+~][gpIiMm0-9]*[we]\b`)

// secretPath matches files that hold passwords, keys or tokens. Reading them
// is never a free read: it asks, and read-only runs skip it.
var secretPath = regexp.MustCompile(`(^|[\s/'"=*{,])([\w.-]*\.env(\.[\w.-]+)?|[\w.-]*secrets?[\w.-]*|[\w.-]*\.(key|pem|p12|pfx|kdbx)|id_(rsa|ed25519|ecdsa)[\w.]*|\.htpasswd|acme\.json|shadow|gshadow|credentials[\w.-]*|[\w.-]*token[\w.-]*|[\w.-]*passw(or)?d[\w.-]*|auth\.json|environ|\.netrc|\.pgpass)(\s|$|[|;&)'"},*])`)

// Secret says why a command line reads a secret file, naming the file, or
// "". Only the files a command reads count, not words in grep or sed
// patterns that filter secrets out, nor text that echo prints.
func (p *Policy) Secret(cmdline string) string {
	code, _ := codeOf(cmdline)
	return p.secretIn(code, 0)
}

var keyDirs = []string{"/etc/homie/", "/.codex/auth", "/.claude/.credentials", "/.ssh/"}

// SecretFile says why reading one file is not a free read, or "".
func SecretFile(name string) string { return secretFile(name) }

// secretFile says why one file name (or glob) is a secret, or "".
func secretFile(name string) string {
	for _, dir := range keyDirs {
		if strings.Contains(name, dir) {
			return "reads " + name + ", which holds Homie's or the system's keys"
		}
	}
	if secretPath.MatchString(name) || strings.Contains(name, "/secrets/") || strings.Contains(name, "/secret/") {
		return "reads " + name + ", which may hold passwords or keys"
	}
	return ""
}

func (p *Policy) secretIn(code string, depth int) string {
	parts, subs, opaque := parseShell(code)
	if opaque || depth > 4 {
		// Can't tell files from text here: look at the whole line.
		if m := secretPath.FindStringSubmatch(code); m != nil {
			return "reads " + strings.TrimSpace(m[2]) + ", which may hold passwords or keys"
		}
		for _, dir := range keyDirs {
			if strings.Contains(code, dir) {
				return "reads Homie's or the system's keys"
			}
		}
		return ""
	}
	for _, sub := range subs {
		if why := p.secretIn(sub, depth+1); why != "" {
			return why
		}
	}
	for _, part := range parts {
		if why := p.secretArgs(commandWords(part.args), depth); why != "" {
			return why
		}
		for _, t := range part.out {
			if why := secretFile(t); why != "" {
				return "writes" + strings.TrimPrefix(why, "reads")
			}
		}
	}
	return ""
}

// commandWords drops leading shell syntax, VAR=value and wrappers such as
// timeout, leaving the command that runs and its arguments.
func commandWords(args []string) []string {
	for len(args) > 0 {
		a := args[0]
		switch {
		case shellWords[a], strings.Contains(a, "=") && !strings.HasPrefix(a, "-"):
			args = args[1:]
		case strings.HasPrefix(a, "(") && len(a) > 1:
			args = append([]string{strings.TrimLeft(a, "(")}, args[1:]...)
		default:
			n, ok := wrappers[filepath.Base(a)]
			if !ok {
				return args
			}
			rest := args[1:]
			for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
				rest = rest[1:]
			}
			if len(rest) <= n {
				return nil
			}
			args = rest[n:]
		}
	}
	return args
}

// metaOnly commands look at names or sizes, never at what a file says.
var metaOnly = map[string]bool{
	"ls": true, "stat": true, "du": true, "test": true, "[": true, "[[": true, "file": true, "wc": true,
	"realpath": true, "readlink": true, "basename": true, "dirname": true, "mkdir": true, "tree": true,
	"echo": true, "printf": true, "cd": true, "which": true, "type": true,
}

// patternOpts take a value: a pattern (p), a file (f) or something else (o).
var patternOpts = map[string]byte{
	"-e": 'p', "--regexp": 'p', "-f": 'f', "--file": 'f', "-m": 'o', "--max-count": 'o', "-A": 'o', "-B": 'o', "-C": 'o',
	"-d": 'o', "-D": 'o', "-t": 'o', "-T": 'o', "-g": 'f', "--glob": 'f', "--include": 'f', "--exclude": 'o',
	"--exclude-dir": 'o', "-F": 'o', "-v": 0, "--type": 'o', "-n": 0,
}

func (p *Policy) secretArgs(args []string, depth int) string {
	if len(args) == 0 {
		return ""
	}
	cmd := filepath.Base(args[0])
	rest := args[1:]
	switch cmd {
	case "echo", "printf":
		for _, a := range rest {
			if secretVar.MatchString(a) {
				return "prints a password or key"
			}
		}
	case "printenv":
		for _, a := range rest {
			if secretName.MatchString(a) {
				return "prints a password or key"
			}
		}
	case "ps":
		if psEnv(rest) {
			return "prints the environment of every process, which may hold passwords"
		}
	}
	if metaOnly[cmd] {
		return ""
	}
	hidden := false
	if cmd == "lab" && len(rest) > 0 && rest[0] == "ro" {
		if i := slices.Index(rest, "--"); i >= 0 {
			if in := commandWords(rest[i+1:]); len(in) > 0 && filepath.Base(in[0]) == "docker" {
				cmd, rest, hidden = "docker", in[1:], true // lab hides the values it knows
			}
		}
	}
	switch cmd {
	case "docker", "docker-compose":
		if cmd == "docker-compose" {
			rest = append([]string{"compose"}, rest...)
		}
		if why := dockerSecret(rest, hidden); why != "" {
			return why
		}
	case "lab":
		if len(rest) == 0 {
			return ""
		}
		switch rest[0] {
		case "sh":
			// lab sh TARGET [--protected] 'script'
			for i := len(rest) - 1; i >= 2; i-- {
				if !strings.HasPrefix(rest[i], "--") {
					return p.secretIn(rest[i], depth+1)
				}
			}
			return ""
		case "ro", "run":
			for i, a := range rest {
				if a == "--" {
					return p.secretArgs(commandWords(rest[i+1:]), depth)
				}
			}
		case "list", "help", "monitor":
			return ""
		}
	case "sh", "bash", "zsh", "dash":
		for i, a := range rest {
			if a == "-c" || a == "-lc" {
				if i+1 < len(rest) {
					return p.secretIn(rest[i+1], depth+1)
				}
				return ""
			}
		}
	case "xargs":
		return p.secretArgs(xargsCommand(rest), depth)
	case "find":
		for _, a := range rest {
			if a == "-exec" || a == "-execdir" {
				goto all
			}
		}
		return "" // find lists names
	case "grep", "egrep", "fgrep", "rg", "zgrep", "sed", "awk", "gawk", "mawk":
		// The first plain word is a pattern or a script unless one was given
		// with -e (or -f for sed and awk). Patterns are not files.
		pattern := false
		invert := false
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if a == "--" {
				continue
			}
			if strings.HasPrefix(a, "-") && a != "-" {
				name, val, hasVal := strings.Cut(a, "=")
				kind, takes := patternOpts[name]
				if (cmd == "awk" || cmd == "gawk" || cmd == "mawk") && name == "-v" {
					kind, takes = 'o', true
				}
				if strings.HasPrefix(name, "--") || len(name) == 2 {
					if name == "-v" || name == "--invert-match" {
						invert = true
					}
				} else if strings.Contains(name, "v") && !strings.HasPrefix(cmd, "sed") && !strings.Contains(cmd, "awk") {
					invert = true
				}
				if takes && kind != 0 {
					if !hasVal && i+1 < len(rest) {
						i++
						val = rest[i]
					}
					switch kind {
					case 'p':
						pattern = true
						if why := secretPattern(cmd, val, invert); why != "" {
							return why
						}
					case 'f':
						if strings.HasPrefix(cmd, "sed") || strings.Contains(cmd, "awk") {
							pattern = true
						}
						if why := secretFile(val); why != "" {
							return why
						}
					}
				}
				continue
			}
			if !pattern {
				pattern = true
				if why := secretPattern(cmd, a, invert); why != "" {
					return why
				}
				continue
			}
			if why := secretFile(a); why != "" {
				return why
			}
		}
		return ""
	}
all:
	for _, a := range rest {
		if strings.Contains(a, "$(") || strings.Contains(a, "`") {
			// The file names come from another command; go by its text
			// (cat $(find / -name '*.env')).
			if m := secretPath.FindStringSubmatch(a); m != nil {
				return "reads " + strings.TrimSpace(m[2]) + " files, which may hold passwords or keys"
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			if _, v, ok := strings.Cut(a, "="); ok {
				a = v
			} else {
				continue
			}
		}
		if why := secretFile(a); why != "" {
			if certName(a) && p.certOnly([]string{a}, "", p.LabDir) {
				continue // a public certificate
			}
			return why
		}
	}
	return ""
}

// secretPattern: grep for "password" prints the lines that hold one, so it
// counts as reading secrets; sed and awk scripts and grep -v filters only
// remove them.
func secretPattern(cmd, pattern string, invert bool) string {
	if invert || strings.HasPrefix(cmd, "sed") || strings.Contains(cmd, "awk") {
		return ""
	}
	if secretPath.MatchString(pattern) {
		return "searches files for \"" + pattern + "\", which prints passwords or keys"
	}
	return ""
}

// xargsCommand returns the command xargs runs.
func xargsCommand(rest []string) []string {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			return rest[i:]
		}
		switch a {
		case "-I", "-n", "-P", "-d", "-L", "-s", "-a", "-E", "--delimiter", "--max-args", "--max-procs", "--arg-file":
			i++
		}
	}
	return nil
}

// Risky says why a command should ask even in Auto mode, or "". Only the
// parts that change something count: a read that mentions /etc/pve or a
// firewall file is still a read.
func (p *Policy) Risky(cmdline string) string {
	code, _ := codeOf(cmdline)
	_, bodies, _ := heredocs(unwrapShell(strings.TrimSpace(cmdline)))
	if why := p.riskyIn(code, bodies, 0); why != "" {
		return why
	}
	parts, _, _ := parseShell(code)
	if fed := fedCode(cmdline, parts); fed != "" {
		if why := matchRule(risky, sameDocker(fed)); why != "" {
			return why
		}
	}
	return p.Destructive(cmdline)
}

// fileWriters copy or write into the files named in their arguments.
var fileWriters = map[string]bool{"tee": true, "cp": true, "mv": true, "install": true, "ln": true, "truncate": true, "rsync": true, "dd": true}

// writesSecret says which credentials file a simple command writes, or "",
// and the local files it copies in (so a certificate can be told from a key).
func writesSecret(args []string) (string, []string) {
	args = commandWords(args)
	if len(args) == 0 {
		return "", nil
	}
	cmd, rest := filepath.Base(args[0]), args[1:]
	var srcs []string
	if cmd == "lab" && len(rest) >= 3 && rest[0] == "put" {
		if len(rest) > 3 {
			srcs = rest[3:4] // lab put TARGET PATH < SRC
		}
		rest = rest[2:3]
	} else if cmd == "lab" && len(rest) > 0 && (rest[0] == "run" || rest[0] == "ro") {
		for i, a := range rest {
			if a == "--" {
				dest, _ := writesSecret(rest[i+1:])
				return dest, nil // the sources are on the guest
			}
		}
		return "", nil
	} else if cmd == "sed" {
		inPlace := false
		for _, a := range rest {
			inPlace = inPlace || strings.HasPrefix(a, "-i") || a == "--in-place"
		}
		if !inPlace {
			return "", nil
		}
	} else if !fileWriters[cmd] {
		return "", nil
	}
	plain := []string{}
	for _, a := range rest {
		if strings.HasPrefix(a, "of=") {
			a = a[3:]
		}
		if !strings.HasPrefix(a, "-") {
			plain = append(plain, a)
		}
	}
	switch cmd {
	case "cp", "install", "mv", "rsync":
		// Only the last name is written; the others are copied from.
		if n := len(plain); n > 1 && secretFile(plain[n-1]) != "" {
			if srcs == nil {
				srcs = plain[:n-1]
			}
			return plain[n-1], srcs
		}
		return "", nil
	}
	for _, a := range plain {
		if secretFile(a) != "" {
			return a, srcs
		}
	}
	return "", nil
}

// certName says whether a file name may hold only certificates.
func certName(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".crt") || strings.HasSuffix(low, ".cer")
}

// certText says whether text is certificates and no private key.
func certText(t string) bool {
	return strings.Contains(t, "BEGIN CERTIFICATE") && !strings.Contains(t, "PRIVATE KEY")
}

// certOnly says whether everything copied into a .pem is public
// certificates: local source files or here-document text with BEGIN
// CERTIFICATE and no PRIVATE KEY. Unknown content counts as a key.
func (p *Policy) certOnly(srcs []string, body, cwd string) bool {
	if len(srcs) == 0 && body == "" {
		return false
	}
	if body != "" && !certText(body) {
		return false
	}
	for _, src := range srcs {
		if src == "" || strings.ContainsAny(src, "$`*?[{~") {
			return false
		}
		if !filepath.IsAbs(src) {
			if cwd == "" {
				return false
			}
			src = filepath.Join(cwd, src)
		}
		f, err := os.Open(src)
		if err != nil {
			return false
		}
		b := make([]byte, 1<<20)
		n, _ := io.ReadFull(f, b)
		f.Close()
		if !certText(string(b[:n])) {
			return false
		}
	}
	return true
}

func (p *Policy) riskyIn(code, bodies string, depth int) string {
	parts, subs, opaque := parseShell(code)
	if opaque || depth > 4 {
		return matchRule(risky, sameDocker(code))
	}
	for _, sub := range subs {
		if why := p.riskyIn(sub, "", depth+1); why != "" {
			return why
		}
	}
	cwd := p.LabDir
	for _, part := range parts {
		line := strings.Join(part.args, " ")
		v, _ := p.simple(append([]string(nil), part.args...), &cwd)
		writesOut := false
		for _, t := range part.out {
			line += " > " + t
			if !p.noteFile(t, cwd) {
				writesOut = true
			}
			if secretFile(t) != "" {
				var srcs []string
				if w := commandWords(part.args); len(w) > 1 && filepath.Base(w[0]) == "cat" {
					srcs = w[1:]
				}
				if !(certName(t) && p.certOnly(srcs, bodies, cwd)) {
					return "writes " + t + ", which holds passwords or keys"
				}
			}
		}
		if f, srcs := writesSecret(part.args); f != "" && !(certName(f) && p.certOnly(srcs, bodies, cwd)) {
			return "writes " + f + ", which holds passwords or keys"
		}
		if v == Allow && !writesOut {
			continue
		}
		if why := matchRule(risky, append(p.plainLines(part.args), sameDocker(line))...); why != "" {
			return why
		}
	}
	return ""
}

var plainRead = map[string]bool{
	"cat": true, "ls": true, "head": true, "tail": true, "wc": true, "grep": true, "egrep": true, "fgrep": true,
	"rg": true, "stat": true, "file": true, "du": true, "df": true, "pwd": true, "date": true, "echo": true,
	"printf": true, "tree": true, "which": true, "uname": true, "whoami": true, "id": true, "jq": true,
	"sort": true, "uniq": true, "cut": true, "tr": true, "column": true, "basename": true, "dirname": true,
	"realpath": true, "readlink": true, "true": true, "nl": true, "diff": true, "cmp": true, "env": false,
	"hostname": true, "nproc": true, "free": true, "uptime": true, "ps": true, "sha256sum": true, "test": true,
	"[": true, "[[": true, "read": true, "cd": true, "sleep": true, "seq": true, "paste": true, "comm": true, "md5sum": true,
	"sha1sum": true, "base64": true, "xxd": true, "od": true, "less": true, "more": true, "getent": true,
	"lsblk": true, "findmnt": true, "ss": true, "netstat": true, "nslookup": true, "dig": true, "host": true,
	"ping": true, "lscpu": true, "lsof": true, "top": true, "vmstat": true, "iostat": true, "dmesg": true,
	"printenv": true, "type": true, "yq": true, "fold": true, "rev": true, "tac": true,
	"expand": true, "fmt": true, "strings": true, "zcat": true, "zgrep": true, "bzcat": true, "xzcat": true,
	"wait": true, "false": true, "exit": true, "continue": true, "break": true, "local": true, "export": true, "set": true,
}

// shellWords are shell syntax that only joins commands; the command after
// them is what gets checked.
var shellWords = map[string]bool{
	"do": true, "then": true, "else": true, "elif": true, "if": true, "while": true, "until": true,
	"!": true, "{": true, "(": true, "time": true,
}

// shellEnds close a block and run nothing by themselves.
var shellEnds = map[string]bool{"done": true, "fi": true, "}": true, ")": true, "esac": true, ";;": true}

// wrappers run the command that follows them.
var wrappers = map[string]int{"timeout": 1, "nice": 0, "ionice": 0, "stdbuf": 0, "command": 0, "nohup": 0}

// Command decides about a shell command line.
func (p *Policy) Command(cmdline string) (Verdict, string) {
	// Here-document text is data (often the agent's own notes), so it is
	// left out of every check below.
	if why := p.OwnKeys(cmdline); why != "" {
		return Forbid, why
	}
	code, bodyRuns := codeOf(cmdline)
	parts, subs, opaque := parseShell(code)
	opaque = opaque || bodyRuns
	fed := fedCode(cmdline, parts)
	if opaque || fed != "" || runsText(parts) {
		// Command substitution, or text piped into a shell, can hide a
		// command, so check the whole line, with code fed on stdin.
		if why := matchRule(blocked, sameDocker(code+"\n"+fed)); why != "" {
			return Forbid, why
		}
	}
	for _, bad := range []string{"/etc/homie", ".ssh/", "/.codex/", "/.claude/"} {
		if strings.Contains(code, bad) && writes(code) {
			return Forbid, "Homie's own settings and keys are changed from the web app, not by the agent"
		}
	}
	verdict := Allow
	// $(...) runs a command of its own: it counts like any other part.
	for _, sub := range subs {
		v, why := p.Command(sub)
		if v == Forbid {
			return Forbid, why
		}
		if v > verdict {
			verdict = v
		}
	}
	cwd := p.LabDir
	notes := false
	for _, part := range parts {
		v, why := p.simple(part.args, &cwd)
		if v == Allow && why == NoteWrite {
			notes = true
		}
		for _, t := range part.out {
			if !p.noteFile(t, cwd) {
				if v < Ask {
					v = Ask
				}
			} else {
				notes = true
			}
		}
		if v == Forbid {
			return Forbid, why
		}
		if v > verdict {
			verdict = v
		}
	}
	if opaque {
		verdict = Ask
	}
	if why := p.Secret(code); why != "" {
		if hit := p.ProtectedHit(code); hit != "" {
			return Protected, hit
		}
		return Ask, why
	}
	if hit := p.ProtectedHit(code); hit != "" && verdict != Allow {
		return Protected, hit
	}
	if verdict == Allow && notes {
		return Allow, NoteWrite
	}
	return verdict, ""
}

// NoteWrite is Command's reason when an allowed command writes the agent's
// own lab notes (shown as "notes", not "read").
const NoteWrite = "writes lab notes"

// runners run text they are given as commands.
var runners = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "eval": true, "xargs": true, "source": true, ".": true, "parallel": true}

func runsText(parts []shellPart) bool {
	for _, part := range parts {
		for _, a := range part.args {
			if runners[filepath.Base(a)] {
				return true
			}
		}
	}
	return false
}

// codeOf unwraps `bash -lc '...'` and drops here-document bodies. bodyRuns
// is true when a body runs commands itself ($(...) in an unquoted body) or
// can't be read.
func codeOf(cmdline string) (code string, bodyRuns bool) {
	return stripHeredocs(unwrapShell(strings.TrimSpace(cmdline)))
}

// interpreters run what they are fed: a here-document given to them is
// code, not notes.
var interpreters = map[string]bool{"python": true, "python3": true, "perl": true, "ruby": true, "node": true, "php": true}

// fedCode returns the here-document text of a line when an interpreter or
// shell reads it, so the checks can look at it like the rest of the command.
func fedCode(cmdline string, parts []shellPart) string {
	_, bodies, _ := heredocs(unwrapShell(strings.TrimSpace(cmdline)))
	if bodies == "" {
		return ""
	}
	for _, part := range parts {
		if readsStdinCode(commandWords(part.args)) {
			return bodies
		}
	}
	return ""
}

// readsStdinCode says whether a command runs code it reads on stdin
// (python3 -, bash with no script, lab sh with no script).
func readsStdinCode(args []string) bool {
	if len(args) == 0 {
		return false
	}
	cmd, rest := filepath.Base(args[0]), args[1:]
	plain := []string{}
	for _, a := range rest {
		if a == "-c" || a == "-lc" || a == "-e" || a == "-m" {
			return false
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			plain = append(plain, a)
		}
	}
	switch {
	case cmd == "lab" && len(rest) > 0 && rest[0] == "sh":
		return len(plain) <= 2
	case cmd == "lab":
		for i, a := range rest {
			if a == "--" {
				return readsStdinCode(commandWords(rest[i+1:]))
			}
		}
		return false
	case interpreters[cmd] || runners[cmd] && cmd != "xargs" && cmd != "parallel":
		return len(plain) == 0 || plain[0] == "-"
	}
	return false
}

// noteFile says whether a redirect target is one of the agent's own lab
// notes, which it writes freely in every mode. cwd is "" when the command
// moved somewhere this check can't follow.
func (p *Policy) noteFile(path, cwd string) bool {
	if path == "" || strings.ContainsAny(path, "$`*?[{~") {
		return false
	}
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return false
		}
		path = filepath.Join(cwd, path)
	}
	v, _ := p.Edit(path)
	return v == Allow
}

// inLab says whether path (after cwd) is inside the lab notes folder.
func (p *Policy) inLab(path, cwd string) bool {
	if path == "" || strings.ContainsAny(path, "$`*?[{~") {
		return false
	}
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return false
		}
		path = filepath.Join(cwd, path)
	}
	rel, err := filepath.Rel(p.LabDir, filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func writes(s string) bool {
	return strings.Contains(s, ">") || regexp.MustCompile(`\b(rm|mv|cp|tee|sed\s+-i|chmod|chown|install|truncate)\b`).MatchString(s)
}

func (p *Policy) simple(args []string, cwd *string) (Verdict, string) {
	if len(args) == 0 {
		return Allow, ""
	}
	// Shell syntax and leading VAR=value assignments.
	safe, loaded := true, false
	for len(args) > 0 {
		a := args[0]
		switch {
		case shellWords[a]:
			args = args[1:]
		case strings.HasPrefix(a, "(") && len(a) > 1:
			args[0] = strings.TrimLeft(a, "(")
		case strings.Contains(a, "=") && !strings.HasPrefix(a, "-"):
			name, _, _ := strings.Cut(a, "=")
			name = strings.TrimSuffix(name, "+")
			safe = safe && safeVar.MatchString(name)
			loaded = loaded || loadedVar.MatchString(name)
			args = args[1:]
		default:
			goto checked
		}
	}
checked:
	if loaded || !safe && len(args) > 0 && !shellEnds[args[0]] {
		return Ask, "" // a variable can make the next command run another program
	}
	if len(args) == 0 || shellEnds[args[0]] {
		return Allow, ""
	}
	// for VAR in WORDS: the words are data (command substitution in them is
	// caught as opaque).
	if args[0] == "for" {
		return Allow, ""
	}
	if n, ok := wrappers[filepath.Base(args[0])]; ok {
		rest := args[1:]
		for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
			rest = rest[1:]
		}
		if len(rest) > n {
			if filepath.Base(args[0]) == "command" && len(args) > 1 && (args[1] == "-v" || args[1] == "-V") {
				return Allow, ""
			}
			return p.simple(rest[n:], cwd)
		}
		return Allow, ""
	}
	cmd := filepath.Base(args[0])
	rest := args[1:]
	// Forbidden patterns count where they run, not in text a read command
	// prints or searches for (echo "never use --remove-orphans").
	if !plainRead[cmd] || cmd == "env" {
		if why := matchRule(blocked, append(p.plainLines(args), sameDocker(strings.Join(args, " ")))...); why != "" {
			return Forbid, why
		}
	}
	if strings.HasPrefix(args[0], "#") {
		return Allow, "" // a comment
	}
	switch cmd {
	case "python3", "python":
		if len(rest) >= 2 && rest[0] == "-m" && rest[1] == "json.tool" {
			plain := 0
			for _, a := range rest[2:] {
				if !strings.HasPrefix(a, "-") {
					plain++
				}
			}
			if plain > 1 {
				return Ask, "" // the second name is written
			}
			return Allow, "" // pretty-prints JSON
		}
		return Ask, ""
	case "xargs":
		if inner := xargsCommand(rest); len(inner) > 0 {
			return p.simple(inner, cwd)
		}
		return Allow, "" // xargs alone runs echo
	case "cd":
		dir := ""
		if len(rest) > 0 {
			dir = rest[len(rest)-1]
		}
		if dir == "" || !p.inLab(dir, *cwd) {
			*cwd = "" // left the lab folder: relative paths can't be checked
		} else if filepath.IsAbs(dir) {
			*cwd = filepath.Clean(dir)
		} else {
			*cwd = filepath.Join(*cwd, dir)
		}
		return Allow, ""
	case "tee":
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") && !p.noteFile(a, *cwd) {
				return Ask, ""
			}
		}
		return Allow, NoteWrite
	case "mkdir":
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") && !p.inLab(a, *cwd) {
				return Ask, ""
			}
		}
		return Allow, ""
	case "awk", "gawk", "mawk":
		for _, a := range rest {
			option := strings.HasPrefix(a, "-") && a != "-" && a != "--" && a != "-e" && !strings.HasPrefix(a, "-F") && !strings.HasPrefix(a, "-v")
			if awkWrites.MatchString(a) || option {
				return Ask, ""
			}
		}
		return Allow, ""
	case "systemctl":
		for _, a := range rest {
			if strings.HasPrefix(a, "-") {
				continue
			}
			switch a {
			case "status", "show", "list-units", "list-unit-files", "list-timers", "is-active", "is-enabled", "is-failed", "cat":
				return Allow, ""
			}
			return Ask, ""
		}
		return Allow, ""
	case "journalctl":
		for _, a := range rest {
			if a == "-f" || a == "--follow" || strings.HasPrefix(a, "--vacuum") || a == "--rotate" || a == "--flush" ||
				strings.HasPrefix(a, "--cu") && a != "--cursor" || strings.HasPrefix(a, "--up") || strings.HasPrefix(a, "--se") || a == "--sync" || strings.HasPrefix(a, "--rel") {
				return Ask, ""
			}
		}
		return Allow, ""
	case "ip":
		if !ipReads(rest) {
			return Ask, ""
		}
		return Allow, ""
	case "docker":
		words := dockerWords(rest)
		if len(words) > 0 {
			switch words[0] {
			case "ps", "images", "inspect", "version", "info", "stats", "top", "port", "diff":
				return Allow, ""
			case "logs":
				for _, a := range rest {
					if a == "-f" || a == "--follow" {
						return Ask, ""
					}
				}
				return Allow, ""
			case "compose":
				words = composeWords(words[1:])
				if len(words) == 0 {
					return Allow, ""
				}
				switch words[0] {
				case "config":
					for _, a := range words[1:] {
						if hasShort(a, "o") || strings.HasPrefix(a, "--output") {
							return Ask, ""
						}
					}
					return Allow, ""
				case "ls", "ps", "images", "top", "version":
					return Allow, ""
				}
			case "container", "image", "network", "volume":
				if len(words) > 1 && (words[1] == "ls" || words[1] == "inspect" || words[1] == "list") {
					return Allow, ""
				}
			}
		}
		return Ask, ""
	case "sudo":
		return Forbid, "don't use sudo; the lab command adds it where it is needed"
	case "ssh", "scp", "pct", "qm", "pvesh":
		return Forbid, "reach the node and guests through the lab command (lab ro, lab run, lab sh, lab put)"
	case "lab":
		if len(rest) == 0 {
			return Allow, ""
		}
		switch rest[0] {
		case "list", "help", "-h", "--help", "monitor":
			return Allow, ""
		case "ro":
			return Allow, "" // lab checks that the command is read-only
		}
		return Ask, ""
	case "git":
		if p.gitReads(rest, *cwd) {
			return Allow, "" // the lab notes repo is the agent's own memory
		}
		return Ask, ""
	case "find":
		for _, a := range rest {
			if a == "-delete" || strings.HasPrefix(a, "-exec") || strings.HasPrefix(a, "-ok") || strings.HasPrefix(a, "-fprint") || a == "-fls" {
				return Ask, ""
			}
		}
		return Allow, ""
	case "sed":
		if !sedReads(rest) {
			return Ask, ""
		}
		return Allow, ""
	case "curl":
		if !curlReads(rest) {
			return Ask, ""
		}
		return Allow, ""
	case "export", "local", "read":
		for _, a := range rest {
			name, _, _ := strings.Cut(a, "=")
			if loadedVar.MatchString(name) {
				return Ask, ""
			}
		}
		return Allow, ""
	}
	if writesAnyway(cmd, rest) {
		return Ask, ""
	}
	if plainRead[cmd] {
		if cmd == "tail" {
			for _, a := range rest {
				if a == "-f" || a == "-F" || a == "--follow" {
					return Ask, ""
				}
			}
		}
		return Allow, ""
	}
	return Ask, ""
}

// Edit decides about writing a file.
func (p *Policy) Edit(path string) (Verdict, string) {
	if path == "" {
		return Ask, ""
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		clean = filepath.Join(p.LabDir, clean)
	}
	for _, bad := range []string{"/etc/homie", filepath.Join(p.Home, ".ssh"), filepath.Join(p.Home, ".codex"), filepath.Join(p.Home, ".claude")} {
		if clean == bad || strings.HasPrefix(clean, bad+"/") {
			return Forbid, "Homie's own settings and keys are changed from the web app, not by the agent"
		}
	}
	if p.OwnFile(clean) != "" {
		return Forbid, ownKeysReason
	}
	rel, err := filepath.Rel(p.LabDir, clean)
	if err != nil || strings.HasPrefix(rel, "..") {
		return Ask, ""
	}
	switch {
	case rel == "inventory.md", rel == "questions.md", rel == "standards.md",
		strings.HasPrefix(rel, "notes/"), strings.HasPrefix(rel, "checks/"),
		strings.HasPrefix(rel, ".agents/skill-drafts/"):
		return Allow, ""
	}
	return Ask, ""
}

// unwrapShell turns `/bin/bash -lc 'cmd'` into `cmd`.
func unwrapShell(s string) string {
	for i := 0; i < 2; i++ {
		words, _ := splitWords(s)
		if len(words) == 3 && (strings.HasSuffix(words[0], "sh")) && (words[1] == "-lc" || words[1] == "-c") {
			s = words[2]
			continue
		}
		break
	}
	return s
}

// shellPart is one simple command and the files its output is redirected to.
type shellPart struct {
	args []string
	out  []string
}

// splitShell splits a command line on ;, &&, || and | into simple commands.
// opaque is true when the line has command substitution or a redirect to a
// file, which this check can't see through.
func splitShell(s string) (cmds [][]string, opaque bool) {
	parts, subs, opaque := parseShell(s)
	opaque = opaque || len(subs) > 0
	for _, p := range parts {
		cmds = append(cmds, p.args)
		if len(p.out) > 0 {
			opaque = true
		}
	}
	return cmds, opaque
}

// parseShell is splitShell that also returns where output is redirected and
// the command substitutions ($(...) and `...`), which the caller checks as
// commands of their own. opaque is true only for quoting it can't follow.
func parseShell(s string) (cmds []shellPart, subs []string, opaque bool) {
	var cur []string
	var out []string
	var word strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			cur = append(cur, word.String())
			word.Reset()
			inWord = false
		}
	}
	flushCmd := func() {
		flushWord()
		if len(cur) > 0 || len(out) > 0 {
			cmds = append(cmds, shellPart{cur, out})
		}
		cur, out = nil, nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return cmds, subs, true
			}
			word.WriteString(s[i+1 : i+1+j])
			inWord = true
			i += j + 1
		case c == '"':
			j := i + 1
			for ; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' {
					j++
				} else if s[j] == '$' && j+1 < len(s) && s[j+1] == '(' || s[j] == '`' {
					inner, end := substAt(s, j)
					if end < 0 {
						return cmds, subs, true
					}
					if inner != "" {
						subs = append(subs, inner)
					}
					j = end
				}
			}
			if j >= len(s) {
				return cmds, subs, true
			}
			word.WriteString(s[i+1 : j])
			inWord = true
			i = j
		case c == '\\' && i+1 < len(s):
			word.WriteByte(s[i+1])
			inWord = true
			i++
		case c == '`', c == '$' && i+1 < len(s) && s[i+1] == '(':
			inner, end := substAt(s, i)
			if end < 0 {
				return cmds, subs, true
			}
			if inner != "" {
				subs = append(subs, inner)
			}
			word.WriteString(s[i : end+1])
			inWord = true
			i = end
		case c == ';' || c == '\n' || c == '|' || c == '&' || c == '(' || c == ')':
			flushCmd()
			if i+1 < len(s) && (s[i+1] == '&' || s[i+1] == '|') {
				i++
			}
		case c == '>' || c == '<':
			// 2>&1, >/dev/null and 2>/dev/null are harmless.
			restS := s[i+1:]
			if strings.HasPrefix(restS, "&") {
				i++
				for i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
					i++
				}
				continue
			}
			trim := strings.TrimLeft(restS, " ")
			if strings.HasPrefix(trim, "/dev/null") {
				i += len(restS) - len(trim) + len("/dev/null")
				if inWord && (word.String() == "2" || word.String() == "1") {
					word.Reset()
					inWord = false
				}
				continue
			}
			if inWord && (word.String() == "2" || word.String() == "1") {
				word.Reset()
				inWord = false
			}
			if c == '>' {
				// Read the target file name.
				flushWord()
				j := i + 1
				if j < len(s) && (s[j] == '>' || s[j] == '|') {
					j++
				}
				for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
					j++
				}
				var t strings.Builder
				for j < len(s) && !strings.ContainsRune(" \t\n;&|()<>", rune(s[j])) {
					switch s[j] {
					case '\'', '"':
						k := strings.IndexByte(s[j+1:], s[j])
						if k < 0 {
							return cmds, subs, true
						}
						t.WriteString(s[j+1 : j+1+k])
						j += k + 2
						continue
					case '\\':
						j++
					}
					if j < len(s) {
						t.WriteByte(s[j])
					}
					j++
				}
				out = append(out, t.String())
				if t.Len() == 0 {
					opaque = true
				}
				i = j - 1
			}
		case c == ' ' || c == '\t':
			flushWord()
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	flushCmd()
	return cmds, subs, opaque
}

// substAt reads the command substitution starting at s[i] ($( or `) and
// returns its inner text and the index of its last byte, or -1 when it
// doesn't end. Arithmetic $((...)) has no command, so inner is "".
func substAt(s string, i int) (string, int) {
	if s[i] == '`' {
		for j := i + 1; j < len(s); j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == '`' {
				return s[i+1 : j], j
			}
		}
		return "", -1
	}
	arith := i+2 < len(s) && s[i+2] == '('
	depth := 0
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return "", -1
			}
			j += k + 1
		case '"':
			for j++; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' {
					j++
				} else if s[j] == '$' && j+1 < len(s) && s[j+1] == '(' || s[j] == '`' {
					_, end := substAt(s, j)
					if end < 0 {
						return "", -1
					}
					j = end
				}
			}
			if j >= len(s) {
				return "", -1
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				if arith {
					if strings.Contains(s[i+3:j], "$(") || strings.Contains(s[i+3:j], "`") {
						return "", -1
					}
					return "", j
				}
				return s[i+2 : j], j
			}
		}
	}
	return "", -1
}

// stripHeredocs removes here-document bodies, keeping the command lines
// around them. bodyRuns is true when an unquoted body has command
// substitution (the shell runs it) or a body never ends.
func stripHeredocs(s string) (string, bool) {
	code, _, bodyRuns := heredocs(s)
	return code, bodyRuns
}

// heredocs is stripHeredocs that also returns the bodies' text.
func heredocs(s string) (string, string, bool) {
	if !strings.Contains(s, "<<") {
		return s, "", false
	}
	var bodies strings.Builder
	type doc struct {
		delim        string
		quoted, dash bool
	}
	var b strings.Builder
	var pending []doc
	bodyRuns := false
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
			b.WriteByte(c)
		case c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			i++
			b.WriteByte(s[i])
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|(", s[i-1]) >= 0):
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				j = len(s) - i
			}
			b.WriteString(s[i : i+j])
			i += j - 1
		case c == '<' && strings.HasPrefix(s[i:], "<<") && !strings.HasPrefix(s[i:], "<<<") && (i == 0 || s[i-1] != '<'):
			j := i + 2
			d := doc{}
			if j < len(s) && s[j] == '-' {
				d.dash = true
				j++
			}
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			var delim strings.Builder
			for j < len(s) && !strings.ContainsRune(" \t\n;&|()<>", rune(s[j])) {
				switch s[j] {
				case '\'', '"':
					k := strings.IndexByte(s[j+1:], s[j])
					if k < 0 {
						return s, s, true
					}
					delim.WriteString(s[j+1 : j+1+k])
					d.quoted = true
					j += k + 2
					continue
				case '\\':
					d.quoted = true
					j++
				}
				if j < len(s) {
					delim.WriteByte(s[j])
				}
				j++
			}
			d.delim = delim.String()
			if d.delim == "" {
				return s, s, true
			}
			pending = append(pending, d)
			b.WriteByte(' ')
			i = j - 1
		case c == '\n' && len(pending) > 0:
			b.WriteByte('\n')
			pos := i + 1
			for _, d := range pending {
				found := false
				for pos < len(s) {
					end := strings.IndexByte(s[pos:], '\n')
					next := len(s)
					if end >= 0 {
						next = pos + end + 1
						end += pos
					} else {
						end = len(s)
					}
					line := s[pos:end]
					pos = next
					if d.dash {
						line = strings.TrimLeft(line, "\t")
					}
					if line == d.delim {
						found = true
						break
					}
					bodies.WriteString(line)
					bodies.WriteByte('\n')
					if !d.quoted && (strings.Contains(line, "$(") || strings.Contains(line, "`")) {
						bodyRuns = true
					}
				}
				if !found {
					return b.String(), bodies.String(), true
				}
			}
			pending = nil
			i = pos - 1
		default:
			b.WriteByte(c)
		}
	}
	if len(pending) > 0 {
		bodyRuns = true
	}
	return b.String(), bodies.String(), bodyRuns
}

func splitWords(s string) ([]string, bool) {
	cmds, opaque := splitShell(s)
	if len(cmds) != 1 {
		return nil, true
	}
	return cmds[0], opaque
}
