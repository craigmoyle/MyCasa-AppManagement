package imageupdate

import (
	"regexp"
	"strconv"
	"strings"
)

// version is a parsed tag like v1.2.3, 16.2-alpine or 5.12.0-ls289.
type version struct {
	v      bool     // leading "v"
	nums   []uint64 // MAJOR[.MINOR[.PATCH[.BUILD]]]
	suffix string   // everything after the numeric part, e.g. "-alpine", "-ls289"
	shape  string   // v-prefix + component count + suffix with digit runs replaced by '#'
	snums  []uint64 // digit runs inside the suffix (ls289 -> 289), compared after nums
}

var (
	versionRe = regexp.MustCompile(`^(v?)(\d+(?:\.\d+){0,3})(.*)$`)
	digitsRe  = regexp.MustCompile(`\d+`)
	// word-ish tokens that mark a prerelease. Compared on whole tokens so "-alpine" does not match "alpha".
	prereleaseRe = regexp.MustCompile(`(?i)(^|[-_.])(alpha|beta|rc|pre|preview|dev|nightly|snapshot|canary|unstable|test|edge)([-_.\d]|$)`)
)

// parseVersion returns false when the tag is not a version we are willing to order: floating names
// (latest, stable, main), hashes and anything else that does not start with MAJOR[.MINOR...].
//
// shortcut: no semver pre-release ordering (1.0.0-rc1 < 1.0.0), tags only compare within the same shape.
func parseVersion(tag string) (version, bool) {
	m := versionRe.FindStringSubmatch(tag)
	if m == nil {
		return version{}, false
	}

	ver := version{v: m[1] == "v", suffix: m[3]}

	parts := strings.Split(m[2], ".")
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return version{}, false
		}
		ver.nums = append(ver.nums, n)
	}

	if ver.suffix != "" {
		// the suffix must read like a label ("-alpine", "_x", "ubu2604-ls53"), not like a hash tail ("f2a9c1")
		c := ver.suffix[0]
		if c != '-' && c != '_' && !(len(ver.suffix) >= 3 && isLetters(ver.suffix[:3])) {
			return version{}, false
		}
		for _, d := range digitsRe.FindAllString(ver.suffix, -1) {
			n, err := strconv.ParseUint(d, 10, 64)
			if err != nil {
				return version{}, false
			}
			ver.snums = append(ver.snums, n)
		}
	}

	prefix := ""
	if ver.v {
		prefix = "v"
	}
	ver.shape = prefix + strconv.Itoa(len(ver.nums)) + "|" + digitsRe.ReplaceAllString(ver.suffix, "#")

	return ver, true
}

func isLetters(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func isPrerelease(ver version) bool { return prereleaseRe.MatchString(ver.suffix) }

// greater reports a > b. Both must have the same shape.
func (a version) greater(b version) bool {
	for i := range a.nums {
		if a.nums[i] != b.nums[i] {
			return a.nums[i] > b.nums[i]
		}
	}
	for i := range a.snums {
		if a.snums[i] != b.snums[i] {
			return a.snums[i] > b.snums[i]
		}
	}
	return false
}

// newestTag returns the highest tag strictly greater than current among tags with the same shape.
func newestTag(current string, tags []string) (string, bool) {
	cur, ok := parseVersion(current)
	if !ok {
		return "", false
	}

	best, bestTag := cur, ""
	for _, t := range tags {
		cand, ok := parseVersion(t)
		if !ok || cand.shape != cur.shape || (isPrerelease(cand) && !isPrerelease(cur)) {
			continue
		}
		if cand.greater(best) {
			best, bestTag = cand, t
		}
	}

	return bestTag, bestTag != ""
}
