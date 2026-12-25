// Package registry asks container registries what an image tag points to
// and which newer versions exist, using the anonymous Distribution API.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Ref is a parsed image reference.
type Ref struct {
	Registry, Repo, Tag string
}

func (r Ref) String() string { return r.Registry + "/" + r.Repo + ":" + r.Tag }

// Parse reads an image reference such as nginx:1.27, ghcr.io/a/b:v2 or
// localhost:5000/x. Digest-pinned references cannot have updates.
func Parse(image string) (Ref, error) {
	if image == "" || strings.Contains(image, "@") || strings.ContainsAny(image, " ${}") {
		return Ref{}, errors.New("not a tag reference")
	}
	r := Ref{Registry: "registry-1.docker.io", Tag: "latest"}
	name := image
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, r.Tag = name[:i], name[i+1:]
	}
	first, rest, ok := strings.Cut(name, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		r.Registry, name = first, rest
	}
	if r.Registry == "docker.io" || r.Registry == "index.docker.io" {
		r.Registry = "registry-1.docker.io"
	}
	if r.Registry == "registry-1.docker.io" && !strings.Contains(name, "/") {
		name = "library/" + name
	}
	r.Repo = name
	return r, nil
}

// ParsePinned reads a reference pinned by digest, such as app@sha256:… or
// app:1.2@sha256:…. The tag is empty when the reference names none.
func ParsePinned(image string) (Ref, string, error) {
	name, digest, ok := strings.Cut(image, "@")
	if !ok || !strings.HasPrefix(digest, "sha256:") {
		return Ref{}, "", errors.New("not a digest reference")
	}
	r, err := Parse(name)
	if err == nil && strings.LastIndex(name, ":") <= strings.LastIndex(name, "/") {
		r.Tag = ""
	}
	return r, digest, err
}

// Client talks to registries. Tokens are cached per repository.
type Client struct {
	HTTP   *http.Client
	mu     sync.Mutex
	tokens map[string]string
}

// ErrNotFound means the registry has no such image, or none it shows
// without signing in.
var ErrNotFound = errors.New("image not found")

var challenge = regexp.MustCompile(`(\w+)="([^"]*)"`)

func (c *Client) do(ctx context.Context, method string, r Ref, path string, accept []string) (*http.Response, error) {
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	scheme := "https"
	if strings.HasPrefix(r.Registry, "localhost") {
		scheme = "http"
	}
	target := scheme + "://" + r.Registry + "/v2/" + r.Repo + path
	for attempt := range 2 {
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, err
		}
		for _, a := range accept {
			req.Header.Add("Accept", a)
		}
		c.mu.Lock()
		if t := c.tokens[r.Registry+"/"+r.Repo]; t != "" {
			req.Header.Set("Authorization", "Bearer "+t)
		}
		c.mu.Unlock()
		res, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s unreachable", r.Registry)
		}
		if res.StatusCode != 401 || attempt == 1 {
			return res, nil
		}
		res.Body.Close()
		if err := c.login(ctx, hc, r, res.Header.Get("WWW-Authenticate")); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("unreachable")
}

// login fetches an anonymous pull token from the registry's token service.
func (c *Client) login(ctx context.Context, hc *http.Client, r Ref, header string) error {
	if !strings.HasPrefix(header, "Bearer ") {
		return fmt.Errorf("%s needs credentials", r.Registry)
	}
	params := map[string]string{}
	for _, m := range challenge.FindAllStringSubmatch(header, -1) {
		params[m[1]] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Scheme != "https" {
		return fmt.Errorf("%s gave no token service", r.Registry)
	}
	q := realm.Query()
	if params["service"] != "" {
		q.Set("service", params["service"])
	}
	q.Set("scope", "repository:"+r.Repo+":pull")
	realm.RawQuery = q.Encode()
	req, _ := http.NewRequestWithContext(ctx, "GET", realm.String(), nil)
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("%s token service unreachable", r.Registry)
	}
	defer res.Body.Close()
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&tok) != nil {
		return fmt.Errorf("%s refused anonymous access", r.Registry)
	}
	t := tok.Token
	if t == "" {
		t = tok.AccessToken
	}
	c.mu.Lock()
	if c.tokens == nil {
		c.tokens = map[string]string{}
	}
	c.tokens[r.Registry+"/"+r.Repo] = t
	c.mu.Unlock()
	return nil
}

var manifestTypes = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
}

// Digest returns the digest the tag points to now.
func (c *Client) Digest(ctx context.Context, r Ref) (string, error) {
	res, err := c.do(ctx, "HEAD", r, "/manifests/"+r.Tag, manifestTypes)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	d := res.Header.Get("Docker-Content-Digest")
	if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404 {
		// Docker Hub answers 401 for a repository that does not exist.
		return "", fmt.Errorf("%w: %s has no public %s:%s", ErrNotFound, r.Registry, r.Repo, r.Tag)
	}
	if res.StatusCode != 200 || !strings.HasPrefix(d, "sha256:") {
		return "", fmt.Errorf("%s: tag %s not found (HTTP %d)", r.Registry, r.Tag, res.StatusCode)
	}
	return d, nil
}

// Images rebuilt every week collect tens of thousands of tags. The largest
// seen so far (linuxserver/radarr) has 20 pages.
const maxTagPages = 60

