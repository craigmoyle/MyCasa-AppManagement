package service

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/docker"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/docker/compose/v2/pkg/api"
	"go.uber.org/zap"
)

var ErrAlreadyUpdating = fmt.Errorf("compose app is already being updated")

type UpdatePlanKind int

const (
	UpdatePlanStore   UpdatePlanKind = iota // store app: the existing flow (store images, compose file rewritten)
	UpdatePlanImages                        // custom app: pull Services and recreate what changed, compose file untouched
	UpdatePlanMessage                       // nothing to do: answer Message
)

type UpdatePlan struct {
	Kind     UpdatePlanKind
	Services []string
	Message  string
}

// IsStoreManaged tells whether the update must follow the app store flow: the app was installed from a store,
// is still controlled (its tags were not changed by the user) and the store still has it.
func IsStoreManaged(info *codegen.ComposeAppStoreInfo, storeFound bool) bool {
	if info == nil || info.StoreAppID == nil || *info.StoreAppID == "" || !storeFound {
		return false
	}
	return info.IsUncontrolled == nil || !*info.IsUncontrolled
}

// PlanUpdate decides what `PATCH /compose/{id}` does. res is the image checker's result for the app (nil when it
// has none: checker off or not run yet), imageServices the services that have an `image:`.
//   - store app: unchanged flow.
//   - custom app: digest-flagged services are pulled and recreated; the compose file is never rewritten, so a newer
//     VERSION tag (kind tag) only produces an explanation. Without a result (or with force) all image services are pulled.
func PlanUpdate(isStore bool, res *imageupdate.AppResult, imageServices []string, force bool) UpdatePlan {
	if isStore {
		return UpdatePlan{Kind: UpdatePlanStore}
	}

	var digest []string
	var tags []imageupdate.ServiceResult

	if res != nil {
		for _, s := range res.Services {
			switch s.Status {
			case imageupdate.StatusUpdateAvailable:
				digest = append(digest, s.Service)
			case imageupdate.StatusNewerTagAvailable:
				tags = append(tags, s)
			}
		}
	}

	tagNote := ""
	for _, s := range tags {
		tagNote += fmt.Sprintf(" A newer version tag exists for `%s` (`%s` -> `%s`): the update does not change pinned tags, edit the image tag in the compose file to use it.", s.Image, s.Current.Tag, s.Latest.Tag)
	}

	switch {
	case len(digest) > 0:
		return UpdatePlan{Kind: UpdatePlanImages, Services: digest, Message: tagNote}
	case res == nil || force:
		return UpdatePlan{Kind: UpdatePlanImages, Services: imageServices}
	case len(tags) > 0:
		return UpdatePlan{Kind: UpdatePlanMessage, Message: strings.TrimSpace(tagNote)}
	default:
		return UpdatePlan{Kind: UpdatePlanMessage, Message: "compose app is up to date"}
	}
}

// PlanUpdate gathers what PlanUpdate (the function) needs from the store and the image checker.
func (a *ComposeApp) PlanUpdate(force bool) UpdatePlan {
	info, _ := a.StoreInfo(false) // no x-casaos (plain compose app) -> nil info -> custom

	storeFound := false
	if info != nil && info.StoreAppID != nil && *info.StoreAppID != "" {
		storeApp, err := MyService.AppStoreManagement().ComposeApp(*info.StoreAppID)
		storeFound = err == nil && storeApp != nil
	}

	var res *imageupdate.AppResult
	if ImageUpdates != nil {
		for _, r := range ImageUpdates.Status().Apps {
			if r.AppID == a.Name {
				r := r
				res = &r
				break
			}
		}
	}

	var imageServices []string
	for _, s := range a.Services {
		if s.Image != "" {
			imageServices = append(imageServices, s.Name)
		}
	}

	return PlanUpdate(IsStoreManaged(info, storeFound), res, imageServices, force)
}

// UpdateImages updates a custom app: pulls the images of the given services and runs the equivalent of
// `docker compose up -d`, which recreates only containers whose image (or config) changed. Volumes, ports,
// environment and the compose file are left as they are. Runs asynchronously, like Update.
func (a *ComposeApp) UpdateImages(ctx context.Context, services []string) error {
	if !MyService.AppStoreManagement().TryStartUpgrade(a.Name) {
		return ErrAlreadyUpdating
	}

	eventProperties := common.PropertiesFromContext(ctx)
	eventProperties[common.PropertyTypeAppName.Name] = a.Name

	if err := a.UpdateEventPropertiesFromStoreInfo(eventProperties); err != nil {
		// plain compose apps have no x-casaos title: the UI shows the name
		if titles, err := json.Marshal(map[string]string{common.DefaultLanguage: a.Name}); err == nil {
			eventProperties[common.PropertyTypeAppTitle.Name] = string(titles)
		}
	}

	go func(ctx context.Context) {
		go PublishEventWrapper(ctx, common.EventTypeAppUpdateBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeAppUpdateEnd, nil)

		defer MyService.AppStoreManagement().FinishUpgrade(a.Name)

		if err := a.pullAndRecreate(ctx, services); err != nil {
			go PublishEventWrapper(ctx, common.EventTypeAppUpdateError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})

			logger.Error("failed to update custom compose app", zap.Error(err), zap.String("name", a.Name))
		} else {
			RecheckImageUpdates(a.Name)
		}
	}(ctx)

	return nil
}

func (a *ComposeApp) pullAndRecreate(ctx context.Context, services []string) error {
	apiSvc, dockerClient, err := apiService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	for i, name := range services {
		app := a.App(name)
		if app == nil || app.Image == "" {
			continue
		}

		if err := func() error {
			go PublishEventWrapper(ctx, common.EventTypeImagePullBegin, map[string]string{
				common.PropertyTypeImageName.Name: app.Image,
			})

			defer PublishEventWrapper(ctx, common.EventTypeImagePullEnd, map[string]string{
				common.PropertyTypeImageName.Name: app.Image,
			})

			if err := docker.PullImage(ctx, app.Image, func(out io.ReadCloser) {
				pullImageProgress(ctx, out, "UPDATE", len(services), i+1)
			}); err != nil {
				go PublishEventWrapper(ctx, common.EventTypeImagePullError, map[string]string{
					common.PropertyTypeImageName.Name: app.Image,
					common.PropertyTypeMessage.Name:   err.Error(),
				})
				return err
			}
			return nil
		}(); err != nil {
			return err // nothing was recreated: the app keeps running on its current image
		}
	}

	go PublishEventWrapper(ctx, common.EventTypeContainerStartBegin, nil)

	defer PublishEventWrapper(ctx, common.EventTypeContainerStartEnd, nil)

	// Global env vars were injected when CasaOS installed the app; a plain compose app never had them.
	if _, managed := a.Extensions[common.ComposeExtensionNameXCasaOS]; managed {
		a.injectEnvVariableToComposeApp()
	}

	// Only the pulled services may be recreated: the others stay as they are even if their stored config hash
	// differs (an app started by another compose version would otherwise be recreated as a whole).
	if err := apiSvc.Up(ctx, (*codegen.ComposeApp)(a), api.UpOptions{
		Create: api.CreateOptions{Services: services, Recreate: api.RecreateDiverged, RecreateDependencies: api.RecreateNever},
		Start:  api.StartOptions{CascadeStop: true, Wait: true},
	}); err != nil {
		go PublishEventWrapper(ctx, common.EventTypeContainerStartError, map[string]string{
			common.PropertyTypeMessage.Name: err.Error(),
		})
		return err
	}

	return nil
}
