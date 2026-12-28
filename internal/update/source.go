package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Repo names accepted by --repo, the same three scripts/install.sh knows.
const (
	RepoGitHub  = "github"
	RepoGitee   = "gitee"
	RepoGitCode = "gitcode"
)

// repoBaseURLs maps a source name onto its release root. install.sh builds the
// same three roots from the same owner/repo.
var repoBaseURLs = map[string]string{
	RepoGitHub:  DefaultBaseURL,
	RepoGitee:   "https://gitee.com/eomecon/silphium",
	RepoGitCode: "https://gitcode.com/eomecon/silphium",
}

// BaseURLForRepo returns the release root for a --repo name. A name outside the
// table reports false so the caller can refuse it instead of guessing a host.
func BaseURLForRepo(repo string) (string, bool) {
	base, ok := repoBaseURLs[strings.ToLower(strings.TrimSpace(repo))]
	return base, ok
}

// Repos lists the accepted --repo names in the order help and error messages
// spell them out.
func Repos() []string {
	return []string{RepoGitHub, RepoGitee, RepoGitCode}
}

// latestAPI names the endpoint that reports the newest release for base, or
// reports false when base has to be asked for /releases/latest instead.
//
// GitHub redirects that path to the tag, and so does any other host, which is
// what a self-hosted mirror and every test server rely on. Gitee and GitCode
// serve no such redirect, so their release roots are resolved through the v5
// API. The host decides, not a flag, so a custom --base-url keeps the redirect
// behaviour it has always had.
func latestAPI(base string) (string, bool) {
	u, err := url.Parse(base)
	if err != nil {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host != "gitee.com" && host != "gitcode.com" {
		return "", false
	}
	ownerRepo := strings.Trim(u.Path, "/")
	if ownerRepo == "" {
		return "", false
	}
	return fmt.Sprintf("https://%s/api/v5/repos/%s/releases/latest", host, ownerRepo), true
}

// latestFromAPI reads tag_name out of a v5 releases/latest response. Both
// Gitee and GitCode answer the public shape below, and neither needs a token:
//
//	{"tag_name": "v0.3.1", ...}
func latestFromAPI(ctx context.Context, client *http.Client, api string) (string, error) {
	body, err := get(ctx, client, api)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", api, err)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("resolve latest release from %s: %w", api, err)
	}
	tag := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	if tag == "" {
		return "", fmt.Errorf("resolve latest release from %s: response carries no tag_name", api)
	}
	return tag, nil
}
