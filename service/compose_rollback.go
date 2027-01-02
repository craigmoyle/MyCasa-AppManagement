package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"
)

// previousApp is what an app ran before a change, so that a failed change can be undone.
type previousApp struct {
	images   map[string]string        // image name the containers were created from -> image ID they run
	services map[string]previousImage // the same, by service
	ids      map[string]bool          // the containers that existed
	running  bool
}

type previousImage struct{ name, id string }

// projectContainers selects every container of the project, one-off runs left out.
func projectContainers(project string) client.ContainerListOptions {
	return client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", api.ProjectLabel+"="+project, api.OneoffLabel+"=False"),
	}
}

// recordPrevious must run BEFORE any pull: a pull moves the image name to the new image.
func recordPrevious(ctx context.Context, docker client.APIClient, project string) (previousApp, error) {
	previous := previousApp{images: map[string]string{}, services: map[string]previousImage{}, ids: map[string]bool{}}

	containers, err := docker.ContainerList(ctx, projectContainers(project))
	if err != nil {
		return previous, fmt.Errorf("could not record the running version, nothing was changed: %w", err)
	}

	for _, c := range containers.Items {
		result, err := docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		info := result.Container
		if err != nil {
			return previous, fmt.Errorf("could not record the running version, nothing was changed: %w", err)
		}
		previous.images[info.Config.Image] = info.Image
		previous.services[c.Labels[api.ServiceLabel]] = previousImage{info.Config.Image, info.Image}
		previous.ids[c.ID] = true
		previous.running = previous.running || info.State.Running || info.State.Restarting
	}

	return previous, nil
}

// restoreImages points the image names back at the images the containers ran. The old image is still on the host,
// untagged, after a pull; a name by ID or digest cannot have moved.
func (p previousApp) restoreImages(ctx context.Context, docker client.APIClient) error {
	var errs []error
	for name, id := range p.images {
		if strings.HasPrefix(name, "sha256:") || strings.Contains(name, "@") {
			continue
		}
		if current, err := docker.ImageInspect(ctx, name); err == nil && current.ID == id {
			continue
		}
		if _, err := docker.ImageTag(ctx, client.ImageTagOptions{Source: id, Target: name}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// restore brings the previous containers back after cause, with old (the project as it was) and the same create options
// as the failed up. The returned error is cause plus what really happened to the app.
func (p previousApp) restore(ctx context.Context, service api.Compose, docker client.APIClient, old *ComposeApp, create api.CreateOptions, cause error) error {
	if len(p.images) == 0 {
		return fmt.Errorf("%w. The app did not start and there was no previous container to restore", cause)
	}

	imageErr := p.restoreImages(ctx, docker)

	var err error
	if p.running {
		if err = old.Up(ctx, service, create); err == nil {
			err = p.watch(ctx, docker, old.Name)
		}
	} else {
		// the failed up may have started other services of a stopped app
		create.Inherit = true
		err = errors.Join(service.Stop(ctx, old.Name, api.StopOptions{}), old.Create(ctx, create, service))
	}

	switch {
	case err != nil:
		return fmt.Errorf("%w. The previous version could NOT be restored: %v", cause, errors.Join(err, imageErr))
	case imageErr != nil:
		return fmt.Errorf("%w. The previous settings were restored but NOT the previous image (%v)", cause, imageErr)
	case !p.running:
		return fmt.Errorf("%w. The previous version was restored (stopped, as before)", cause)
	default:
		return fmt.Errorf("%w. The previous version was restored and is running", cause)
	}
}
