package agent

import (
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// This file holds the checks that look at a command's options rather than
// its text: Homie's own keys, reads that turn into writes, and deletions
// spelled in less common ways. bin/lab has the same rules for the commands
// it sends out; tests/policy_cases.json keeps the two in step.

const ownKeysReason = "Homie's own keys and saved sign-ins are off limits to the assistant in every mode"
const ownEnvReason = "Homie's environment holds its AI sign-in; print one variable by name instead (printenv NAME)"

// ownPaths hold the session key, password hash, AI sign-ins and SSH key.
func (p *Policy) ownPaths() []string {
	out := []string{}
	if p.DataDir != "" {
		out = append(out, filepath.Clean(p.DataDir))
	}
	if p.Home != "" && p.Home != "/" {
		out = append(out, filepath.Join(p.Home, ".ssh"), filepath.Join(p.Home, ".codex/auth.json"), filepath.Join(p.Home, ".claude/.credentials.json"))
	}
	return out
}

var braces = regexp.MustCompile(`\{[^{}]*\}`)

var procRoot = regexp.MustCompile(`^/proc/[^/]+/root(/|$)`)

// place is where a command runs: its folder ("" when unknown), and whether
// that is another machine, where ~ is not Homie's home.
type place struct {
	cwd    string
	remote bool
}

// pathsIn finds the paths in one word, made absolute: --file=/x, a/../b or
// a path quoted inside a script.
func (p *Policy) pathsIn(word string, at place) []string {
	if !at.remote {
		word = strings.NewReplacer("${HOME}", p.Home, "$HOME", p.Home).Replace(word)
	}
	word = braces.ReplaceAllString(word, "*")
	var out []string
	for _, tok := range strings.FieldsFunc(word, func(r rune) bool { return strings.ContainsRune("=:,;\"'`()<>|&@ \t\n", r) }) {
		if name := "~" + filepath.Base(p.Home); tok == name || strings.HasPrefix(tok, name+"/") {
			tok = p.Home + tok[len(name):]
		} else if !at.remote && (tok == "~" || strings.HasPrefix(tok, "~/")) {
			tok = p.Home + tok[1:]
		} else if !filepath.IsAbs(tok) && at.cwd != "" && !strings.HasPrefix(tok, "-") {
			tok = filepath.Join(at.cwd, tok)
		}
		if filepath.IsAbs(tok) {
			out = append(out, procRoot.ReplaceAllString(filepath.Clean(tok), "/"))
		}
	}
	return out
}

func segments(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
}

// ownPath says whether a word names one of Homie's own key files or their
// folders, also through a glob. With above set, folders that contain them
// count too, for commands that read everything below a folder.
func (p *Policy) ownPath(word string, above bool, at place) bool {
	for _, path := range p.pathsIn(word, at) {
		have := segments(path)
		for _, own := range p.ownPaths() {
			want := segments(own)
			if len(have) < len(want) && !above {
				continue
			}
			match := true
			for i := range min(len(have), len(want)) {
				if ok, err := filepath.Match(have[i], want[i]); (err != nil || !ok) && have[i] != want[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

// each calls fn for every simple command in code, including the ones other
// commands run (lab, sh -c, xargs, env, find -exec, docker exec). remote is
// true for commands that run on a guest or the node. It stops at the first
// answer. opaque gets text that can't be split into commands.
func (p *Policy) each(code string, remote bool, depth int, fn func(args, out []string, remote bool) string, opaque func(string) string) string {
	parts, subs, hidden := parseShell(code)
	if hidden || depth > 6 {
		return opaque(code)
	}
	for _, sub := range subs {
		if why := p.each(sub, remote, depth+1, fn, opaque); why != "" {
			return why
		}
	}
	for _, part := range parts {
		if why := p.eachArgs(part.args, part.out, remote, depth, fn, opaque); why != "" {
			return why
		}
	}
	return ""
}

func (p *Policy) eachArgs(raw, out []string, remote bool, depth int, fn func(args, out []string, remote bool) string, opaque func(string) string) string {
	if why := fn(raw, out, remote); why != "" || depth > 6 {
		return why
	}
	args := commandWords(raw)
	if len(args) == 0 {
		return ""
	}
	inner := func(args []string, remote bool) string {
		if len(args) == 0 {
			return ""
		}
		return p.eachArgs(args, nil, remote, depth+1, fn, opaque)
	}
	cmd, rest := filepath.Base(args[0]), args[1:]
	switch cmd {
	case "lab":
		if len(rest) > 1 && rest[0] == "sh" {
			for i := len(rest) - 1; i >= 2; i-- {
				if !strings.HasPrefix(rest[i], "--") {
					return p.each(rest[i], true, depth+1, fn, opaque)
				}
			}
		} else if i := slices.Index(rest, "--"); i >= 0 {
			return inner(rest[i+1:], true)
		}
	case "sh", "bash", "zsh", "dash":
		for i, a := range rest {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c") && i+1 < len(rest) {
				return p.each(rest[i+1], remote, depth+1, fn, opaque)
			}
		}
	case "eval":
		return p.each(strings.Join(rest, " "), remote, depth+1, fn, opaque)
	case "xargs":
		return inner(xargsCommand(rest), remote)
	case "env", "sudo":
		return inner(envCommand(rest), remote)
	case "find":
		for i, a := range rest {
			if a == "-exec" || a == "-execdir" || a == "-ok" || a == "-okdir" {
				return inner(rest[i+1:], remote)
			}
		}
	case "docker":
		words := dockerWords(rest)
		if len(words) > 1 && words[0] == "exec" {
			i := 1
			for i < len(words) && strings.HasPrefix(words[i], "-") {
				if slices.Contains([]string{"-e", "--env", "-u", "--user", "-w", "--workdir", "--env-file"}, words[i]) {
					i++
				}
				i++
			}
			if i+1 < len(words) {
				return inner(words[i+1:], true)
			}
		}
	}
	return ""
}

// envCommand returns the command env runs, or nil when it only prints.
func envCommand(rest []string) []string {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "-u" || a == "-C" || a == "--unset" || a == "--chdir":
			i++
		case strings.HasPrefix(a, "-"), strings.Contains(a, "="):
		default:
			return rest[i:]
		}
	}
	return nil
}

// dockerWords drops docker's global options, so the first word is the
// subcommand.
func dockerWords(rest []string) []string {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			return rest[i:]
		}
		switch a {
		case "-H", "--host", "--context", "-c", "--config", "-l", "--log-level", "--tlscacert", "--tlscert", "--tlskey":
			i++
		}
	}
	return nil
}

// composeWords is dockerWords for the options of docker compose itself.
func composeWords(rest []string) []string {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			return rest[i:]
		}
		switch a {
		case "-f", "--file", "-p", "--project-name", "--project-directory", "--env-file", "--profile", "--ansi", "--progress", "--parallel":
			i++
		}
	}
	return nil
}

