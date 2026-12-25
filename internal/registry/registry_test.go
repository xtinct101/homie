package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                     "registry-1.docker.io/library/nginx:latest",
		"jellyfin/jellyfin:10.10.3": "registry-1.docker.io/jellyfin/jellyfin:10.10.3",
		"ghcr.io/home/app:v2":       "ghcr.io/home/app:v2",
		"localhost:5000/x/y:1":      "localhost:5000/x/y:1",
		"docker.io/library/redis:7": "registry-1.docker.io/library/redis:7",
	} {
		r, err := Parse(in)
		if err != nil || r.String() != want {
			t.Fatal(in, r, err)
		}
	}
	if _, err := Parse("nginx@sha256:abc"); err == nil {
		t.Fatal("digest reference")
	}
}

func TestNewer(t *testing.T) {
	tags := []string{"10.10.3", "10.10.4", "10.11.0", "11.0.0", "11.1.0-rc1", "10.12.0-alpine", "latest", "10.9", "v10.13.0", "12.0.0"}
	minor, major := Newer("10.10.3", tags)
	if minor != "10.11.0" || major != "12.0.0" {
		t.Fatal(minor, major)
	}
	if m, M := Newer("latest", tags); m != "" || M != "" {
		t.Fatal(m, M)
	}
	if m, _ := Newer("10.10.3-alpine", []string{"10.12.0-alpine", "10.13.0"}); m != "10.12.0-alpine" {
		t.Fatal(m)
	}
}

func TestNewerBuildsAndPrefixes(t *testing.T) {
	tags := []string{"7.0.3.10918-ls9", "7.0.3.10918-ls330", "7.0.3.10918-ls331", "7.1.2.11103-ls332", "7.1.2", "7.1.2-develop",
		"develop-7.2.0.1-ls44", "version-7.1.2.11103", "release-7.1.2.11103", "arm64v8-7.1.2.11103-ls400"}
	for from, want := range map[string]string{
		"7.0.3.10918-ls330":   "7.1.2.11103-ls332",
		"7.1.2.11103-ls332":   "",
		"version-7.0.3.10918": "version-7.1.2.11103",
		"release-7.0.3.10918": "release-7.1.2.11103",
	} {
		if minor, major := Newer(from, tags); minor != want || major != "" {
			t.Errorf("%s: %q %q", from, minor, major)
		}
	}
	if got := LatestPatch("7.0.3.10918-ls9", tags); got != "7.0.3.10918-ls331" {
		t.Error(got)
	}
}

func TestSample(t *testing.T) {
	tags := []string{"2026122103", "2026122104", "2026122105", "10.11.4", "10.11.5", "10.11.5-alpine", "10.12.0-rc1", "latest"}
	if got := strings.Join(Sample(tags, 4), " "); got != "2026122105 10.11.5 10.11.5-alpine 2026122104" {
		t.Error(got)
	}
	if got := Sample(tags, 50); len(got) != 6 {
		t.Error(got)
	}
}

func TestParsePinned(t *testing.T) {
	for in, want := range map[string]string{
		"team/app@sha256:abc":             "registry-1.docker.io/team/app:",
		"localhost:5000/app@sha256:abc":   "localhost:5000/app:",
		"ghcr.io/team/app:1.2@sha256:abc": "ghcr.io/team/app:1.2",
	} {
		if r, d, err := ParsePinned(in); err != nil || r.String() != want || d != "sha256:abc" {
			t.Errorf("%s: %v %s %v", in, r, d, err)
		}
	}
	if _, _, err := ParsePinned("app:1.2"); err == nil {
		t.Error("no digest")
	}
}

func TestDigestWithToken(t *testing.T) {
	var auth *httptest.Server
	reg := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t0k" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+auth.URL+`/token",service="reg"`)
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/manifests/1.0"):
			w.Header().Set("Docker-Content-Digest", "sha256:aaa")
		case strings.HasSuffix(r.URL.Path, "/tags/list"):
			if r.URL.Query().Get("last") == "" {
				w.Header().Set("Link", `</v2/team/app/tags/list?n=1000&last=1.0>; rel="next"`)
				w.Write([]byte(`{"tags":["1.0"]}`))
				return
			}
			w.Write([]byte(`{"tags":["1.1"]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer reg.Close()
	auth = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "repository:team/app:pull" || r.URL.Query().Get("service") != "reg" {
			w.WriteHeader(400)
			return
		}
		w.Write([]byte(`{"token":"t0k"}`))
	}))
	defer auth.Close()
	c := &Client{HTTP: reg.Client()}
	r := Ref{Registry: strings.TrimPrefix(reg.URL, "https://"), Repo: "team/app", Tag: "1.0"}
	d, err := c.Digest(context.Background(), r)
	if err != nil || d != "sha256:aaa" {
		t.Fatal(d, err)
	}
	tags, err := c.Tags(context.Background(), r)
	if err != nil || strings.Join(tags, ",") != "1.0,1.1" {
		t.Fatal(tags, err)
	}
}
