package update

import (
	"strconv"
	"strings"
)

// version is a parsed X.Y.Z release number with an optional pre-release
// suffix, e.g. "1.0.0" or "1.0.0-rc.1". Release tags come from GitHub, so the
// shape is fixed; anything else (a development build, "dev", a date) is
// reported as unparsable rather than guessed at.
type version struct {
	major, minor, patch uint64
	// pre holds the dot-separated pre-release identifiers; empty means a
	// final release, which orders after every pre-release of the same number.
	pre []string
}

// parseVersion reads a version string, tolerating a leading "v" and
// surrounding space because tags and flags disagree on the prefix.
func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	core := s
	pre := ""
	hasPre := false
	if i := strings.IndexByte(s, '-'); i >= 0 {
		core, pre, hasPre = s[:i], s[i+1:], true
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var nums [3]uint64
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return version{}, false
		}
		nums[i] = n
	}
	v := version{major: nums[0], minor: nums[1], patch: nums[2]}
	if hasPre {
		if pre == "" {
			return version{}, false
		}
		v.pre = strings.Split(pre, ".")
		for _, id := range v.pre {
			if id == "" {
				return version{}, false
			}
		}
	}
	return v, true
}

// compare orders v against o: -1 when v is older, 0 when equal, 1 when newer.
func (v version) compare(o version) int {
	if c := compareUint(v.major, o.major); c != 0 {
		return c
	}
	if c := compareUint(v.minor, o.minor); c != 0 {
		return c
	}
	if c := compareUint(v.patch, o.patch); c != 0 {
		return c
	}
	return comparePre(v.pre, o.pre)
}

// comparePre applies the semver rule that a pre-release sorts before the
// release it leads to, and that identifiers compare piecewise: numeric ones by
// value, alphanumeric ones lexically, numeric before alphanumeric.
func comparePre(a, b []string) int {
	switch {
	case len(a) == 0 && len(b) == 0:
		return 0
	case len(a) == 0:
		return 1
	case len(b) == 0:
		return -1
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := compareIdentifier(a[i], b[i]); c != 0 {
			return c
		}
	}
	return compareUint(uint64(len(a)), uint64(len(b)))
}

func compareIdentifier(a, b string) int {
	an, aNum := strconv.ParseUint(a, 10, 64)
	bn, bNum := strconv.ParseUint(b, 10, 64)
	switch {
	case aNum == nil && bNum == nil:
		return compareUint(an, bn)
	case aNum == nil:
		return -1
	case bNum == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func compareUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareVersions is the entry point Run uses. A false second result means at
// least one side is not a release version, so the caller must not read a
// missing comparison as "equal" or "older".
func compareVersions(a, b string) (int, bool) {
	va, ok := parseVersion(a)
	if !ok {
		return 0, false
	}
	vb, ok := parseVersion(b)
	if !ok {
		return 0, false
	}
	return va.compare(vb), true
}

// skipReason explains why two versions could not be ordered. It returns "" when
// both parse, and is what --check prints instead of a silently missing
// comparison: a development build must read as "not compared", never as
// "up to date".
func skipReason(current string) string {
	if _, ok := parseVersion(current); ok {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(current), "dev") {
		return "开发构建，跳过版本比较"
	}
	return "当前版本不是发布版本，跳过版本比较"
}