func hasShort(a string, flags string) bool {
	return len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsAny(a[1:], flags)
}

// readsBelow says whether a command reads or copies whole folders.
func readsBelow(cmd string, rest []string) bool {
	switch cmd {
	case "rg", "tar", "rsync", "zip", "ag", "ack":
		return true
	case "grep", "egrep", "fgrep", "cp", "diff", "find":
		for _, a := range rest {
			if hasShort(a, "rR") && cmd != "find" || cmd == "cp" && hasShort(a, "a") || strings.HasPrefix(a, "--rec") || strings.HasPrefix(a, "--deref") ||
				a == "--archive" || strings.HasPrefix(a, "-exec") || strings.HasPrefix(a, "-ok") {
				return true
			}
		}
	}
	return false
}

// OwnKeys says why a command would reach Homie's own keys, or "". These are
// refused in every mode: whoever holds them can sign in as the owner.
func (p *Policy) OwnKeys(cmdline string) string {
	cmdline = unwrapShell(strings.TrimSpace(cmdline))
	code, bodies, _ := heredocs(cmdline)
	parts, subs, _ := parseShell(code)
	at := place{cwd: p.LabDir}
	text := func(s string) string {
		if p.ownPath(s, false, place{cwd: at.cwd}) || strings.Contains(s, "CLAUDE_CODE_OAUTH_TOKEN") {
			return ownKeysReason
		}
		return ""
	}
	if bodies != "" && fedCode(cmdline, parts) != "" {
		if why := text(bodies); why != "" {
			return why
		}
	}
	// Listing names is fine, unless another command then reads them.
	namesRead := len(subs) > 0
	for _, part := range parts {
		if w := commandWords(part.args); len(w) > 0 && (runners[filepath.Base(w[0])] || w[0] == "read") {
			namesRead = true
		}
	}
	return p.each(code, false, 0, func(raw, out []string, remote bool) string {
		here := place{cwd: at.cwd}
		if remote {
			here = place{remote: true}
		}
		for _, t := range out {
			if p.ownPath(t, false, here) {
				return ownKeysReason
			}
		}
		for _, a := range raw {
			if strings.Contains(a, "CLAUDE_CODE_OAUTH_TOKEN") {
				return ownKeysReason
			}
		}
		args := commandWords(raw)
		cmd := ""
		var rest []string
		if len(args) > 0 {
			cmd, rest = filepath.Base(args[0]), args[1:]
		}
		if cmd == "homie" && !(len(rest) > 0 && (rest[0] == "monitor" || rest[0] == "version")) {
			return "Homie's own password and setup are changed by its owner, not by the assistant"
		}
		names := metaOnly[cmd] && cmd != "cd" || cmd == "find" && !readsBelow(cmd, rest)
		if namesRead && !remote {
			names = false
		}
		if cmd == "lab" && len(rest) > 0 && rest[0] != "put" {
			// What it runs is checked by itself. The local shell fills in ~.
			names = true
			for _, a := range rest {
				if rest[0] != "sh" && strings.ContainsAny(a, "~$") && p.ownPath(a, false, here) {
					return ownKeysReason
				}
			}
		}
		if !names {
			below := !remote && readsBelow(cmd, rest)
			for _, a := range raw {
				if p.ownPath(a, false, here) || below && p.ownPath(a, true, here) {
					return ownKeysReason
				}
			}
		}
		if remote {
			return ""
		}
		if (cmd == "cd" || cmd == "pushd") && len(rest) > 0 {
			at.cwd = ""
			if to := p.pathsIn(rest[len(rest)-1], here); len(to) == 1 {
				at.cwd = to[0]
			}
		}
		return ownEnv(cmd, rest)
	}, text)
}

