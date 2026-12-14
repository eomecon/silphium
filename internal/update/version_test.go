package update

import "testing"

// TestCompareVersions pins the ordering the upgrade decision rests on: plain
// releases, pre-release suffixes, and the two shapes that must not be guessed
// at (a development build and a malformed tag).
func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.9.0", "0.10.0", -1},
		{"0.10.0", "0.9.0", 1},
		{"1.0.0-rc1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0", "1.0.0", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.0.0-rc.2", "1.0.0-rc.10", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"2.0.0", "1.99.99", 1},
		{"0.2.1-rc.1", "0.2.1", -1},
		{"0.2.1", "0.2.2-rc.1", -1},
	}
	for _, c := range cases {
		got, ok := compareVersions(c.a, c.b)
		if !ok {
			t.Errorf("compareVersions(%q, %q) = unparsable", c.a, c.b)
			continue
		}
		if got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// TestCompareVersionsRejectsNonReleases keeps "dev" out of the comparison: a
// local build must never read as older or equal to a release.
func TestCompareVersionsRejectsNonReleases(t *testing.T) {
	for _, pair := range [][2]string{
		{"dev", "1.0.0"},
		{"1.0.0", "dev"},
		{"1.0", "1.0.0"},
		{"1.0.0-", "1.0.0"},
		{"2026-12-14", "1.0.0"},
	} {
		if _, ok := compareVersions(pair[0], pair[1]); ok {
			t.Errorf("compareVersions(%q, %q) parsed, want unparsable", pair[0], pair[1])
		}
	}
	if got := skipReason("dev"); got != "开发构建，跳过版本比较" {
		t.Errorf("skipReason(dev) = %q", got)
	}
	if got := skipReason("1.2.3"); got != "" {
		t.Errorf("skipReason(1.2.3) = %q, want empty", got)
	}
}
