package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
	"go.uber.org/zap"
)

var ErrAlreadyUpdating = fmt.Errorf("compose app is already being updated")

type UpdatePlanKind int

const (
	UpdatePlanStore   UpdatePlanKind = iota // store app whose store tag is newer: write the store tag, pull, apply (compose file rewritten)
	UpdatePlanImages                        // custom app: pull Services and recreate what changed, compose file untouched
	UpdatePlanMessage                       // nothing to do: answer Message
)

type UpdatePlan struct {
	Kind     UpdatePlanKind
	Services []string
	Tags     map[string]string // UpdatePlanStore: service -> image to write
	Message  string
}

// TagPlan is what the store would change in a store app's images: only where its tag is STRICTLY newer than the tag
// the app has (same repository, same tag shape). Everything else, a tag the user set included, stays as it is.
type TagPlan struct {
	Apply map[string]string // service -> store image
	Notes []string          // services whose local tag is newer than the store's (kept)
}

// PlanStoreTags compares the images of the local services with the store's, per service name.
func PlanStoreTags(local, store types.Services) TagPlan {
	var plan TagPlan

	for _, name := range (&types.Project{Services: store}).ServiceNames() {
		st := store[name]
		if lo, ok := local[name]; ok {
			switch imageupdate.CompareImageTags(lo.Image, st.Image) {
			case imageupdate.TagStoreNewer:
				if plan.Apply == nil {
					plan.Apply = map[string]string{}
				}
				plan.Apply[lo.Name] = st.Image
			case imageupdate.TagLocalNewer:
				plan.Notes = append(plan.Notes, fmt.Sprintf("`%s` is newer than the store's `%s`: left as it is.", lo.Image, st.Image))
			}
		}
	}

	return plan
}

// IsStoreManaged tells whether the update must follow the app store flow: the app was installed from a store,
// is still controlled (its tags were not changed by the user) and the store still has it.
func IsStoreManaged(info *codegen.ComposeAppStoreInfo, storeFound bool) bool {
	if info == nil || info.StoreAppID == nil || *info.StoreAppID == "" || !storeFound {
		return false
	}
	return info.IsUncontrolled == nil || !*info.IsUncontrolled
}

// PlanUpdate decides what `PATCH /compose/{id}` does. tags is what the store would change (empty for custom apps),
// res is the image checker's result for the app (nil when it has none: checker off or not run yet), imageServices the
// services that have an `image:`.
//   - store tag strictly newer than the app's: store flow (tag written to the compose file, pull, apply). force does
//     not change that: no flag ever makes the store overwrite a tag that is not older.
//   - otherwise (custom apps, store apps with nothing newer in the store, tags the user bumped): digest-flagged
//     services are pulled and recreated; the compose file is never rewritten, so a newer VERSION tag (kind tag) only
//     produces an explanation. Without a result (or with force) all image services are pulled.
func PlanUpdate(tags TagPlan, res *imageupdate.AppResult, imageServices []string, force bool) UpdatePlan {
	if len(tags.Apply) > 0 {
		return UpdatePlan{Kind: UpdatePlanStore, Tags: tags.Apply}
	}

	var digest []string
	var newer []imageupdate.ServiceResult

	if res != nil {
		for _, s := range res.Services {
			switch s.Status {
			case imageupdate.StatusUpdateAvailable:
				digest = append(digest, s.Service)
			case imageupdate.StatusNewerTagAvailable:
				newer = append(newer, s)
			}
		}
	}

	tagNote := ""
	for _, s := range newer {
		tagNote += fmt.Sprintf(" A newer version tag exists for `%s` (`%s` -> `%s`): the update does not change pinned tags, edit the image tag in the compose file to use it.", s.Image, s.Current.Tag, s.Latest.Tag)
	}

	keptNote := "" // services the store would have downgraded
	for _, n := range tags.Notes {
		keptNote += " " + n
	}

	switch {
	case len(digest) > 0:
		return UpdatePlan{Kind: UpdatePlanImages, Services: digest, Message: tagNote + keptNote}
	case res == nil || force:
		return UpdatePlan{Kind: UpdatePlanImages, Services: imageServices}
	case len(newer) > 0:
		return UpdatePlan{Kind: UpdatePlanMessage, Message: strings.TrimSpace(tagNote + keptNote)}
	case keptNote != "":
		return UpdatePlan{Kind: UpdatePlanMessage, Message: "compose app is up to date." + keptNote}
	default:
		return UpdatePlan{Kind: UpdatePlanMessage, Message: "compose app is up to date"}
	}
}

