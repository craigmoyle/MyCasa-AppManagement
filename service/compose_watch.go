package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/docker/compose/v2/pkg/api"
	dockerTypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
)

// "Started" is not "works": a new container is watched for watchWindow before a change counts as done. A crash loop with
// a period under the window always ends either restarting or with a run younger than watchSettle (half the window),
// while one early restart (a database that was not ready) is followed by a settled run. A healthcheck still 'starting'
// extends the watch to watchStartingMax and is never a failure by itself.
var (
	watchWindow      = 60 * time.Second
	watchSettle      = 30 * time.Second
	watchStartingMax = 5 * time.Minute
	watchTick        = 2 * time.Second
)

// appFailure is a container of this change that does not stay up.
type appFailure struct {
	service, image string // image: the ID the failed container runs
	detail         string
}

func (e *appFailure) Error() string { return e.detail }

// newContainers are the containers of the project that did not exist before the change.
func (p previousApp) newContainers(ctx context.Context, docker client.APIClient, project string) ([]dockerTypes.ContainerJSON, []string, error) {
	list, err := docker.ContainerList(ctx, dockerTypes.ContainerListOptions{
		All: true,
		Filters: filters.NewArgs(
			filters.Arg("label", api.ProjectLabel+"="+project),
			filters.Arg("label", api.OneoffLabel+"=False"),
		),
	})
	if err != nil {
		return nil, nil, err
	}

	var containers []dockerTypes.ContainerJSON
	var services []string
	for _, c := range list {
		if p.ids[c.ID] {
			continue
		}
		info, err := docker.ContainerInspect(ctx, c.ID)
		if errdefs.IsNotFound(err) {
			continue // removed meanwhile
		}
		if err != nil {
			return nil, nil, err
		}
		containers = append(containers, info)
		services = append(services, c.Labels[api.ServiceLabel])
	}
	return containers, services, nil
}

// health is the healthcheck status of a container that is up. Docker marks every stopped one 'unhealthy'.
func health(state *dockerTypes.ContainerState) string {
	if state.Health == nil || !state.Running || state.Restarting {
		return ""
	}
	return state.Health.Status
}

// failure judges one container. final: the window is over, so restarts count too.
func failure(c dockerTypes.ContainerJSON, final bool) bool {
	state := c.State
	switch {
	case (state.Status == "exited" || state.Status == "dead") && state.ExitCode != 0:
		return true
	case health(state) == dockerTypes.Unhealthy:
		return true
	case !final:
		return false
	case state.Restarting:
		return true
	default:
		started, ok := startedAt(state)
		return c.RestartCount > 0 && ok && time.Since(started) < watchSettle
	}
}

func startedAt(state *dockerTypes.ContainerState) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, state.StartedAt)
	return t, err == nil && !t.IsZero()
}

// watch returns an *appFailure if a container this change created does not stay up.
func (p previousApp) watch(ctx context.Context, docker client.APIClient, project string) error {
	start := time.Now()
	exitCodes := map[string]int{} // a restarted container that runs again no longer says why it stopped

	for {
		containers, services, err := p.newContainers(ctx, docker, project)
		elapsed := time.Since(start)

		pending := false
		for _, c := range containers {
			if c.State.Restarting || c.State.Status == "exited" {
				exitCodes[c.ID] = c.State.ExitCode
			}
			pending = pending || (c.RestartCount == 0 && health(c.State) == dockerTypes.Starting)
		}
		final := elapsed >= watchWindow && (!pending || elapsed >= watchStartingMax)

		for i, c := range containers {
			if failure(c, final) {
				return describeFailure(ctx, docker, services[i], c, exitCodes)
			}
		}

		switch {
		case err != nil && elapsed >= watchWindow:
			return fmt.Errorf("could not check that the app stayed up: %w", err)
		case err == nil && (final || len(containers) == 0):
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(watchTick):
		}
	}
}

