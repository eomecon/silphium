package service

import "testing"

func TestSurrealAssetFor(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
		ok           bool
	}{
		{"darwin", "arm64", "darwin-arm64", true},
		{"darwin", "amd64", "darwin-amd64", true},
		{"linux", "amd64", "linux-amd64", true},
		{"linux", "arm64", "linux-arm64", true},
		{"windows", "amd64", "windows-amd64", true},
		{"windows", "arm64", "", false},
		{"darwin", "riscv64", "", false},
	}
	for _, tc := range cases {
		got, ok := surrealAssetFor(tc.goos, tc.goarch)
		if got != tc.want || ok != tc.ok {
			t.Errorf("surrealAssetFor(%s,%s) = (%q,%v), want (%q,%v)", tc.goos, tc.goarch, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSurrealDownloadURL(t *testing.T) {
	cases := []struct {
		version, asset, want string
	}{
		{
			"v4.0.2", "linux-amd64",
			"https://github.com/surrealdb/surrealdb/releases/download/v4.0.2/surreal-v4.0.2.linux-amd64.tgz",
		},
		{
			"v4.0.2", "windows-amd64",
			"https://github.com/surrealdb/surrealdb/releases/download/v4.0.2/surreal-v4.0.2.windows-amd64.exe",
		},
	}
	for _, tc := range cases {
		if got := surrealDownloadURL(tc.version, tc.asset); got != tc.want {
			t.Errorf("surrealDownloadURL(%s,%s) = %q, want %q", tc.version, tc.asset, got, tc.want)
		}
	}
}
