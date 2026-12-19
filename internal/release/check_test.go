package release

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type transport func(*http.Request) *http.Response

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r), nil }
func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

const releases = `[
 {"tag_name":"v9.9.9","draft":true,"published_at":"2026-01-01"},
 {"tag_name":"v8.8.8","prerelease":true,"published_at":"2026-01-01"},
 {"tag_name":"v7.0.0-rc1","published_at":"2026-01-01"},
 {"tag_name":"v3.0.0"},
 {"tag_name":"v2.10.0","published_at":"2026-01-01","body":"Fixes","assets":[{"name":"homie-v2.10.0-linux-amd64.tar.gz"}]},
 {"tag_name":"v2.9.9","published_at":"2026-01-01"}]`

func TestReleaseOrderingAndNotifications(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	sends := 0
	send := func(st Status) error { sends++; return nil }
	for _, version := range []string{"v2.9.10", "v2.9.10", "v2.10.0", "v3.0.0", "dev"} {
		c := New(dir, version)
		c.client.Transport = transport(func(r *http.Request) *http.Response {
			if r.URL.Host != "api.github.com" || r.URL.Path != "/repos/xtinct101/homie/releases" || r.Method != "GET" {
				t.Fatal("unexpected request", r.URL)
			}
			return reply(200, releases)
		})
		st, err := c.Check(ctx, nil, send)
		if err != nil || st.Error != "" || st.Installed != version || st.Available != (version == "v2.9.10") || st.Development != (version == "dev") || st.Latest != "v2.10.0" || st.Notes != "Fixes" || st.URL != downloads+"/tag/v2.10.0" || st.Package != "homie-v2.10.0-linux-amd64.tar.gz" {
			t.Fatal(st, err)
		}
	}
	if sends != 1 {
		t.Fatalf("sent %d times", sends)
	}
	c := New(dir, "v2.10.0")
	c.client.Transport = transport(func(*http.Request) *http.Response {
		return reply(200, strings.ReplaceAll(releases, "v2.10.0", "v2.11.0"))
	})
	result, err := c.Check(ctx, nil, func(st Status) error { return errors.New("delivery failed") })
	if err != nil || result.DeliveryError == "" {
		t.Fatal("expected delivery failure")
	}
	c.Check(ctx, nil, send)
	c.Check(ctx, nil, send)
	if sends != 2 {
		t.Fatal("failed delivery not retried exactly once", sends)
	}
}

func TestAccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, "v2.0.0")
	ctx := context.Background()
	token := "mock-secret"
	c.client.Transport = transport(func(r *http.Request) *http.Response {
		if r.Header.Get("Authorization") != "Bearer "+token {
			return reply(404, "private")
		}
		return reply(200, "[]")
	})
	st, err := c.Check(ctx, nil, nil)
	if err != nil || st.Error == "" || st.Successful != 0 {
		t.Fatal(st, err)
	}
	st, err = c.Check(ctx, &token, nil)
	if err != nil || st.Error != "" || st.Successful == 0 || st.Latest != "" || !st.Connected {
		t.Fatal(st, err)
	}
	fi, err := os.Stat(c.tokenPath())
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("token permissions", err)
	}
	bad := "other"
	if _, err := c.Check(ctx, &bad, nil); err == nil {
		t.Fatal("invalid token saved")
	}
	b, _ := os.ReadFile(c.tokenPath())
	if string(b) != token {
		t.Fatal("lost previous credential")
	}
	c.client.Transport = transport(func(*http.Request) *http.Response { return reply(200, releases) })
	good, _ := c.Check(ctx, nil, nil)
	for _, code := range []int{200, 401, 403, 404, 429, 500, 302} {
		c.client.Transport = transport(func(*http.Request) *http.Response {
			res := reply(code, token)
			if code == 302 {
				res.Header.Set("Location", "https://example.org/forbidden")
			}
			return res
		})
		st, err = c.Check(ctx, nil, nil)
		if err != nil || st.Error == "" || st.Successful != good.Successful || st.Latest != good.Latest {
			t.Fatal(code, st, err)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "homie-release.json"))
	if strings.Contains(string(b), token) {
		t.Fatal("token leaked")
	}
	remove := ""
	st, err = c.Check(ctx, &remove, nil)
	if err != nil || st.Connected || st.Latest != "" {
		t.Fatal(st, err)
	}
	if _, err := os.Stat(c.tokenPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestPagesUseFixedHost(t *testing.T) {
	c := New(t.TempDir(), "v2.0.0")
	c.client.Transport = transport(func(r *http.Request) *http.Response {
		if r.URL.Host != "api.github.com" {
			t.Fatal("followed external link")
		}
		if r.URL.Query().Get("page") == "1" {
			res := reply(200, "[]")
			res.Header.Set("Link", `<https://example.org/>; rel="next"`)
			return res
		}
		return reply(200, releases)
	})
	st, err := c.Check(context.Background(), nil, nil)
	if err != nil || !st.Available {
		t.Fatal(st, err)
	}
}
