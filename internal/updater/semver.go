// Package updater checks GitHub Releases for newer MyCode versions, downloads
// and SHA-256 verifies platform release archives, and atomically applies
// updates for macOS .app bundles and standalone desktop binaries.
package updater

import (
	"strconv"
	"strings"
)

type semver struct {
	major int
	minor int
	patch int
	pre   []string
	valid bool
}

func parseSemver(raw string) semver {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return semver{}
	}
	// Strip optional build metadata (+...).
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if preStr != "" {
			pre = strings.Split(preStr, ".")
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat := 0
	var err3 error
	if len(parts) == 3 {
		pat, err3 = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return semver{}
	}
	return semver{
		major: maj,
		minor: min,
		patch: pat,
		pre:   pre,
		valid: true,
	}
}

// CompareVersions compares two SemVer strings (with or without a leading "v").
// Returns -1 if a < b, 0 if equal, +1 if a > b. Invalid versions sort below
// valid versions so dev builds compare older than tagged releases.
func CompareVersions(a, b string) int {
	va, vb := parseSemver(a), parseSemver(b)
	if !va.valid && !vb.valid {
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	if !va.valid {
		return -1
	}
	if !vb.valid {
		return 1
	}
	if va.major != vb.major {
		return cmpInt(va.major, vb.major)
	}
	if va.minor != vb.minor {
		return cmpInt(va.minor, vb.minor)
	}
	if va.patch != vb.patch {
		return cmpInt(va.patch, vb.patch)
	}
	// Release without prerelease tag is newer than a prerelease of the same version.
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0
	}
	if len(va.pre) == 0 {
		return 1
	}
	if len(vb.pre) == 0 {
		return -1
	}
	n := min(len(va.pre), len(vb.pre))
	for i := 0; i < n; i++ {
		ai, aErr := strconv.Atoi(va.pre[i])
		bi, bErr := strconv.Atoi(vb.pre[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpInt(ai, bi)
			}
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if c := strings.Compare(va.pre[i], vb.pre[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(va.pre), len(vb.pre))
}

// IsDevVersion reports whether v is a local unversioned development build.
func IsDevVersion(v string) bool {
	return !parseSemver(v).valid
}

// IsNewer reports whether latest is strictly newer than current.
// Invalid/dev current versions are treated as older than any valid release tag.
func IsNewer(current, latest string) bool {
	if !parseSemver(latest).valid {
		return false
	}
	return CompareVersions(current, latest) < 0
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
