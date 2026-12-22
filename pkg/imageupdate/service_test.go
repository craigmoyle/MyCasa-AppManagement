package imageupdate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClampInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"": DefaultInterval, "garbage": DefaultInterval, "-5h": DefaultInterval, "0": DefaultInterval,
		"30m": time.Hour, "59m": time.Hour, "1h": time.Hour, "6h": 6 * time.Hour, "12h": 12 * time.Hour, " 24h ": 24 * time.Hour,
	} {
		if got := ClampInterval(in); got != want {
			t.Errorf("ClampInterval(%q)=%v want %v", in, got, want)
		}
	}
}

type events struct {
	mu   sync.Mutex
	list []map[string]string
}

func (e *events) publish(_ context.Context, p map[string]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, p)
}
func (e *events) count() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.list) }

func newTestService(t *testing.T, f *fakeRegistry, statePath string, ev *events, apps func() []AppInput) *Service {
	t.Helper()
	s := New(Config{Enabled: true, Interval: time.Hour, StatePath: statePath}, func(context.Context) ([]AppInput, error) { return apps(), nil }, fastRegistry(), ev.publish)
	return s
}

func TestNotificationsAreNotRepeatedAcrossRestarts(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	f.set("testimg:1.0.0", d1)

	state := filepath.Join(t.TempDir(), "sub", "image-updates.json")
	ev := &events{}
	apps := func() []AppInput {
		return []AppInput{
			{ID: "app1", Title: "App One", Services: []ServiceInput{{Service: "web", Image: f.image("testimg:latest"), RepoDigests: []string{f.image("testimg") + "@" + d1}}}},
			{ID: "app2", Services: []ServiceInput{{Service: "web", Image: f.image("testimg:1.0.0"), RepoDigests: []string{f.image("testimg") + "@" + d1}}}},
		}
	}

	ctx := context.Background()
	s := newTestService(t, f, state, ev, apps)
	s.run(ctx, nil)
	if ev.count() != 0 {
		t.Fatalf("up to date apps must not notify, got %d", ev.count())
	}

	f.set("testimg:latest", d2) // rebuilt
	f.set("testimg:1.1.0", d1)  // new version tag appears

	s.run(ctx, nil)
	if ev.count() != 2 {
		t.Fatalf("want 2 events, got %d: %v", ev.count(), ev.list)
	}
	byApp := map[string]map[string]string{}
	for _, e := range ev.list {
		byApp[e["app:name"]] = e
	}
	if e := byApp["app1"]; e["image:kind"] != "digest" || e["image:current"] != shortDigest(d1) || e["image:latest"] != shortDigest(d2) || e["app:title"] != "App One" || e["image:name"] != f.image("testimg:latest") {
		t.Fatalf("app1 event: %v", e)
	}
	if e := byApp["app2"]; e["image:kind"] != "tag" || e["image:current"] != "1.0.0" || e["image:latest"] != "1.1.0" || e["app:title"] != "app2" {
		t.Fatalf("app2 event: %v", e)
	}

	s.run(ctx, nil) // same state again
	if ev.count() != 2 {
		t.Fatalf("repeated run notified again: %d", ev.count())
	}

	// restart: new service instance on the same state file
	s2 := newTestService(t, f, state, ev, apps)
	s2.run(ctx, nil)
	if ev.count() != 2 {
		t.Fatalf("restart notified again: %d", ev.count())
	}
	if st := s2.Status(); len(st.Apps) != 2 || st.LastRunAt == nil || !st.Apps[0].UpdateAvailable() {
		t.Fatalf("results not persisted: %+v", st)
	}

	// a newer rebuild is a new transition and notifies again
	f.set("testimg:latest", d3)
	s2.run(ctx, nil)
	if ev.count() != 3 {
		t.Fatalf("new transition not notified: %d", ev.count())
	}

	fi, err := os.Stat(state)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v err %v", fi, err)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(state), ".image-updates-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}

func TestSingleAppRecheckAndRemoval(t *testing.T) {
	f := newFakeRegistry(t)
	f.set("testimg:latest", d1)
	ev := &events{}
	present := true
	apps := func() []AppInput {
		if !present {
			return nil
		}
		return []AppInput{{ID: "app1", Services: []ServiceInput{{Service: "web", Image: f.image("testimg:latest"), RepoDigests: []string{f.image("testimg") + "@" + d1}}}}}
	}
	s := newTestService(t, f, "", ev, apps)
	s.run(context.Background(), nil)
	f.set("testimg:latest", d2)
	s.run(context.Background(), map[string]bool{"app1": true})
	if !s.Status().Apps[0].UpdateAvailable() || ev.count() != 1 {
		t.Fatal("single app recheck should see the update")
	}
	present = false
	s.run(context.Background(), map[string]bool{"app1": true})
	if len(s.Status().Apps) != 0 {
		t.Fatal("removed app should disappear")
	}
}

