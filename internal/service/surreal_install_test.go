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
		{"windows", "amd64", "", false},
		{"darwin", "riscv64", "", false},
	}
	for _, tc := range cases {
		got, ok := surrealAssetFor(tc.goos, tc.goarch)
		if got != tc.want || ok != tc.ok {
			t.Errorf("surrealAssetFor(%s,%s) = (%q,%v), want (%q,%v)", tc.goos, tc.goarch, got, ok, tc.want, tc.ok)
		}
	}
}
