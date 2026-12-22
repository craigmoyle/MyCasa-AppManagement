package imageupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrLoginRequired: the registry wants credentials (private image or anonymous pulls refused).
	ErrLoginRequired = errors.New("registry requires login")
	// ErrNotFound: the repository or tag does not exist (or is hidden from anonymous users).
	ErrNotFound = errors.New("image not found in registry")
	// ErrRateLimited: the registry kept answering 429/503 after our retries.
	ErrRateLimited = errors.New("registry rate limit reached")
)

const (
	maxTagPages = 20
	tagPageSize = 1000
	maxBody     = 32 << 20

	manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

// Registry is a minimal anonymous Docker Registry HTTP API v2 client (HEAD manifest, tags/list).
//
// Requests to one registry host are sequential with a small delay in between; 429/503 are retried with
// Retry-After/backoff and, when they persist, short-circuit the rest of the run for that host.
// TLS is always verified. Plain HTTP is used only for loopback registries (what Docker itself treats as insecure by default).
type Registry struct {
	HTTP           *http.Client
	Delay          time.Duration // pause between requests to the same host
	RequestTimeout time.Duration
	MaxRetries     int
	Backoff        time.Duration // first backoff when 429 carries no Retry-After; doubles each retry
	MaxWait        time.Duration // cap for a single Retry-After / backoff wait

	mu    sync.Mutex
	hosts map[string]*hostState
}

type hostState struct {
	mu        sync.Mutex // held for the whole request: sequential per registry
	tmu       sync.Mutex // guards tokens (a redirect target's state is used without holding its mu)
	last      time.Time
	scheme    string
	blocked   time.Time // rate limited until
	tokens    map[string]token
	loopback  bool
	schemeSet bool
}

type token struct {
	value   string
	expires time.Time
}

func NewRegistry() *Registry {
	return &Registry{
		HTTP: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 20 * time.Second,
				ForceAttemptHTTP2:     true,
				DisableKeepAlives:     true,
			},
			// redirects are followed by hand so credentials/tokens are handled per host (lscr.io -> ghcr.io)
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Delay:          250 * time.Millisecond,
		RequestTimeout: 20 * time.Second,
		MaxRetries:     3,
		Backoff:        2 * time.Second,
		MaxWait:        30 * time.Second,
		hosts:          map[string]*hostState{},
	}
}

// Ref is an image reference split into what registry calls need.
type Ref struct {
	Host string // registry API host[:port], docker.io is mapped to registry-1.docker.io
	Repo string // path incl. library/ for Docker Hub official images
	Tag  string
}

func (r Ref) String() string { return r.Host + "/" + r.Repo + ":" + r.Tag }

func (r *Registry) host(h string) *hostState {
	r.mu.Lock()
	defer r.mu.Unlock()
	hs, ok := r.hosts[h]
	if !ok {
		hs = &hostState{tokens: map[string]token{}, loopback: isLoopbackHost(h)}
		r.hosts[h] = hs
	}
	return hs
}

func isLoopbackHost(h string) bool {
	name := h
	if hn, _, err := net.SplitHostPort(h); err == nil {
		name = hn
	}
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(name, "[]"))
	return ip != nil && ip.IsLoopback()
}

