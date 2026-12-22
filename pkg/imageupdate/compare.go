package imageupdate

// TagOrder says how the tag of a store image relates to the tag of the image an app runs.
type TagOrder int

const (
	// TagUnrelated: not comparable (other repository, digest pin, floating tag such as latest, other tag shape,
	// prerelease store tag). Callers must leave the local image alone.
	TagUnrelated TagOrder = iota
	TagSame
	TagStoreNewer // the only case where the store tag may replace the local one
	TagLocalNewer
)

// CompareImageTags compares two image references of the same repository by version tag, with the same shape rules as
// the newer-tag check (see version.go). It never says TagStoreNewer unless the store tag is strictly greater.
func CompareImageTags(local, store string) TagOrder {
	l, _, err := parseRef(local)
	if err != nil {
		return TagUnrelated
	}
	s, _, err := parseRef(store)
	if err != nil {
		return TagUnrelated
	}

	if l.Host != s.Host || l.Repo != s.Repo {
		return TagUnrelated
	}

	if l.Tag == s.Tag {
		return TagSame
	}

	lv, ok := parseVersion(l.Tag)
	if !ok {
		return TagUnrelated
	}
	sv, ok := parseVersion(s.Tag)
	if !ok || sv.shape != lv.shape || (isPrerelease(sv) && !isPrerelease(lv)) {
		return TagUnrelated
	}

	switch {
	case sv.greater(lv):
		return TagStoreNewer
	case lv.greater(sv):
		return TagLocalNewer
	default:
		return TagSame
	}
}
