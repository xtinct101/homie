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
