package imageupdate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
)

func TestMain(m *testing.M) {
	logger.LogInitConsoleOnly()
	m.Run()
}

// fakeRegistry implements the parts of the registry API v2 the checker uses: anonymous Bearer challenge + token
// endpoint, HEAD/GET manifests with content negotiation (index vs single manifest) and paginated tags/list.
type fakeRegistry struct {
	srv *httptest.Server

	mu             sync.Mutex
	manifests      map[string]string   // repo:tag -> digest served to clients that accept an OCI index
	single         map[string]string   // repo:tag -> digest served to clients that only accept single manifests (multi-arch child)
	tags           map[string][]string // repo -> tags
	private        map[string]bool     // repo -> token endpoint refuses (needs login)
	rateLimit      int                 // answer 429 this many times before succeeding
	pageSize       int
	headCalls      int
	tagCalls       int
	noDigestHeader bool
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{manifests: map[string]string{}, single: map[string]string{}, tags: map[string][]string{}, private: map[string]bool{}, pageSize: 1000}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRegistry) host() string                { return strings.TrimPrefix(f.srv.URL, "http://") }
func (f *fakeRegistry) image(repoTag string) string { return f.host() + "/" + repoTag }

func (f *fakeRegistry) set(repoTag, digest string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manifests[repoTag] = digest
	repo, tag, _ := strings.Cut(repoTag, ":")
	for _, t := range f.tags[repo] {
		if t == tag {
			return
		}
	}
	f.tags[repo] = append(f.tags[repo], tag)
}

func (f *fakeRegistry) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.URL.Path == "/token" {
		scope := r.URL.Query().Get("scope") // repository:<repo>:pull
		repo := strings.TrimSuffix(strings.TrimPrefix(scope, "repository:"), ":pull")
		if f.private[repo] {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-" + repo, "expires_in": 300})
		return
	}

	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/v2/"), "/", 10)
	var repo, kind, ref string
	for i, p := range parts {
		if p == "manifests" || p == "tags" {
			repo, kind, ref = strings.Join(parts[:i], "/"), p, strings.Join(parts[i+1:], "/")
		}
	}
	if repo == "" {
		w.WriteHeader(http.StatusOK)
		return
	}

	if r.Header.Get("Authorization") != "Bearer tok-"+repo {
		w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="fake",scope="repository:%s:pull"`, f.srv.URL, repo))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if f.rateLimit > 0 {
		f.rateLimit--
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	switch kind {
	case "manifests":
		f.headCalls++
		d, ok := f.manifests[repo+":"+ref]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if c, ok := f.single[repo+":"+ref]; ok && !strings.Contains(r.Header.Get("Accept"), "application/vnd.oci.image.index.v1+json") {
			d = c
		}
		if !f.noDigestHeader || r.Method == http.MethodGet {
			w.Header().Set("Docker-Content-Digest", d)
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		w.WriteHeader(http.StatusOK)
	case "tags":
		f.tagCalls++
		all := f.tags[repo]
		start := 0
		if last := r.URL.Query().Get("last"); last != "" {
			for i, t := range all {
				if t == last {
					start = i + 1
				}
			}
		}
		end := start + f.pageSize
		if end < len(all) {
			w.Header().Set("Link", fmt.Sprintf(`</v2/%s/tags/list?n=%d&last=%s>; rel="next"`, repo, f.pageSize, all[end-1]))
		} else {
			end = len(all)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": repo, "tags": all[start:end]})
	}
}

func fastRegistry() *Registry {
	r := NewRegistry()
	r.Delay, r.Backoff, r.MaxWait = 0, time.Millisecond, 10*time.Millisecond
	return r
}

var _ = strconv.Itoa