// PlanUpdate gathers what PlanUpdate (the function) needs from the store and the image checker.
func (a *ComposeApp) PlanUpdate(force bool) UpdatePlan {
	info, _ := a.StoreInfo(false) // no x-casaos (plain compose app) -> nil info -> custom

	var storeApp *ComposeApp
	if info != nil && info.StoreAppID != nil && *info.StoreAppID != "" {
		storeApp, _ = MyService.AppStoreManagement().ComposeApp(*info.StoreAppID)
	}

	var tags TagPlan
	if IsStoreManaged(info, storeApp != nil) {
		tags = PlanStoreTags(a.Services, storeApp.Services)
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
	for _, name := range a.serviceNames() {
		if a.Services[name].Image != "" {
			imageServices = append(imageServices, name)
		}
	}

	return PlanUpdate(tags, res, imageServices, force)
}

// UpdateImages updates a custom app: pulls the images of the given services and runs the equivalent of
// `docker compose up -d`, which recreates only containers whose image (or config) changed. Volumes, ports,
// environment and the compose file are left as they are; if the new containers do not start, the previous ones return. Runs asynchronously, like Update.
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
		PublishEventWrapper(ctx, common.EventTypeAppUpdateBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeAppUpdateEnd, nil)

		defer MyService.AppStoreManagement().FinishUpgrade(a.Name)

		if err := a.pullAndRecreate(ctx, services); err != nil {
			PublishEventWrapper(ctx, common.EventTypeAppUpdateError, map[string]string{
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
	apiSvc, dockerClient, err := newAPIService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	// fails here, not half-way: nothing has been touched yet
	if err := a.prepare(); err != nil {
		return err
	}

	previous, err := recordPrevious(ctx, dockerClient, a.Name)
	if err != nil {
		return err
	}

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

			var streamErr error
			err := pullImage(ctx, app.Image, func(out io.ReadCloser) {
				streamErr = pullImageProgress(ctx, out, "UPDATE", len(services), i+1)
			})
			if err == nil {
				err = streamErr
			}
			if err != nil {
				go PublishEventWrapper(ctx, common.EventTypeImagePullError, map[string]string{
					common.PropertyTypeImageName.Name: app.Image,
					common.PropertyTypeMessage.Name:   err.Error(),
				})
				return err
			}
			return nil
		}(); err != nil {
			// nothing was recreated: the app keeps running; put back the names earlier pulls moved
			if imageErr := previous.restoreImages(ctx, dockerClient); imageErr != nil {
				logger.Error("failed to restore image names", zap.Error(imageErr), zap.String("name", a.Name))
			}
			return err
		}
	}

	go PublishEventWrapper(ctx, common.EventTypeContainerStartBegin, nil)

	defer PublishEventWrapper(ctx, common.EventTypeContainerStartEnd, nil)

	// Only the pulled services may be recreated: the others stay as they are even if their stored config hash
	// differs (an app started by another compose version would otherwise be recreated as a whole).
	create := api.CreateOptions{Services: services, Recreate: api.RecreateDiverged, RecreateDependencies: api.RecreateNever}
	if err := a.Up(ctx, apiSvc, create); err != nil {
		go PublishEventWrapper(ctx, common.EventTypeContainerStartError, map[string]string{
			common.PropertyTypeMessage.Name: err.Error(),
		})
		if kept := previous.ranAndKept(ctx, dockerClient, a.Name, err); kept != nil {
			return kept
		}
		return previous.restore(ctx, apiSvc, dockerClient, a, create, err)
	}

	return previous.keep(previous.watch(ctx, dockerClient, a.Name))
}