var procEnviron = regexp.MustCompile(`/proc/[^/\s]+/(task/[^/\s]+/)?environ`)
var envWord = regexp.MustCompile(`(^|[^.\w"/-])env\b|\$ENV\b|\bENVIRON\b|\bstrenv\b`)

// ownEnv: every program the assistant starts inherits the AI sign-in, so
// commands that print the whole environment are refused.
func ownEnv(cmd string, rest []string) string {
	for _, a := range rest {
		if procEnviron.MatchString(a) {
			return ownEnvReason
		}
	}
	switch cmd {
	case "printenv", "env", "export", "declare", "typeset", "set":
		if dumpsEnv(cmd, rest) {
			return ownEnvReason
		}
	case "jq", "yq", "awk", "gawk", "mawk":
		for _, a := range rest {
			if envWord.MatchString(a) {
				return ownEnvReason
			}
		}
	case "ps":
		if psEnv(rest) {
			return ownEnvReason
		}
	}
	return ""
}

func dumpsEnv(cmd string, rest []string) bool {
	switch cmd {
	case "printenv":
		return !slices.ContainsFunc(rest, func(a string) bool { return !strings.HasPrefix(a, "-") })
	case "env":
		return len(envCommand(rest)) == 0
	case "set":
		return len(rest) == 0
	case "export", "declare", "typeset":
		return !slices.ContainsFunc(rest, func(a string) bool { return !strings.HasPrefix(a, "-") })
	}
	return false
}

var psLetters = regexp.MustCompile(`^[a-zA-Z]+$`)

// psEnv: `ps auxe` prints every process's environment; `ps -e` doesn't.
func psEnv(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") && psLetters.MatchString(a) && strings.Contains(a, "e") {
			return true
		}
		if strings.HasPrefix(a, "--") && !strings.Contains(a, "=") || !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "oOCpuUGgtskN") {
			i++ // the next word is this option's value
		}
	}
	return false
}

var secretVar = regexp.MustCompile(`(?i)\$\{?\w*(token|secret|passw|api_?key|private_?key)\w*(\}|[^\w:]|$|:[^+])`)
var secretName = regexp.MustCompile(`(?i)token|secret|passw|api_?key|private_?key`)