// Digest returns the digest the registry serves for ref.Tag: the index digest for multi-arch tags, the manifest
// digest otherwise. That is what `RepoDigests` holds after a pull.
func (r *Registry) Digest(ctx context.Context, ref Ref) (string, error) {
	path := "/v2/" + ref.Repo + "/manifests/" + ref.Tag

	resp, _, err := r.do(ctx, ref.Host, http.MethodHead, path, ref.Repo, manifestAccept)
	if err == nil {
		defer resp.Body.Close()
		if d := resp.Header.Get("Docker-Content-Digest"); d != "" {
			return d, nil
		}
	} else if !errors.Is(err, errMethodNotAllowed) {
		return "", err
	}

	// HEAD unsupported or no digest header: GET and hash the exact bytes, which is the digest by definition.
	resp, _, err = r.do(ctx, ref.Host, http.MethodGet, path, ref.Repo, manifestAccept)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if d := resp.Header.Get("Docker-Content-Digest"); d != "" {
		return d, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(resp.Body, maxBody)); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// Tags lists all tags of the repository. truncated=true means the list exceeded the page cap and is incomplete.
func (r *Registry) Tags(ctx context.Context, ref Ref) (tags []string, truncated bool, err error) {
	path := "/v2/" + ref.Repo + "/tags/list?n=" + strconv.Itoa(tagPageSize)

	for page := 0; ; page++ {
		if page >= maxTagPages {
			return tags, true, nil
		}

		resp, finalURL, err := r.do(ctx, ref.Host, http.MethodGet, path, ref.Repo, "application/json")
		if err != nil {
			return nil, false, err
		}

		var body struct {
			Tags []string `json:"tags"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body)
		link := resp.Header.Get("Link")
		resp.Body.Close()
		if err != nil {
			return nil, false, fmt.Errorf("invalid tag list: %w", err)
		}
		tags = append(tags, body.Tags...)

		next := nextLink(link, finalURL)
		if next == nil {
			return tags, false, nil
		}
		if !strings.EqualFold(next.Host, finalURL.Host) {
			return tags, false, nil // never follow pagination to another host
		}
		path = next.RequestURI()
	}
}

var linkRe = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)

func nextLink(header string, base *url.URL) *url.URL {
	m := linkRe.FindStringSubmatch(header)
	if m == nil {
		return nil
	}
	u, err := base.Parse(m[1])
	if err != nil {
		return nil
	}
	return u
}

var errMethodNotAllowed = errors.New("method not allowed")

// do performs one registry request with auth, redirect, retry and politeness handling. The caller closes resp.Body.
// The returned URL is where the final answer came from (after redirects), used to resolve Link headers.
func (r *Registry) do(ctx context.Context, host, method, path, repo, accept string) (*http.Response, *url.URL, error) {
	hs := r.host(host)
	hs.mu.Lock()
	defer hs.mu.Unlock()

	if until := hs.blocked; time.Now().Before(until) {
		return nil, nil, fmt.Errorf("%w (retry after %s)", ErrRateLimited, until.Format(time.RFC3339))
	}

	curHost, curPath := host, path
	retries := 0
	authed := map[string]bool{}

	for hop := 0; hop < 8; hop++ {
		chs := hs
		if curHost != host {
			chs = r.host(curHost) // redirect target (e.g. ghcr.io): its own tokens; not locked, we serialize on the origin
		}

		if err := r.pause(ctx, hs); err != nil {
			return nil, nil, err
		}

		resp, u, err := r.send(ctx, chs, curHost, method, curPath, repo, accept)
		if err != nil {
			return nil, nil, err
		}

		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			return resp, u, nil

		case resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect:
			loc, perr := u.Parse(resp.Header.Get("Location"))
			resp.Body.Close()
			if perr != nil || (loc.Scheme != "https" && !isLoopbackHost(loc.Host)) {
				return nil, nil, fmt.Errorf("registry sent an unusable redirect")
			}
			curHost, curPath = loc.Host, loc.RequestURI()

		case resp.StatusCode == http.StatusUnauthorized:
			challenge := resp.Header.Get("Www-Authenticate")
			resp.Body.Close()
			key := curHost + "|" + curPath
			if authed[key] {
				return nil, nil, ErrLoginRequired // we already sent a token and it was refused
			}
			authed[key] = true
			if err := r.authenticate(ctx, chs, curHost, challenge, repo); err != nil {
				return nil, nil, err
			}

		case resp.StatusCode == http.StatusForbidden:
			resp.Body.Close()
			return nil, nil, ErrLoginRequired

		case resp.StatusCode == http.StatusNotFound:
			resp.Body.Close()
			return nil, nil, ErrNotFound

		case resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
			resp.Body.Close()
			return nil, nil, errMethodNotAllowed

		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable:
			wait := retryAfter(resp.Header.Get("Retry-After"), r.Backoff<<retries)
			resp.Body.Close()
			if retries >= r.MaxRetries {
				hs.blocked = time.Now().Add(r.cap(wait))
				return nil, nil, ErrRateLimited
			}
			retries++
			if err := sleep(ctx, r.cap(wait)); err != nil {
				return nil, nil, err
			}

		default:
			resp.Body.Close()
			return nil, nil, fmt.Errorf("registry answered %s", resp.Status)
		}
	}

	return nil, nil, errors.New("too many redirects")
}

func (r *Registry) cap(d time.Duration) time.Duration {
	if d > r.MaxWait {
		return r.MaxWait
	}
	return d
}

func (r *Registry) pause(ctx context.Context, hs *hostState) error {
	if wait := r.Delay - time.Since(hs.last); wait > 0 {
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
	hs.last = time.Now()
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func retryAfter(h string, fallback time.Duration) time.Duration {
	if h == "" {
		return fallback
	}
	if s, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
		return 0
	}
	return fallback
}

// send issues the request once. https first; for loopback registries plain http is the fallback.
func (r *Registry) send(ctx context.Context, hs *hostState, host, method, path, repo, accept string) (*http.Response, *url.URL, error) {
	schemes := []string{"https"}
	if hs.loopback {
		schemes = []string{"https", "http"}
		if hs.schemeSet {
			schemes = []string{hs.scheme}
		}
	}

	var lastErr error
	for _, scheme := range schemes {
		u := &url.URL{Scheme: scheme, Host: host}
		if p, q, ok := strings.Cut(path, "?"); ok {
			u.Path, u.RawQuery = p, q
		} else {
			u.Path = path
		}

		rctx, cancel := context.WithTimeout(ctx, r.RequestTimeout)
		req, err := http.NewRequestWithContext(rctx, method, u.String(), nil)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "CasaOS-AppManagement-update-check")
		if tk, ok := hs.cached(repo); ok {
			req.Header.Set("Authorization", "Bearer "+tk)
		}

		resp, err := r.HTTP.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			continue
		}
		resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}

		if hs.loopback {
			hs.scheme, hs.schemeSet = scheme, true
		}
		return resp, u, nil
	}

	return nil, nil, scrub(lastErr)
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error { err := c.ReadCloser.Close(); c.cancel(); return err }

func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

func (hs *hostState) cached(repo string) (string, bool) {
	hs.tmu.Lock()
	defer hs.tmu.Unlock()
	t, ok := hs.tokens[repo]
	if !ok || time.Now().After(t.expires) {
		return "", false
	}
	return t.value, true
}

var challengeParamRe = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^,\s]*))`)

// authenticate handles a 401 challenge: anonymous Bearer token flow only. Basic / unknown schemes mean credentials.
func (r *Registry) authenticate(ctx context.Context, hs *hostState, host, challenge, repo string) error {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(challenge), " ")
	if !strings.EqualFold(scheme, "bearer") {
		return ErrLoginRequired
	}

	params := map[string]string{}
	for _, m := range challengeParamRe.FindAllStringSubmatch(rest, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		params[strings.ToLower(m[1])] = v
	}

	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" || (realm.Scheme != "https" && !(realm.Scheme == "http" && isLoopbackHost(realm.Host))) {
		return errors.New("registry sent an unusable auth challenge")
	}

	scope := params["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", scope)
	realm.RawQuery = q.Encode()

	for retries := 0; ; retries++ {
		rctx, cancel := context.WithTimeout(ctx, r.RequestTimeout)
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, realm.String(), nil)
		if err != nil {
			cancel()
			return err
		}
		req.Header.Set("User-Agent", "CasaOS-AppManagement-update-check")
		resp, err := r.HTTP.Do(req)
		if err != nil {
			cancel()
			return scrub(err)
		}

		var body struct {
			Token       string `json:"token"`
			AccessToken string `json:"access_token"`
			ExpiresIn   int    `json:"expires_in"`
		}
		status := resp.StatusCode
		wait := retryAfter(resp.Header.Get("Retry-After"), r.Backoff<<retries)
		if status == http.StatusOK {
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		}
		resp.Body.Close()
		cancel()

		switch {
		case status == http.StatusOK:
			if err != nil {
				return fmt.Errorf("invalid token response: %w", err)
			}
			tk := body.Token
			if tk == "" {
				tk = body.AccessToken
			}
			if tk == "" {
				return ErrLoginRequired
			}
			ttl := time.Duration(body.ExpiresIn) * time.Second
			if ttl <= 0 {
				ttl = 60 * time.Second
			}
			hs.tmu.Lock()
			hs.tokens[repo] = token{value: tk, expires: time.Now().Add(ttl - ttl/10)}
			hs.tmu.Unlock()
			return nil
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return ErrLoginRequired
		case status == http.StatusTooManyRequests && retries < r.MaxRetries:
			if err := sleep(ctx, r.cap(wait)); err != nil {
				return err
			}
		case status == http.StatusTooManyRequests:
			hs.blocked = time.Now().Add(r.cap(wait))
			return ErrRateLimited
		default:
			return fmt.Errorf("token endpoint answered %d", status)
		}
	}
}
