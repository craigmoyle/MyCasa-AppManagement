package imageupdate

import (
	"context"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"go.uber.org/zap"
)

const (
	DefaultInterval = 12 * time.Hour
	MinInterval     = time.Hour
)

// ClampInterval parses UpdateCheckInterval: empty/invalid -> 12h, anything below 1h -> 1h.
func ClampInterval(s string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d <= 0 {
		return DefaultInterval
	}
	if d < MinInterval {
		return MinInterval
	}
	return d
}

type Config struct {
	Enabled       bool
	Interval      time.Duration
	InitialDelay  time.Duration // first scheduled run; a random 0-25% is added
	RunBudget     time.Duration // upper bound for one run
	StatePath     string
	WebhookURL    string
	WebhookFormat string
}

// Inventory lists the deployed apps with the digests of the images they run. It talks to Docker only.
type Inventory func(ctx context.Context) ([]AppInput, error)

// Publisher emits the message bus event; props are the event properties.
type Publisher func(ctx context.Context, props map[string]string)

type Notification struct {
	App AppResult
	Svc ServiceResult
}

type Service struct {
	cfg     Config
	inv     Inventory
	reg     *Registry
	publish Publisher
	hook    *webhook

	mu          sync.Mutex
	st          *state
	checking    bool
	runningFull bool
	fullPending bool
	pending     map[string]bool
	nextRun     time.Time

	kick chan struct{}
	done chan struct{}
}

func New(cfg Config, inv Inventory, reg *Registry, publish Publisher) *Service {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	} else if cfg.Interval < MinInterval {
		cfg.Interval = MinInterval
	}
	if cfg.InitialDelay <= 0 {
		cfg.InitialDelay = 2 * time.Minute
	}
	if cfg.RunBudget <= 0 {
		cfg.RunBudget = 20 * time.Minute
	}

	return &Service{
		cfg: cfg, inv: inv, reg: reg, publish: publish,
		hook:    newWebhook(cfg.WebhookURL, cfg.WebhookFormat),
		st:      loadState(cfg.StatePath),
		pending: map[string]bool{},
		kick:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
}

// Start launches the scheduler. It returns immediately; Wait blocks until the scheduler has stopped (ctx cancelled).
func (s *Service) Start(ctx context.Context) {
	if !s.cfg.Enabled {
		logger.Info("image update check is disabled (UpdateCheckEnabled = false)")
		close(s.done)
		return
	}
	go s.loop(ctx)
}

func (s *Service) Wait(timeout time.Duration) {
	select {
	case <-s.done:
	case <-time.After(timeout):
	}
}

func (s *Service) loop(ctx context.Context) {
	defer close(s.done)

	delay := s.cfg.InitialDelay + time.Duration(rand.Int63n(int64(s.cfg.InitialDelay/4)+1))
	timer := time.NewTimer(delay)
	defer timer.Stop()
	s.setNext(time.Now().Add(delay))

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.mu.Lock()
			s.fullPending = true
			s.mu.Unlock()
		case <-s.kick:
		}

		if s.drain(ctx) {
			timer.Reset(s.cfg.Interval)
			s.setNext(time.Now().Add(s.cfg.Interval))
		}
	}
}

func (s *Service) setNext(t time.Time) {
	s.mu.Lock()
	s.nextRun = t
	s.mu.Unlock()
}

// drain runs queued work one run at a time (never overlapping). Reports whether a full run happened.
func (s *Service) drain(ctx context.Context) (ranFull bool) {
	for ctx.Err() == nil {
		s.mu.Lock()
		full := s.fullPending
		var only map[string]bool
		if !full && len(s.pending) > 0 {
			only = s.pending
		}
		if !full && only == nil {
			s.mu.Unlock()
			return ranFull
		}
		s.fullPending, s.pending = false, map[string]bool{}
		s.checking, s.runningFull = true, full
		s.mu.Unlock()

		s.run(ctx, only)

		s.mu.Lock()
		s.checking, s.runningFull = false, false
		s.mu.Unlock()
		ranFull = ranFull || full
	}
	return ranFull
}

// Trigger asks for a check of one app (appID) or of all apps (""). It never blocks and never starts a second
// concurrent run: a full request while a full run is running or queued is a no-op.
func (s *Service) Trigger(appID string) {
	if !s.cfg.Enabled {
		return
	}

	s.mu.Lock()
	if appID == "" {
		if s.runningFull || s.fullPending {
			s.mu.Unlock()
			return
		}
		s.fullPending = true
	} else {
		s.pending[appID] = true
	}
	s.mu.Unlock()

	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Service) Enabled() bool { return s.cfg.Enabled }