func TestSchedulerRunsNeverOverlapsAndStops(t *testing.T) {
	var running, maxRunning, runs int32
	block := make(chan struct{})
	inv := func(ctx context.Context) ([]AppInput, error) {
		n := atomic.AddInt32(&running, 1)
		if n > atomic.LoadInt32(&maxRunning) {
			atomic.StoreInt32(&maxRunning, n)
		}
		atomic.AddInt32(&runs, 1)
		<-block
		atomic.AddInt32(&running, -1)
		return nil, nil
	}
	s := New(Config{Enabled: true, Interval: time.Hour, InitialDelay: time.Millisecond}, inv, fastRegistry(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)

	waitFor(t, func() bool { return atomic.LoadInt32(&running) == 1 })
	if !s.Status().Checking {
		t.Fatal("status should say checking")
	}
	for i := 0; i < 5; i++ { // idempotent: no second full run while one is running
		s.Trigger("")
	}
	s.Trigger("app1") // queued per-app run, still not concurrent
	close(block)

	waitFor(t, func() bool { return !s.Status().Checking && atomic.LoadInt32(&runs) >= 2 })
	cancel()
	s.Wait(2 * time.Second)

	if atomic.LoadInt32(&maxRunning) != 1 {
		t.Fatalf("runs overlapped: %d", maxRunning)
	}
	if r := atomic.LoadInt32(&runs); r != 2 {
		t.Fatalf("want exactly 1 scheduled full run + 1 queued app run, got %d", r)
	}
	select {
	case <-s.done:
	default:
		t.Fatal("scheduler did not stop")
	}
}

func TestDisabledNeverRuns(t *testing.T) {
	called := int32(0)
	s := New(Config{Enabled: false, InitialDelay: time.Millisecond}, func(context.Context) ([]AppInput, error) { atomic.AddInt32(&called, 1); return nil, nil }, fastRegistry(), nil)
	s.Start(context.Background())
	s.Trigger("")
	s.Wait(time.Second)
	time.Sleep(50 * time.Millisecond)
	if atomic.LoadInt32(&called) != 0 || s.Status().Enabled || s.Status().NextRunAt != nil {
		t.Fatal("disabled service must not run or schedule")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestWebhookNtfyAndJSON(t *testing.T) {
	type got struct {
		title, tags, ctype, body string
	}
	ch := make(chan got, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- got{r.Header.Get("Title"), r.Header.Get("Tags"), r.Header.Get("Content-Type"), string(b)}
	}))
	defer srv.Close()

	n := Notification{
		App: AppResult{AppID: "app1", Title: "App One"},
		Svc: ServiceResult{Image: "x/y:1.0", Kind: KindTag, Current: TagDigest{Tag: "1.0"}, Latest: TagDigest{Tag: "1.1"}},
	}

	newWebhook(srv.URL+"/secret-topic", "ntfy").send(context.Background(), n)
	g := <-ch
	if g.title != "Update available: App One" || g.tags != "package" || g.body != "App One: x/y:1.0 1.0 -> 1.1" {
		t.Fatalf("ntfy: %+v", g)
	}

	newWebhook(srv.URL+"/hook", "json").send(context.Background(), n)
	g = <-ch
	var m map[string]string
	if err := json.Unmarshal([]byte(g.body), &m); err != nil || g.ctype != "application/json" || m["app"] != "app1" || m["latest"] != "1.1" || m["kind"] != "tag" {
		t.Fatalf("json: %+v %v", g, m)
	}

	if newWebhook("ftp://x/y", "") != nil || newWebhook("not a url", "") != nil || newWebhook("", "") != nil {
		t.Fatal("invalid/empty URLs must disable the webhook")
	}
}

func TestWebhookRefusesCrossHostRedirect(t *testing.T) {
	hit := int32(0)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hit, 1) }))
	defer target.Close()
	// 127.0.0.1:A redirects to localhost:B: different host
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+target.Listener.Addr().String()[len("127.0.0.1:"):]+"/x", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()

	newWebhook(redir.URL, "json").send(context.Background(), Notification{})
	if atomic.LoadInt32(&hit) != 0 {
		t.Fatal("webhook followed a redirect to another host")
	}
}
