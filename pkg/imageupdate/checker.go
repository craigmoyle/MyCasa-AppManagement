// Package imageupdate tells whether a newer Docker image exists for the apps that are deployed: same tag rebuilt
// (digest) or a newer version tag. It never pulls or updates anything.
package imageupdate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/docker/distribution/reference"
)

const (
	StatusUpToDate            = "up_to_date"
	StatusUpdateAvailable     = "update_available"
	StatusNewerTagAvailable   = "newer_tag_available"
	StatusUnknown             = "unknown"
	StatusError               = "error"
	KindDigest                = "digest"
	KindTag                   = "tag"
	messageLoginRequired      = "registry requires login"
	messageNoLocalDigest      = "no registry digest for the local image (built locally or pulled by id)"
	messagePinnedByDigest     = "image is pinned by digest"
	messageTagListTruncated   = "tag list too long, newer-tag check skipped"
	messageBudgetExhausted    = "check time budget exhausted"
	messageNotFoundInRegistry = "image not found in registry (built locally, removed or private)"
)

// TagDigest is a tag and/or digest of an image. Empty strings when unknown.
type TagDigest struct {
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
}

type ServiceResult struct {
	Service   string    `json:"service"`
	Image     string    `json:"image"`
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	Current   TagDigest `json:"current"`
	Latest    TagDigest `json:"latest"`
	Message   string    `json:"message"`
	CheckedAt time.Time `json:"checked_at"`
}

type AppResult struct {
	AppID      string          `json:"app_id"`
	StoreAppID *string         `json:"store_app_id"`
	Title      string          `json:"title,omitempty"`
	Services   []ServiceResult `json:"services"`
}

func (a AppResult) UpdateAvailable() bool {
	for _, s := range a.Services {
		if s.Status == StatusUpdateAvailable || s.Status == StatusNewerTagAvailable {
			return true
		}
	}
	return false
}

// ServiceInput is what the inventory knows about one deployed service/container.
type ServiceInput struct {
	Service     string
	Image       string   // as configured, e.g. linuxserver/syncthing:1.29.7
	RepoDigests []string // RepoDigests of the image the app actually runs (or the local image by name when stopped)
	LocalNote   string   // set when the local image could not be inspected
}

type AppInput struct {
	ID         string
	StoreAppID *string
	Title      string
	Services   []ServiceInput
}

type checker struct {
	reg     *Registry
	now     func() time.Time
	digests map[string]digestResult
	tags    map[string]tagsResult
}

type digestResult struct {
	digest string
	err    error
}

type tagsResult struct {
	tags      []string
	truncated bool
	err       error
}

func newChecker(reg *Registry) *checker {
	return &checker{reg: reg, now: time.Now, digests: map[string]digestResult{}, tags: map[string]tagsResult{}}
}

func parseRef(image string) (Ref, reference.Named, error) {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return Ref{}, nil, err
	}
	if _, ok := named.(reference.Digested); ok {
		return Ref{}, nil, errors.New(messagePinnedByDigest)
	}
	tagged, ok := reference.TagNameOnly(named).(reference.Tagged)
	if !ok {
		return Ref{}, nil, errors.New("image has no tag")
	}

	host := reference.Domain(named)
	if host == "docker.io" || host == "index.docker.io" {
		host = "registry-1.docker.io"
	}

	return Ref{Host: host, Repo: reference.Path(named), Tag: tagged.Tag()}, named, nil
}

// localDigests picks the digests in repoDigests that belong to the same repository as named.
func localDigests(named reference.Named, repoDigests []string) []string {
	var out []string
	for _, rd := range repoDigests {
		repo, dig, ok := strings.Cut(rd, "@")
		if !ok {
			continue
		}
		n, err := reference.ParseNormalizedNamed(repo)
		if err != nil || n.Name() != named.Name() {
			continue
		}
		out = append(out, dig)
	}
	return out
}

// DigestFromID builds the RepoDigests entry for a container whose image can no longer be inspected by ID. With the
// containerd image store an image whose tag moved to a newer build is not kept, but its ID is its manifest digest.
func DigestFromID(image, imageID string) []string {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil || !strings.HasPrefix(imageID, "sha256:") {
		return nil
	}
	return []string{reference.TrimNamed(named).String() + "@" + imageID}
}

func (c *checker) digest(ctx context.Context, ref Ref) (string, error) {
	key := ref.String()
	if r, ok := c.digests[key]; ok {
		return r.digest, r.err
	}
	d, err := c.reg.Digest(ctx, ref)
	c.digests[key] = digestResult{d, err}
	return d, err
}

func (c *checker) tagList(ctx context.Context, ref Ref) ([]string, bool, error) {
	key := ref.Host + "/" + ref.Repo
	if r, ok := c.tags[key]; ok {
		return r.tags, r.truncated, r.err
	}
	t, trunc, err := c.reg.Tags(ctx, ref)
	c.tags[key] = tagsResult{t, trunc, err}
	return t, trunc, err
}

func (c *checker) checkService(ctx context.Context, in ServiceInput) ServiceResult {
	res := ServiceResult{Service: in.Service, Image: in.Image, Kind: KindDigest, CheckedAt: c.now().UTC()}

	ref, named, err := parseRef(in.Image)
	if err != nil {
		res.Status, res.Message = StatusUnknown, err.Error()
		return res
	}
	res.Current.Tag, res.Latest.Tag = ref.Tag, ref.Tag

	local := localDigests(named, in.RepoDigests)
	if len(local) > 0 {
		res.Current.Digest = local[0]
	}

	if len(local) == 0 {
		res.Status, res.Message = StatusUnknown, messageNoLocalDigest
		if in.LocalNote != "" {
			res.Message = in.LocalNote
		}
		return res
	}

	remote, err := c.digest(ctx, ref)
	if err != nil {
		res.Status, res.Message = classify(err)
		return res
	}
	res.Latest.Digest = remote

	for _, d := range local {
		if d == remote {
			res.Current.Digest = d
			res.Status = StatusUpToDate
			c.checkNewerTag(ctx, ref, &res)
			return res
		}
	}

	res.Status = StatusUpdateAvailable
	return res
}

// checkNewerTag upgrades an up_to_date result to newer_tag_available when the tag is a version and the registry
// has a higher tag of the same shape. Failures only add a note: the digest verdict stands.
func (c *checker) checkNewerTag(ctx context.Context, ref Ref, res *ServiceResult) {
	if _, ok := parseVersion(ref.Tag); !ok {
		return
	}

	tags, truncated, err := c.tagList(ctx, ref)
	if err != nil {
		_, msg := classify(err)
		res.Message = "newer-tag check failed: " + msg
		return
	}
	if truncated {
		res.Message = messageTagListTruncated
		return
	}

	newer, ok := newestTag(ref.Tag, tags)
	if !ok {
		return
	}

	res.Status, res.Kind = StatusNewerTagAvailable, KindTag
	res.Latest = TagDigest{Tag: newer}
	if d, err := c.digest(ctx, Ref{Host: ref.Host, Repo: ref.Repo, Tag: newer}); err == nil {
		res.Latest.Digest = d
	}
}

func classify(err error) (status, message string) {
	switch {
	case errors.Is(err, ErrLoginRequired):
		return StatusUnknown, messageLoginRequired
	case errors.Is(err, ErrNotFound):
		return StatusUnknown, messageNotFoundInRegistry
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return StatusError, messageBudgetExhausted
	default:
		return StatusError, fmt.Sprintf("%v", err)
	}
}