// ranAndKept says whether a failed `up` must NOT be undone: a container of this change has run, so it may have changed
// the app's data. Containers that never started return nil.
func (p previousApp) ranAndKept(ctx context.Context, docker client.APIClient, project string, cause error) error {
	containers, services, err := p.newContainers(ctx, docker, project)
	if err != nil {
		return nil
	}

	for i, c := range containers {
		if _, ran := startedAt(c.State); !ran {
			continue
		}
		previous, existed := p.services[services[i]]
		if failure(c, false) || c.State.Restarting || c.RestartCount > 0 {
			return p.keep(fmt.Errorf("%w. %w", cause, describeFailure(ctx, docker, services[i], c, nil)))
		}
		if existed && previous.id != c.Image {
			return p.keep(fmt.Errorf("%w. %w", cause, &appFailure{services[i], c.Image, fmt.Sprintf("service `%s` already ran on its new image", services[i])}))
		}
	}
	return nil
}

// keep adds to a failure what was done about it: nothing, on purpose.
func (p previousApp) keep(err error) error {
	var f *appFailure
	if !errors.As(err, &f) {
		return err
	}

	previous, existed := p.services[f.service]
	note := "There was no previous version"
	switch {
	case existed && previous.id == f.image:
		note = fmt.Sprintf("The image did not change: %s (%s)", previous.name, shortID(previous.id))
	case existed:
		note = fmt.Sprintf("Previous image: %s (%s)", previous.name, shortID(previous.id))
	}
	return fmt.Errorf("%w. It was NOT rolled back: the new version has already run and may have changed the app's data. %s", err, note)
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

func describeFailure(ctx context.Context, docker client.APIClient, service string, c dockerTypes.ContainerJSON, exitCodes map[string]int) *appFailure {
	var what []string
	code, seen := exitCodes[c.ID]
	switch {
	case c.State.Status == "exited" || c.State.Status == "dead" || c.State.Restarting:
		what = append(what, fmt.Sprintf("exit code %d", c.State.ExitCode))
	case health(c.State) == dockerTypes.Unhealthy:
		what = append(what, "unhealthy")
	case seen:
		what = append(what, fmt.Sprintf("exit code %d", code))
	}
	if c.RestartCount > 0 {
		what = append(what, fmt.Sprintf("restarted %d times", c.RestartCount))
	}

	detail := fmt.Sprintf("service `%s` did not stay up: %s", service, strings.Join(what, ", "))
	if tail := logTail(ctx, docker, c); tail != "" {
		detail += ". Last log: " + tail
	}
	return &appFailure{service: service, image: c.Image, detail: detail}
}

func logTail(ctx context.Context, docker client.APIClient, c dockerTypes.ContainerJSON) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	body, err := docker.ContainerLogs(ctx, c.ID, dockerTypes.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: "3"})
	if err != nil {
		return ""
	}
	defer body.Close()

	var out bytes.Buffer
	reader := io.LimitReader(body, 64<<10)
	if c.Config != nil && c.Config.Tty {
		_, err = io.Copy(&out, reader)
	} else {
		_, err = stdcopy.StdCopy(&out, &out, reader)
	}
	if err != nil && out.Len() == 0 {
		return ""
	}
	return cleanLogTail(out.String())
}

var (
	ansiCodes  = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	logSecrets = regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api_?key|authorization)[\w-]*["']?\s*[=:]\s*["']?(?:(?:bearer|basic)\s+)?)[^\s"',;&]+`)
	urlSecrets = regexp.MustCompile(`(://)[^/\s@]+@`)
)

// cleanLogTail makes log lines fit a notification: the last three, short, without the obvious secrets.
func cleanLogTail(s string) string {
	s = ansiCodes.ReplaceAllString(s, "")
	s = urlSecrets.ReplaceAllString(logSecrets.ReplaceAllString(s, "${1}***"), "${1}***@")

	var lines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, line))
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > 120 {
			line = string(runes[:120]) + "…"
		}
		lines = append(lines, line)
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.Join(lines, " | ")
}