// ---------------------------------------------------------------- secrets

// These parts of a docker inspect template print the environment.
var formatEnv = regexp.MustCompile(`\.Env\b|\.Config\s*[})|]|(\{\{|\s|\()[.$]\s*[})|]|\bindex\b`)

// dockerSecret says why a docker command prints passwords from container
// settings, or "". hidden is true when lab hides the values in the output.
func dockerSecret(rest []string, hidden bool) string {
	words := dockerWords(rest)
	if len(words) == 0 {
		return ""
	}
	if words[0] == "container" {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	switch words[0] {
	case "inspect":
		format, given := "", false
		for i, a := range words[1:] {
			if v, ok := strings.CutPrefix(a, "--format="); ok {
				format, given = v, true
			} else if a == "--format" || a == "-f" {
				given = true
				if i+2 < len(words) {
					format = words[i+2]
				}
			} else if strings.HasPrefix(a, "-f") {
				format, given = strings.TrimPrefix(a[2:], "="), true
			}
		}
		if !given && hidden || given && format != "json" && !formatEnv.MatchString(format) {
			return ""
		}
		return "prints container settings, which may hold passwords"
	case "compose":
		words = composeWords(words[1:])
		if len(words) == 0 || words[0] != "config" && words[0] != "convert" || hidden {
			return ""
		}
		for _, a := range words[1:] {
			switch a {
			case "--services", "--images", "--volumes", "--profiles", "--networks", "--quiet", "-q", "--no-interpolate":
				return ""
			}
		}
		return "prints the Compose settings with their passwords filled in"
	}
	return ""
}

// GrepSecret decides about Claude Code's Grep tool, which reads files like
// grep does: own is a refusal, secret needs approval.
func (p *Policy) GrepSecret(path, glob, pattern string) (own, secret string) {
	at := place{cwd: p.LabDir}
	if p.ownPath(path, true, at) || p.ownPath(glob, false, at) {
		return ownKeysReason, ""
	}
	for _, name := range []string{path, glob} {
		if why := secretFile(name); why != "" {
			return "", why
		}
	}
	if path != "" && !p.inLab(path, p.LabDir) {
		return "", secretPattern("grep", pattern, false)
	}
	return "", ""
}

// OwnFile says why the assistant can't open a file, or "".
func (p *Policy) OwnFile(path string) string {
	if p.ownPath(path, false, place{cwd: p.LabDir}) || procEnviron.MatchString(path) {
		return ownKeysReason
	}
	return ""
}

// ---------------------------------------------------------------- reads that write

// Variables that are harmless in front of a command. Others can make a read
// run a program (GIT_EXTERNAL_DIFF, LD_PRELOAD, PAGER).
var safeVar = regexp.MustCompile(`^(LC_\w+|LANG|LANGUAGE|TZ|COLUMNS|LINES|TERM|NO_COLOR|IFS)$`)
var loadedVar = regexp.MustCompile(`^(PATH|ENV|BASH_ENV|SHELL|SHELLOPTS|LD_\w+|GIT_\w+|HOMIE_\w+|PYTHON\w*|LESS\w*|XDG_\w+|RIPGREP_\w+|DOCKER_\w+|HOME|\w*PAGER|\w*EDITOR|\w*_COMMAND)$`)

// gitReads says whether a git command only reads, or commits the lab notes.
func (p *Policy) gitReads(rest []string, cwd string) bool {
	i := 0
	inLab := cwd != ""
	for ; i < len(rest) && strings.HasPrefix(rest[i], "-"); i++ {
		switch rest[i] {
		case "--no-pager", "-P", "--no-optional-locks", "--literal-pathspecs":
		case "-C":
			i++
			if i >= len(rest) || !p.inLab(rest[i], cwd) {
				return false
			}
			inLab = true
		default:
			return false // -c and friends can run programs
		}
	}
	if i >= len(rest) {
		return true
	}
	switch rest[i] {
	case "status", "log", "diff", "show", "ls-files", "blame", "rev-parse", "grep":
	case "add", "commit":
		if !inLab {
			return false
		}
	default:
		return false
	}
	for _, a := range rest[i+1:] {
		if a == "--" {
			break
		}
		// git accepts shortened option names, so match their beginnings.
		if strings.HasPrefix(a, "--ou") || strings.HasPrefix(a, "--ext") || strings.HasPrefix(a, "--textc") || strings.HasPrefix(a, "--op") ||
			rest[i] == "grep" && hasShort(a, "O") {
			return false
		}
	}
	return true
}

// writesAnyway says whether a command on the plain read list is used in a
// way that changes something or runs a program.
func writesAnyway(cmd string, rest []string) bool {
	plain := 0
	for i, a := range rest {
		value := i > 0 && len(rest[i-1]) == 2 && hasShort(rest[i-1], map[string]string{"uniq": "fsw", "xxd": "lscgonR"}[cmd])
		if (!strings.HasPrefix(a, "-") || a == "-") && !value {
			plain++
		}
		switch cmd {
		case "sort":
			if hasShort(a, "o") || strings.HasPrefix(a, "--o") || strings.HasPrefix(a, "--co") {
				return true
			}
		case "tree":
			if hasShort(a, "o") || strings.HasPrefix(a, "--output") {
				return true
			}
		case "yq":
			if hasShort(a, "is") || strings.HasPrefix(a, "--in") || strings.HasPrefix(a, "--split") {
				return true
			}
		case "rg":
			if strings.HasPrefix(a, "--pre") && !strings.HasPrefix(a, "--pretty") || strings.HasPrefix(a, "--hostname-bin") {
				return true
			}
		case "date":
			if hasShort(a, "s") && !strings.HasPrefix(a, "-I") && !strings.HasPrefix(a, "-d") || strings.HasPrefix(a, "--s") {
				return true
			}
			prev := ""
			if i > 0 {
				prev = rest[i-1]
			}
			if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+") && prev != "-d" && prev != "--date" && prev != "-r" && prev != "--reference" && prev != "-f" && prev != "--file" && !strings.HasSuffix(prev, "ud") {
				return true
			}
		case "hostname":
			if !strings.HasPrefix(a, "-") || hasShort(a, "Fb") || strings.HasPrefix(a, "--file") || strings.HasPrefix(a, "--boot") {
				return true
			}
		case "file":
			if hasShort(a, "C") || strings.HasPrefix(a, "--comp") {
				return true
			}
		case "ss":
			if hasShort(a, "KD") || strings.HasPrefix(a, "--kill") || strings.HasPrefix(a, "--diag") {
				return true
			}
		case "dmesg":
			if hasShort(a, "CcDEn") || strings.HasPrefix(a, "--clear") || strings.HasPrefix(a, "--read-clear") || strings.HasPrefix(a, "--console") {
				return true
			}
		}
	}
	// A second file name is where these write to.
	return (cmd == "uniq" || cmd == "xxd") && plain > 1
}

