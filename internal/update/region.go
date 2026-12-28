package update

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// RegionChina is the country code that selects the Gitee mirror. Every other
// answer, and every failure, keeps the default source.
const RegionChina = "CN"

// regionEndpoint answers with the bare two-letter country code of the caller's
// egress address. It is one small request, not a GeoIP database; the same
// endpoint install.sh queries.
const regionEndpoint = "https://ipinfo.io/country"

// regionTimeout bounds the probe. The probe only happens when no source was
// named, so it may add at most this much to an otherwise flag-driven run.
const regionTimeout = 3 * time.Second

// DetectRegion reports the ISO country code of this machine's egress address,
// upper-cased: "CN", "US". The result is a hint for choosing a download mirror,
// never a gate, so the caller is expected to treat any error as "unknown".
//
// The client is injected because the probe is the one request this package
// makes that is not a release download; a test server answers it instead.
func DetectRegion(ctx context.Context, client *http.Client) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, regionTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, regionEndpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("detect region from %s: %w", regionEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("detect region from %s: status %d", regionEndpoint, resp.StatusCode)
	}
	// The endpoint answers a three-byte body ("CN\n"); the bound is generous
	// enough for a proxy that wraps it and small enough to stay harmless.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return "", fmt.Errorf("detect region from %s: %w", regionEndpoint, err)
	}
	code := strings.ToUpper(strings.TrimSpace(string(body)))
	if code == "" {
		return "", fmt.Errorf("detect region from %s: empty response", regionEndpoint)
	}
	return code, nil
}
