package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"go.uber.org/zap"
)

// ImageUpdates is the image update checker (nil until InitImageUpdates ran).
var ImageUpdates *imageupdate.Service

// InitImageUpdates builds the checker from the [app] config section and starts its scheduler.
func InitImageUpdates(ctx context.Context) {
	app := config.AppInfo

	ImageUpdates = imageupdate.New(imageupdate.Config{
		Enabled:       app.UpdateCheckEnabled,
		Interval:      imageupdate.ClampInterval(app.UpdateCheckInterval),
		StatePath:     app.UpdateStatePath,
		WebhookURL:    app.UpdateNotifyWebhook,
		WebhookFormat: app.UpdateNotifyFormat,
	}, dockerInventory, imageupdate.NewRegistry(), func(ctx context.Context, props map[string]string) {
		PublishEventWrapper(ctx, common.EventTypeAppImageUpdateAvailable, props)
	})

	ImageUpdates.Start(ctx)
}

// RecheckImageUpdates re-checks one app in the background (after it was installed, updated or removed).
func RecheckImageUpdates(appID string) {
	if ImageUpdates != nil {
		ImageUpdates.Trigger(appID)
	}
}

// dockerInventory lists every deployed app: compose apps (store, custom and uncontrolled ones) and standalone
// containers, the same set the app grid shows. For each image it records the RepoDigests of the image the app
// actually runs (its container's image), or of the local image by name when the app has no container.
func dockerInventory(ctx context.Context) ([]imageupdate.AppInput, error) {
	composeApps, err := MyService.Compose().List(ctx)
	if err != nil {
		return nil, err
	}

	cli, err := client.New(client.FromEnv, client.WithTimeout(30*time.Second))
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	repoDigests := func(ref string) ([]string, string) {
		info, err := cli.ImageInspect(ctx, ref)
		if err != nil {
			return nil, "image not present locally"
		}
		return info.RepoDigests, ""
	}

	var out []imageupdate.AppInput

	for name, app := range composeApps {
		in := imageupdate.AppInput{ID: name, Title: name}
		if xc, ok := app.Extensions[common.ComposeExtensionNameXCasaOS].(map[string]interface{}); ok {
			if id, ok := xc[common.ComposeExtensionPropertyNameStoreAppID].(string); ok && id != "" {
				in.StoreAppID = &id
			}
			in.Title = composeTitle(xc, name)
		}

		for _, serviceName := range app.serviceNames() {
			svc := app.Services[serviceName]
			if svc.Image == "" {
				continue
			}

			var best *container.Summary
			for i, c := range containers.Items {
				if c.Labels[api.ProjectLabel] != name || c.Labels[api.ServiceLabel] != svc.Name {
					continue
				}
				if best == nil || (c.State == "running" && best.State != "running") {
					best = &containers.Items[i]
				}
			}

			ref := svc.Image
			if best != nil {
				ref = best.ImageID
			}
			digests, note := repoDigests(ref)
			if best != nil && note != "" {
				if digests = imageupdate.DigestFromID(svc.Image, best.ImageID); len(digests) > 0 {
					note = ""
				} else {
					digests, note = repoDigests(svc.Image)
				}
			}
			in.Services = append(in.Services, imageupdate.ServiceInput{Service: svc.Name, Image: svc.Image, RepoDigests: digests, LocalNote: note})
		}

		if len(in.Services) > 0 {
			out = append(out, in)
		}
	}

	for _, c := range containers.Items {
		if c.Labels[api.ProjectLabel] != "" || len(c.Names) == 0 {
			continue
		}

		name := strings.TrimPrefix(c.Names[0], "/")
		result, err := cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		info := result.Container
		if err != nil || info.Config == nil || info.Config.Image == "" {
			continue
		}

		digests, note := repoDigests(c.ImageID)
		if note != "" {
			if d := imageupdate.DigestFromID(info.Config.Image, c.ImageID); len(d) > 0 {
				digests, note = d, ""
			}
		}
		title := name
		if c.Labels["casaos"] == "casaos" && c.Labels["name"] != "" {
			title = c.Labels["name"]
		}
		out = append(out, imageupdate.AppInput{
			ID: name, Title: title,
			Services: []imageupdate.ServiceInput{{Service: name, Image: info.Config.Image, RepoDigests: digests, LocalNote: note}},
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func composeTitle(xcasaos map[string]interface{}, fallback string) string {
	var titles map[string]interface{}
	switch t := xcasaos[common.ComposeExtensionPropertyNameTitle].(type) {
	case map[string]interface{}:
		titles = t
	case map[string]string:
		titles = map[string]interface{}{}
		for k, v := range t {
			titles[k] = v
		}
	}

	if s, ok := titles[common.DefaultLanguage].(string); ok && s != "" {
		return s
	}
	keys := make([]string, 0, len(titles))
	for k := range titles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := titles[k].(string); ok && s != "" {
			return s
		}
	}

	logger.Info("compose app has no title, using its name", zap.String("app", fallback))
	return fallback
}