type Status struct {
	Enabled   bool
	Checking  bool
	Interval  time.Duration
	LastRunAt *time.Time
	NextRunAt *time.Time
	Apps      []AppResult
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := Status{Enabled: s.cfg.Enabled, Checking: s.checking, Interval: s.cfg.Interval, Apps: []AppResult{}}
	if !s.st.LastRunAt.IsZero() {
		t := s.st.LastRunAt
		st.LastRunAt = &t
	}
	if s.cfg.Enabled && !s.nextRun.IsZero() {
		t := s.nextRun.UTC()
		st.NextRunAt = &t
	}
	for _, a := range s.st.Apps {
		st.Apps = append(st.Apps, a)
	}
	sort.Slice(st.Apps, func(i, j int) bool { return st.Apps[i].AppID < st.Apps[j].AppID })
	return st
}

func (s *Service) run(ctx context.Context, only map[string]bool) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RunBudget)
	defer cancel()

	apps, err := s.inv(ctx)
	if err != nil {
		logger.Error("image update check: failed to list deployed apps", zap.Error(err))
		return
	}

	c := newChecker(s.reg)
	seen := map[string]bool{}

	for _, app := range apps {
		seen[app.ID] = true
		if only != nil && !only[app.ID] {
			continue
		}

		res := AppResult{AppID: app.ID, StoreAppID: app.StoreAppID, Title: app.Title, Services: []ServiceResult{}}
		for _, svc := range app.Services {
			res.Services = append(res.Services, c.checkService(ctx, svc))
		}

		for _, n := range s.record(res) {
			s.notify(ctx, n)
		}
	}

	s.finish(only, seen)
}

// record stores an app's result and returns the transitions that were not notified yet. The notified marker is
// persisted before anything is sent: a crash loses one notification rather than repeating it forever.
func (s *Service) record(res AppResult) []Notification {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.st.Apps[res.AppID] = res

	var out []Notification
	live := map[string]bool{}
	for _, svc := range res.Services {
		key := res.AppID + "|" + svc.Image
		live[key] = true
		switch svc.Status {
		case StatusUpdateAvailable, StatusNewerTagAvailable:
			ident := svc.Latest.Digest
			if svc.Kind == KindTag {
				ident = svc.Latest.Tag
			}
			if s.st.Notified[key] != ident {
				s.st.Notified[key] = ident
				out = append(out, Notification{App: res, Svc: svc})
			}
		case StatusUpToDate:
			delete(s.st.Notified, key)
		}
	}
	for key := range s.st.Notified {
		if strings.HasPrefix(key, res.AppID+"|") && !live[key] {
			delete(s.st.Notified, key)
		}
	}

	s.st.save(s.cfg.StatePath)
	return out
}

// finish drops apps that are no longer deployed; a full run also stamps LastRunAt.
func (s *Service) finish(only map[string]bool, seen map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id := range s.st.Apps {
		if !seen[id] && (only == nil || only[id]) {
			delete(s.st.Apps, id)
		}
	}
	for key := range s.st.Notified {
		if id, _, _ := strings.Cut(key, "|"); !seen[id] {
			delete(s.st.Notified, key)
		}
	}
	if only == nil {
		s.st.LastRunAt = time.Now().UTC()
	}
	s.st.save(s.cfg.StatePath)
}

func shortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	return d
}

// EventProperties builds the message bus properties of the image-update-available event.
func (n Notification) EventProperties() map[string]string {
	title := n.App.Title
	if title == "" {
		title = n.App.AppID
	}
	cur, latest := shortDigest(n.Svc.Current.Digest), shortDigest(n.Svc.Latest.Digest)
	if n.Svc.Kind == KindTag {
		cur, latest = n.Svc.Current.Tag, n.Svc.Latest.Tag
	}
	return map[string]string{
		"app:name":      n.App.AppID,
		"app:title":     title,
		"image:name":    n.Svc.Image,
		"image:current": cur,
		"image:latest":  latest,
		"image:kind":    n.Svc.Kind,
	}
}

func (s *Service) notify(ctx context.Context, n Notification) {
	logger.Info("image update available", zap.String("app", n.App.AppID), zap.String("image", n.Svc.Image), zap.String("kind", n.Svc.Kind))

	if s.publish != nil {
		s.publish(ctx, n.EventProperties())
	}
	s.hook.send(ctx, n)
}