var curlPlain = "sSfLkiIv46gGN#"
var curlValue = "mHAewru"
var curlLong = map[string]bool{ // true when it takes a value
	"--silent": false, "--show-error": false, "--fail": false, "--fail-with-body": false, "--location": false, "--insecure": false,
	"--include": false, "--head": false, "--verbose": false, "--compressed": false, "--globoff": false, "--no-buffer": false,
	"--ipv4": false, "--ipv6": false, "--http1.1": false, "--http2": false, "--no-progress-meter": false, "--path-as-is": false, "--get": false,
	"--max-time": true, "--connect-timeout": true, "--retry": true, "--retry-delay": true, "--retry-max-time": true, "--header": true,
	"--user-agent": true, "--referer": true, "--write-out": true, "--range": true, "--resolve": true, "--cacert": true, "--user": true, "--max-redirs": true,
	"--request": true, "--output": true, "--url": true,
}

// curlReads says whether curl only fetches a page. It knows the options that
// are safe; any other option asks. bin/lab has the same list.
func curlReads(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		name, val, takes := "", "", false
		switch {
		case !strings.HasPrefix(a, "-") || a == "-":
			if !curlURL(a) {
				return false
			}
			continue
		case strings.HasPrefix(a, "--"):
			t, known := curlLong[a]
			if !known {
				return false
			}
			name, takes = a, t
		default:
			for j := 1; j < len(a) && !takes; j++ {
				c := a[j : j+1]
				switch {
				case strings.Contains(curlPlain, c):
				case strings.Contains(curlValue, c), c == "X", c == "o":
					name, takes = "-"+c, true
					val = a[j+1:]
				default:
					return false
				}
			}
		}
		if !takes {
			continue
		}
		if val == "" {
			i++
			if i >= len(rest) {
				return false
			}
			val = rest[i]
		}
		switch name {
		case "-X", "--request":
			if val != "GET" && val != "HEAD" {
				return false
			}
		case "-o", "--output":
			if val != "/dev/null" {
				return false
			}
		case "--url":
			if !curlURL(val) {
				return false
			}
		default:
			if strings.HasPrefix(val, "@") || strings.Contains(val, "%output") || strings.Contains(val, "$(") || strings.Contains(val, "`") {
				return false
			}
		}
	}
	return true
}