// Tags lists a repository's tags, following up to maxTagPages pages.
func (c *Client) Tags(ctx context.Context, r Ref) ([]string, error) {
	var out []string
	path := "/tags/list?n=1000"
	for range maxTagPages {
		res, err := c.do(ctx, "GET", r, path, nil)
		if err != nil {
			return nil, err
		}
		var page struct{ Tags []string }
		err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&page)
		link := res.Header.Get("Link")
		res.Body.Close()
		if res.StatusCode != 200 || err != nil {
			return nil, fmt.Errorf("%s: cannot list tags (HTTP %d)", r.Registry, res.StatusCode)
		}
		out = append(out, page.Tags...)
		next, ok := nextLink(link, r.Repo)
		if !ok {
			return out, nil
		}
		path = next
	}
	return nil, errors.New("tag list exceeds page limit")
}

func nextLink(header, repo string) (string, bool) {
	start, end := strings.Index(header, "<"), strings.Index(header, ">")
	if start < 0 || end < start || !strings.Contains(header, `rel="next"`) {
		return "", false
	}
	u, err := url.Parse(header[start+1 : end])
	if err != nil || !strings.HasSuffix(u.Path, "/"+repo+"/tags/list") {
		return "", false
	}
	return "/tags/list?" + u.RawQuery, true
}

var version = regexp.MustCompile(`^(v|version-|release-)?(\d+)((?:\.\d+){0,3})(-[A-Za-z0-9._-]+)?$`)

// LinuxServer appends its own build number: 7.0.3.10918-ls330.
var build = regexp.MustCompile(`^(.*-ls)(\d+)$`)

type ver struct {
	prefix, suffix string
	parts          []int
	build          int
}

func (v ver) compare(o ver) int {
	if c := slices.Compare(v.parts, o.parts); c != 0 {
		return c
	}
	return v.build - o.build
}

func parseVer(tag string) (ver, bool) {
	m := version.FindStringSubmatch(tag)
	if m == nil {
		return ver{}, false
	}
	v := ver{prefix: m[1], suffix: m[4]}
	if b := build.FindStringSubmatch(v.suffix); b != nil {
		v.suffix = b[1]
		v.build, _ = strconv.Atoi(b[2])
	}
	for _, p := range strings.Split(m[2]+m[3], ".") {
		n, _ := strconv.Atoi(p)
		v.parts = append(v.parts, n)
	}
	return v, true
}

var prerelease = regexp.MustCompile(`(?i)(alpha|beta|rc|dev|nightly|preview|snapshot)`)

// Newer finds versions after tag among tags with the same shape: the
// newest within the same major version, and the newest overall. Either is
// empty when there is none. Prereleases are skipped.
func Newer(tag string, tags []string) (minor, major string) {
	cur, ok := parseVer(tag)
	if !ok {
		return "", ""
	}
	var bestMinor, bestMajor *ver
	var minorTag, majorTag string
	for _, t := range tags {
		v, ok := parseVer(t)
		if !ok || v.prefix != cur.prefix || v.suffix != cur.suffix || len(v.parts) != len(cur.parts) || prerelease.MatchString(t) {
			continue
		}
		if v.compare(cur) <= 0 {
			continue
		}
		if v.parts[0] == cur.parts[0] && (bestMinor == nil || v.compare(*bestMinor) > 0) {
			bestMinor, minorTag = &v, t
		}
		if v.parts[0] != cur.parts[0] && (bestMajor == nil || v.compare(*bestMajor) > 0) {
			bestMajor, majorTag = &v, t
		}
	}
	return minorTag, majorTag
}

// Releases returns up to n release tags, newest first: tags that read as
// versions and aren't prereleases.
func Releases(tags []string, n int) []string {
	type tv struct {
		tag string
		v   ver
	}
	var list []tv
	for _, t := range tags {
		if v, ok := parseVer(t); ok && !prerelease.MatchString(t) {
			list = append(list, tv{t, v})
		}
	}
	slices.SortStableFunc(list, func(a, b tv) int { return b.v.compare(a.v) })
	out := []string{}
	for _, x := range list[:min(n, len(list))] {
		out = append(out, x.tag)
	}
	return out
}

// Sample returns up to n release tags, taking the newest of each version
// shape in turn. Otherwise date tags such as 2026122105 or a long list of
// -alpine variants would crowd out the versions people run.
func Sample(tags []string, n int) []string {
	var shapes [][]string
	index := map[string]int{}
	for _, t := range Releases(tags, len(tags)) {
		v, _ := parseVer(t)
		shape := fmt.Sprint(v.prefix, len(v.parts), v.suffix != "" && v.build == 0)
		i, ok := index[shape]
		if !ok {
			i = len(shapes)
			index[shape] = i
			shapes = append(shapes, nil)
		}
		shapes[i] = append(shapes[i], t)
	}
	var out []string
	for depth := 0; len(out) < n; depth++ {
		before := len(out)
		for _, s := range shapes {
			if depth < len(s) && len(out) < n {
				out = append(out, s[depth])
			}
		}
		if len(out) == before {
			break
		}
	}
	return out
}

// Versioned tags can be compared without guessing the meaning of a channel like latest.
func Versioned(tag string) bool {
	_, ok := parseVer(tag)
	return ok && !prerelease.MatchString(tag)
}

func Change(from, to string) string {
	a, ok := parseVer(from)
	b, valid := parseVer(to)
	switch {
	case from == to:
		return "Digest changed"
	case !ok || !valid:
		return "Unknown"
	case a.parts[0] != b.parts[0]:
		return "Major"
	case len(a.parts) > 1 && len(b.parts) > 1 && a.parts[1] != b.parts[1]:
		return "Minor"
	default:
		return "Patch"
	}
}

// LatestPatch preserves an upgrade path for patch-only policies when a
// newer minor release also exists.
func LatestPatch(from string, tags []string) string {
	var patches []string
	for _, t := range tags {
		if Change(from, t) == "Patch" {
			patches = append(patches, t)
		}
	}
	best, _ := Newer(from, patches)
	return best
}
