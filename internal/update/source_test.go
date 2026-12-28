package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// rewriteTransport sends every request to target's address, keeping the path and
// query. It is how a test answers a URL this package hardcodes — the region
// endpoint — from a local server without editing production code to take a base
// URL it does not need.
type rewriteTransport struct{ target *url.URL }

func (t rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	clone.Host = t.target.Host
	return http.DefaultTransport.RoundTrip(clone)
}

func TestBaseURLForRepoNames(t *testing.T) {
	cases := []struct {
		repo string
		want string
	}{
		{"github", "https://github.com/eomecon/silphium"},
		{"gitee", "https://gitee.com/eomecon/silphium"},
		{"gitcode", "https://gitcode.com/eomecon/silphium"},
		{"Gitee", "https://gitee.com/eomecon/silphium"},
		{"  gitcode  ", "https://gitcode.com/eomecon/silphium"},
	}
	for _, c := range cases {
		got, ok := BaseURLForRepo(c.repo)
		if !ok {
			t.Errorf("BaseURLForRepo(%q) = not found, want %s", c.repo, c.want)
			continue
		}
		if got != c.want {
			t.Errorf("BaseURLForRepo(%q) = %q, want %q", c.repo, got, c.want)
		}
	}
	for _, name := range []string{"", "svn", "GitHub2", "gitee.com"} {
		if got, ok := BaseURLForRepo(name); ok {
			t.Errorf("BaseURLForRepo(%q) = %q, want not found", name, got)
		}
	}
}

func TestReposListsTheAcceptedNames(t *testing.T) {
	got := strings.Join(Repos(), ", ")
	if got != "github, gitee, gitcode" {
		t.Errorf("Repos() = %q, want the three sources in help order", got)
	}
	for _, name := range Repos() {
		if _, ok := BaseURLForRepo(name); !ok {
			t.Errorf("Repos() names %q, which BaseURLForRepo does not accept", name)
		}
	}
}

func TestLatestAPIByHost(t *testing.T) {
	cases := []struct {
		base string
		want string
	}{
		{"https://gitee.com/eomecon/silphium", "https://gitee.com/api/v5/repos/eomecon/silphium/releases/latest"},
		{"https://gitee.com/eomecon/silphium/", "https://gitee.com/api/v5/repos/eomecon/silphium/releases/latest"},
		{"https://gitcode.com/eomecon/silphium", "https://gitcode.com/api/v5/repos/eomecon/silphium/releases/latest"},
	}
	for _, c := range cases {
		got, ok := latestAPI(c.base)
		if !ok {
			t.Errorf("latestAPI(%q) = redirect, want the v5 API", c.base)
			continue
		}
		if got != c.want {
			t.Errorf("latestAPI(%q) = %q, want %q", c.base, got, c.want)
		}
	}
	// GitHub and every other host keep the redirect: a mirror, a test server and
	// an enterprise host all serve /releases/latest, and none of them speaks the
	// Gitee v5 API.
	for _, base := range []string{
		DefaultBaseURL,
		"https://github.example.com/eomecon/silphium",
		"https://mirror.example.com/silphium",
		"http://127.0.0.1:8080",
		"https://gitee.com",
		"not a url",
	} {
		if got, ok := latestAPI(base); ok {
			t.Errorf("latestAPI(%q) = %q, want the redirect path", base, got)
		}
	}
}

func TestLatestFromAPIReadsTagName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"v9.9.9","tag_name":"v9.9.9","prerelease":false}`))
	}))
	defer server.Close()

	tag, err := latestFromAPI(context.Background(), server.Client(), server.URL+"/api/v5/repos/eomecon/silphium/releases/latest")
	if err != nil {
		t.Fatalf("latestFromAPI: %v", err)
	}
	if tag != testVersion {
		t.Errorf("tag = %q, want %q", tag, testVersion)
	}
}

// clientFor returns a client whose transport sends every request, whatever its
// host, to server: the region endpoint is hardcoded, so a test answers it by
// rerouting rather than by production code taking a URL it does not need.
func clientFor(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", server.URL, err)
	}
	return &http.Client{Transport: rewriteTransport{target: target}}
}

func TestDetectRegionReadsCountryCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("CN\n"))
	}))
	defer server.Close()

	code, err := DetectRegion(context.Background(), clientFor(t, server))
	if err != nil {
		t.Fatalf("DetectRegion: %v", err)
	}
	if code != RegionChina {
		t.Errorf("region = %q, want %q", code, RegionChina)
	}
}

func TestDetectRegionFailsOnNon200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	if code, err := DetectRegion(context.Background(), clientFor(t, server)); err == nil {
		t.Errorf("region = %q, want an error for a 503", code)
	}
}