// curlURL accepts http(s) addresses. An address outside the lab must be
// spelled out: one built from a variable or a command could carry lab data.
func curlURL(s string) bool {
	if strings.Contains(s, "$(") || strings.Contains(s, "`") {
		return false
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	low := strings.ToLower(s)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return false
	}
	if !strings.Contains(s, "$") {
		return true
	}
	_, after, _ := strings.Cut(s, "://")
	host, _, _ := strings.Cut(after, "/")
	host, _, _ = strings.Cut(host, "?")
	if strings.HasPrefix(host, "$") {
		return true
	}
	if u, err := url.Parse("http://" + strings.Split(host, "$")[0]); err == nil {
		host = u.Hostname()
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, end := range []string{".lan", ".local", ".home", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- deletions

var dockerGlobals = regexp.MustCompile(`\bdocker(\s+-\S+(\s+[^-\s]\S*)?)+\s+(compose|volume|system|container|image|network|rm|rmi|kill|exec)\b`)

// sameDocker makes docker's spellings alike for the rule lists.
func sameDocker(s string) string {
	return dockerGlobals.ReplaceAllString(strings.ReplaceAll(s, "docker-compose", "docker compose"), "docker $3")
}

// plainLines returns a command as text with quoting removed, one line per
// command it runs, and docker's spellings made alike, for the rule lists.
func (p *Policy) plainLines(args []string) []string {
	var out []string
	add := func(s string) string {
		out = append(out, sameDocker(s))
		return ""
	}
	p.eachArgs(args, nil, false, 0, func(a, _ []string, _ bool) string { return add(strings.Join(a, " ")) }, add)
	return out
}

// ipReads says whether an ip command only shows things. ip accepts
// shortened words, so only the known ones count.
func ipReads(rest []string) bool {
	words := []string{}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "-b" || strings.HasPrefix(a, "-ba") || strings.HasPrefix(a, "-fo"):
			return false
		case a == "-f" || a == "-family" || a == "-n" || a == "-netns":
			i++
		case !strings.HasPrefix(a, "-"):
			words = append(words, a)
		}
	}
	if len(words) < 2 {
		return len(words) == 0 || words[0] != "monitor"
	}
	switch words[1] {
	case "show", "sh", "list", "ls", "lst", "get":
		return true
	case "s":
		return strings.HasPrefix("address", words[0])
	}
	return false
}

// sedReads says whether sed only prints.
func sedReads(rest []string) bool {
	for _, a := range rest {
		switch {
		case strings.HasPrefix(a, "--in"), strings.HasPrefix(a, "--fo"), strings.HasPrefix(a, "--fi"):
			return false
		case strings.HasPrefix(a, "--"):
			if _, script, ok := strings.Cut(a, "="); ok && sedWrites.MatchString(script) {
				return false
			}
		case strings.HasPrefix(a, "-") && a != "-":
			for i, c := range a[1:] {
				if c == 'i' || c == 'f' {
					return false
				}
				if c == 'e' {
					if sedWrites.MatchString(a[i+2:]) {
						return false
					}
					break
				}
			}
		default:
			// w writes a file and e runs a command; anything else only prints.
			if sedWrites.MatchString(a) {
				return false
			}
		}
	}
	return true
}

func matchRule(rules []rule, lines ...string) string {
	for _, r := range rules {
		for _, line := range lines {
			if r.re.MatchString(line) {
				return r.reason
			}
		}
	}
	return ""
}

type rule struct {
	re     *regexp.Regexp
	reason string
}
