package imageupdate

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

const (
	d1 = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	d2 = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	d3 = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
)

func checkOne(t *testing.T, f *fakeRegistry, image string, repoDigests ...string) ServiceResult {
	t.Helper()
	c := newChecker(fastRegistry())
	return c.checkService(context.Background(), ServiceInput{Service: "web", Image: image, RepoDigests: repoDigests})
}

func TestUpToDate(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate || res.Kind != KindDigest || res.Current.Digest != d1 || res.Latest.Digest != d1 || res.Current.Tag != "latest" {
		t.Fatalf("%+v", res)
	}
}

func TestDigestChanged(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d2)

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpdateAvailable || res.Kind != KindDigest || res.Current.Digest != d1 || res.Latest.Digest != d2 {
		t.Fatalf("%+v", res)
	}
}

// the local image holds the INDEX digest; a registry that only returned the child manifest would flag a false update.
func TestMultiArchIndexDigestIsCompared(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.single["testimg:latest"] = d3

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate {
		t.Fatalf("index digest not requested: %+v", res)
	}
}

func TestSingleManifestAndMissingDigestHeader(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.noDigestHeader = true // HEAD without the header: falls back to GET

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate {
		t.Fatalf("%+v", res)
	}
}

func TestOtherRepoDigestsAreIgnored(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)

	res := checkOne(t, f, f.image("testimg:latest"), "docker.io/library/other@"+d1)
	if res.Status != StatusUnknown || res.Message != messageNoLocalDigest {
		t.Fatalf("%+v", res)
	}
}

func TestAuthRequiredIsUnknown(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("secret/img:latest", d1)
	f.private["secret/img"] = true

	res := checkOne(t, f, f.image("secret/img:latest"), f.image("secret/img")+"@"+d1)
	if res.Status != StatusUnknown || res.Message != "registry requires login" {
		t.Fatalf("%+v", res)
	}
}

func TestNotFoundIsUnknown(t *testing.T) {
	f := newFakeRegistry(t)
	res := checkOne(t, f, f.image("nothere:latest"), f.image("nothere")+"@"+d1)
	if res.Status != StatusUnknown || res.Message != messageNotFoundInRegistry {
		t.Fatalf("%+v", res)
	}
}

func TestRateLimitThenSuccess(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.rateLimit = 2

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate {
		t.Fatalf("%+v", res)
	}
}

func TestRateLimitPersistsIsErrorAndShortCircuits(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.set("other:latest", d1)
	f.rateLimit = 1000

	c := newChecker(fastRegistry())
	r1 := c.checkService(context.Background(), ServiceInput{Image: f.image("testimg:latest"), RepoDigests: []string{f.image("testimg") + "@" + d1}})
	calls := f.headCalls
	r2 := c.checkService(context.Background(), ServiceInput{Image: f.image("other:latest"), RepoDigests: []string{f.image("other") + "@" + d1}})
	if r1.Status != StatusError || r2.Status != StatusError || f.headCalls != calls {
		t.Fatalf("%+v %+v calls=%d/%d", r1, r2, calls, f.headCalls)
	}
}

func TestNewerTag(t *testing.T) {
	f := newFakeRegistry(t)
	f.pageSize = 2 // force Link pagination
	for _, tag := range []string{"1.0.0", "1.1.0", "1.1.0-alpine", "latest", "0.9.0", "2.0.0-rc1"} {
		f.set("testimg:"+tag, d1)
	}
	f.set("testimg:1.1.0", d2)

	res := checkOne(t, f, f.image("testimg:1.0.0"), f.image("testimg")+"@"+d1)
	if res.Status != StatusNewerTagAvailable || res.Kind != KindTag || res.Latest.Tag != "1.1.0" || res.Latest.Digest != d2 || res.Current.Tag != "1.0.0" {
		t.Fatalf("%+v", res)
	}
	if f.tagCalls != 3 {
		t.Fatalf("expected 3 paginated tag calls, got %d", f.tagCalls)
	}
}

func TestLatestIsDigestOnly(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.set("testimg:9.9.9", d1)

	res := checkOne(t, f, f.image("testimg:latest"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate || f.tagCalls != 0 {
		t.Fatalf("%+v tagCalls=%d", res, f.tagCalls)
	}
}

func TestDigestUpdateWinsOverNewerTag(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:1.0.0", d2)
	f.set("testimg:1.1.0", d2)

	res := checkOne(t, f, f.image("testimg:1.0.0"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpdateAvailable || res.Kind != KindDigest {
		t.Fatalf("%+v", res)
	}
}

func TestTagListCapIsNotAnUpdateDecision(t *testing.T) {
	f := newFakeRegistry(t)
	f.pageSize = 1
	f.set("testimg:1.0.0", d1)
	for i := 0; i < maxTagPages+2; i++ {
		f.set("testimg:2."+string(rune('a'+i)), d1) // not versions; just make the list long
	}

	res := checkOne(t, f, f.image("testimg:1.0.0"), f.image("testimg")+"@"+d1)
	if res.Status != StatusUpToDate || res.Message != messageTagListTruncated {
		t.Fatalf("%+v", res)
	}
}

func TestPinnedAndInvalidImages(t *testing.T) {
	c := newChecker(fastRegistry())
	for _, img := range []string{"nginx@" + d1, "sha256:" + d1[7:], "UPPER/case:bad tag"} {
		if res := c.checkService(context.Background(), ServiceInput{Image: img}); res.Status != StatusUnknown {
			t.Fatalf("%s: %+v", img, res)
		}
	}
}

// TLS verification stays on: a registry with an untrusted certificate is an error, never "insecure OK".
func TestUntrustedTLSIsRejected(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Content-Digest", d1)
	}))
	defer srv.Close()

	r := fastRegistry()
	if tr := r.HTTP.Transport.(*http.Transport); tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify must be off")
	}
	_ = tls.Config{}

	// 127.0.0.1 is loopback: https fails on the certificate, then plain http hits a TLS port and fails too
	host := srv.Listener.Addr().String()
	if _, err := r.Digest(context.Background(), Ref{Host: host, Repo: "x", Tag: "latest"}); err == nil {
		t.Fatal("expected an error for an untrusted certificate")
	}
}

func TestNonLoopbackNeverUsesPlainHTTP(t *testing.T) {
	r := fastRegistry()
	if isLoopbackHost("registry.example.com:5000") || isLoopbackHost("10.0.0.5") || !isLoopbackHost("localhost:5000") || !isLoopbackHost("127.0.0.2:5000") || !isLoopbackHost("[::1]:5000") {
		t.Fatal("loopback detection")
	}
	_ = r
}

func TestDigestFromID(t *testing.T) {
	_, named, err := parseRef("localhost:5000/e2e/app1:latest")
	if err != nil {
		t.Fatal(err)
	}
	got := localDigests(named, DigestFromID("localhost:5000/e2e/app1:latest", d1))
	if len(got) != 1 || got[0] != d1 {
		t.Fatalf("%v", got)
	}
	if len(DigestFromID("nginx:1.27", "7c3f")) != 0 {
		t.Fatal("an image ID without sha256: prefix must not become a digest")
	}
}
