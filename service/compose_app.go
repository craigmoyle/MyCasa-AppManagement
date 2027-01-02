package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	v1 "github.com/IceWhaleTech/CasaOS-AppManagement/service/v1"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/composefile"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/config"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/docker"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/utils/file"
	"github.com/IceWhaleTech/CasaOS-Common/external"
	"github.com/IceWhaleTech/CasaOS-Common/utils"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/IceWhaleTech/CasaOS-Common/utils/port"
	"github.com/IceWhaleTech/CasaOS-Common/utils/random"
	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"

	"github.com/docker/cli/cli/command"
	"github.com/docker/compose/v5/cmd/formatter"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/compose"
	"github.com/go-resty/resty/v2"
	"github.com/samber/lo"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"
)

type ComposeApp codegen.ComposeApp

// MarshalYAML keeps the layout of the compose file, see composefile.
func (a ComposeApp) MarshalYAML() (interface{}, error) {
	return composefile.Project(a).MarshalYAML()
}

func (a *ComposeApp) StoreInfo(includeApps bool) (*codegen.ComposeAppStoreInfo, error) {
	ex, ok := a.Extensions[common.ComposeExtensionNameXCasaOS]
	if !ok {
		return nil, ErrComposeExtensionNameXCasaOSNotFound
	}

	var storeInfo codegen.ComposeAppStoreInfo
	if err := loader.Transform(ex, &storeInfo); err != nil {
		logger.Error("Transform store info fail", zap.Error(err))
		return nil, err
	}

	// TODO refactor this with ComposeAppWithStoreInfo
	isUncontrolled, ok := a.Extensions[common.ComposeExtensionNameXCasaOS].(map[string]interface{})[common.ComposeExtensionPropertyNameIsUncontrolled].(bool)
	if ok {
		storeInfo.IsUncontrolled = &isUncontrolled
	}

	// locate main app
	if storeInfo.Main == nil || *storeInfo.Main == "" {
		// if main app is not specified, use the first app
		for _, app := range a.Apps() {
			storeInfo.Main = &app.Name
			break
		}
	}

	if storeInfo.Scheme == nil || *storeInfo.Scheme == "" {
		storeInfo.Scheme = lo.ToPtr(codegen.Http)
	}

	if includeApps {
		apps := map[string]codegen.AppStoreInfo{}

		for _, app := range a.Apps() {
			appStoreInfo, err := app.StoreInfo()
			if err != nil {
				if err == ErrComposeExtensionNameXCasaOSNotFound {
					logger.Info("App does not have x-casaos extension - skipping", zap.String("app", app.Name))
					continue
				}

				return nil, err
			}
			apps[app.Name] = appStoreInfo
		}

		storeInfo.Apps = &apps
	}

	return &storeInfo, nil
}

func (a *ComposeApp) AuthorType() codegen.StoreAppAuthorType {
	storeInfo, err := a.StoreInfo(false)
	if err != nil {
		return codegen.AuthorTypeUnknown
	}

	if strings.EqualFold(storeInfo.Author, storeInfo.Developer) {
		return codegen.AuthorTypeOfficial
	}
	if strings.EqualFold(storeInfo.Author, common.ComposeAppAuthorCasaOSTeam) {
		return codegen.AuthorTypeByCasaOS
	}

	return codegen.AuthorTypeCommunity
}

func (a *ComposeApp) SetStoreAppID(storeAppID string) (string, bool) {
	// set store_app_id (by convention is the same as app name at install time if it does not exist)
	extension, ok := a.Extensions[common.ComposeExtensionNameXCasaOS]
	if !ok {
		logger.Info("compose app does not have x-casaos extension - might not be a compose app for CasaOS", zap.String("app", a.Name))
		return "", false
	}

	composeAppStoreInfo, ok := extension.(map[string]interface{})
	if !ok {
		logger.Info("compose app does not have valid x-casaos extension - might not be a compose app for CasaOS", zap.String("app", a.Name))
		return "", false
	}

	value, ok := composeAppStoreInfo[common.ComposeExtensionPropertyNameStoreAppID]
	if ok {
		currentStoreAppID, ok := value.(string)
		if ok {
			logger.Info("compose app already has store_app_id", zap.String("app", a.Name), zap.String("storeAppID", currentStoreAppID))
			return currentStoreAppID, true
		}
	}

	composeAppStoreInfo[common.ComposeExtensionPropertyNameStoreAppID] = storeAppID
	return storeAppID, true
}

func (a *ComposeApp) SetTitle(title, lang string) {
	if a.Extensions == nil {
		a.Extensions = make(map[string]interface{})
	}

	extension, ok := a.Extensions[common.ComposeExtensionNameXCasaOS]
	if !ok {
		extension = map[string]interface{}{}
		a.Extensions[common.ComposeExtensionNameXCasaOS] = extension
	}

	composeAppStoreInfo, ok := extension.(map[string]interface{})
	if !ok {
		logger.Info("compose app does not have valid x-casaos extension - might not be a compose app for CasaOS", zap.String("app", a.Name))
		return
	}

	if _, ok := composeAppStoreInfo[common.ComposeExtensionPropertyNameTitle]; !ok {
		composeAppStoreInfo[common.ComposeExtensionPropertyNameTitle] = map[string]string{}
	}

	titleMap, ok := composeAppStoreInfo[common.ComposeExtensionPropertyNameTitle].(map[string]string)
	if !ok {
		logger.Info("compose app does not have valid title map in its x-casaos extension - might not be a compose app for CasaOS", zap.String("app", a.Name))
		return
	}

	if _, ok := titleMap[lang]; !ok {
		titleMap[lang] = title
	}
}

// Update is the store flow: tags (service -> store image, from PlanStoreTags) are written to the compose file, pulled
// and applied. Nothing else of the store's compose is copied, and a tag that is not older than the store's is never in tags.
func (a *ComposeApp) Update(ctx context.Context, tags map[string]string) error {
	if len(a.ComposeFiles) <= 0 {
		return ErrComposeFileNotFound
	}

	if len(a.ComposeFiles) > 1 {
		logger.Info("warning: multiple compose files found, only the first one will be used", zap.String("compose files", strings.Join(a.ComposeFiles, ",")))
	}

	storeInfo, err := a.StoreInfo(true)
	if err != nil {
		return err
	}

	if storeInfo == nil || storeInfo.StoreAppID == nil || *storeInfo.StoreAppID == "" {
		return ErrStoreInfoNotFound
	}

	storeComposeApp, err := MyService.AppStoreManagement().ComposeApp(*storeInfo.StoreAppID)
	if err != nil {
		return err
	}

	if storeComposeApp == nil {
		return ErrNotFoundInAppStore
	}

	localComposeAppServices := a.serviceNames()
	storeComposeAppServices := storeComposeApp.serviceNames()

	localAbsentOfStore, storeAbsentOfLocal := lo.Difference(localComposeAppServices, storeComposeAppServices)
	if len(localAbsentOfStore) > 0 {
		logger.Error("local compose app has container apps that are not present in store compose app, thus update is not possible", zap.Strings("absent", localAbsentOfStore))
		return ErrComposeAppNotMatch
	}

	if len(storeAbsentOfLocal) > 0 {
		logger.Error("store compose app has container apps that are not present in local compose app, thus update is not possible", zap.Strings("absent", storeAbsentOfLocal))
		return ErrComposeAppNotMatch
	}

	for name, image := range tags {
		service := a.Services[name] // present: the service lists were checked above
		service.Image = image
		a.Services[name] = service
	}

	newComposeYAML, err := GenerateYAMLFromComposeApp(*a)
	if err != nil {
		return err
	}

	// prepare for message bus events
	eventProperties := common.PropertiesFromContext(ctx)
	eventProperties[common.PropertyTypeAppName.Name] = a.Name

	if err := a.UpdateEventPropertiesFromStoreInfo(eventProperties); err != nil {
		logger.Info("failed to update event properties from store info", zap.Error(err), zap.String("name", a.Name))
	}

	if !MyService.AppStoreManagement().TryStartUpgrade(a.Name) {
		return ErrAlreadyUpdating
	}

	go func(ctx context.Context) {
		PublishEventWrapper(ctx, common.EventTypeAppUpdateBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeAppUpdateEnd, nil)

		defer MyService.AppStoreManagement().FinishUpgrade(a.Name)

		if err := a.PullAndApply(ctx, newComposeYAML, true); err != nil {
			PublishEventWrapper(ctx, common.EventTypeAppUpdateError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})

			logger.Error("failed to update compose app", zap.Error(err), zap.String("name", a.Name))
		} else {
			RecheckImageUpdates(a.Name) // the update flow finished: refresh the update status of this app
		}
	}(ctx)

	return nil
}

// serviceNames are the names of the services, sorted: the order they are pulled, logged and listed in.
func (a *ComposeApp) serviceNames() []string {
	return (*types.Project)(a).ServiceNames()
}

// TODO rename the function to service and add error return value
// App returns a copy of the service: change a.Services[name] to change the project.
func (a *ComposeApp) App(name string) *App {
	service, ok := a.Services[name]
	if !ok {
		return nil
	}

	return (*App)(&service)
}

// Apps returns copies of the services, like App.
func (a *ComposeApp) Apps() map[string]*App {
	apps := make(map[string]*App)

	for name := range a.Services {
		apps[name] = a.App(name)
	}

	return apps
}

func (a *ComposeApp) MainService() (*App, error) {
	storeInfo, err := a.StoreInfo(false)
	if err != nil {
		return nil, err
	}

	if storeInfo.Main == nil || *storeInfo.Main == "" {
		return nil, ErrMainServiceNotSpecified
	}

	return a.App(*storeInfo.Main), nil
}

func (a *ComposeApp) MainTag() (string, error) {
	mainService, err := a.MainService()
	if err != nil {
		return "", err
	}
	_, newTag := docker.ExtractImageAndTag(mainService.Image)

	return newTag, nil
}

func (a *ComposeApp) Containers(ctx context.Context) (map[string][]api.ContainerSummary, error) {
	service, dockerClient, err := apiService()
	if err != nil {
		return nil, err
	}
	defer dockerClient.Close()

	containers, err := service.Ps(ctx, a.Name, api.PsOptions{
		All: true,
	})
	if err != nil {
		return nil, err
	}

	// it is possible a `service` contains multiple containers.
	// See https://docs.docker.com/compose/compose-file/deploy/#replicas
	return lo.GroupBy(containers, func(container api.ContainerSummary) string {
		return container.Service
	}), nil
}

// Pull pulls the image of every service. A failed pull is returned when mustPull (an explicit update) or when there is no
// local image to run instead (locally built image, registry offline or rate limiting); otherwise it is only reported.
func (a *ComposeApp) Pull(ctx context.Context, mustPull bool) error {
	// pull
	serviceNum := len(a.Services)

	for i, name := range a.serviceNames() {
		app := a.Services[name]
		if app.Image == "" {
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
				streamErr = pullImageProgress(ctx, out, "INSTALL", serviceNum, i+1)
			})
			if err == nil {
				err = streamErr
			}
			if err != nil {
				go PublishEventWrapper(ctx, common.EventTypeImagePullError, map[string]string{
					common.PropertyTypeImageName.Name: app.Image,
					common.PropertyTypeMessage.Name:   err.Error(),
				})

				if mustPull || !imageExists(ctx, app.Image) {
					return fmt.Errorf("failed to pull image %s: %w", app.Image, err)
				}
				logger.Error("failed to pull image, using the local one", zap.Error(err), zap.String("image", app.Image))
			}

			return nil
		}(); err != nil {
			return err
		}
	}

	return nil
}

func (a *ComposeApp) injectEnvVariableToComposeApp() {
	for name, service := range a.Services {
		for k, v := range config.Global {
			if service.Environment == nil {
				service.Environment = types.MappingWithEquals{}
			}
			// if there is same name var declared in environment in compose yaml
			// we should not reassign a value to it.
			if service.Environment[k] == nil {
				service.Environment[k] = utils.Ptr(v)
			}
		}
		a.Services[name] = service
	}
}

// UpWithCheckRequire brings the whole project up and reports a failure as a container start error.
func (a *ComposeApp) UpWithCheckRequire(ctx context.Context, service api.Compose) error {
	if err := a.Up(ctx, service, api.CreateOptions{}); err != nil {
		logger.Error("failed to start compose app", zap.Error(err), zap.String("name", a.Name))
		go PublishEventWrapper(ctx, common.EventTypeContainerStartError, map[string]string{
			common.PropertyTypeMessage.Name: err.Error(),
		})
		return err
	}
	return nil
}

// PullAndApply writes the new compose file, pulls and brings the project up. On failure the previous file, images and
// containers come back.
func (a *ComposeApp) PullAndApply(ctx context.Context, newComposeYAML []byte, mustPull bool) (err error) {
	// backup current compose file
	currentComposeFile := a.ComposeFiles[0]

	backupComposeFile := currentComposeFile + "." + "bak"
	if err := file.CopySingleFile(currentComposeFile, backupComposeFile); err != nil {
		return err
	}

	// start compose app
	service, dockerClient, err := newAPIService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	previous, err := recordPrevious(ctx, dockerClient, a.Name)
	if err != nil {
		return err
	}

	success, upAttempted := false, false

	defer func() {
		if success {
			return
		}

		if copyErr := file.CopySingleFile(backupComposeFile, currentComposeFile); copyErr != nil {
			logger.Error("failed to restore original compose file", zap.Error(copyErr), zap.String("src", backupComposeFile), zap.String("dst", currentComposeFile))
			err = fmt.Errorf("%w. The previous compose file could NOT be restored: %v", err, copyErr)
			return
		}

		if !upAttempted { // the containers were not touched
			if imageErr := previous.restoreImages(ctx, dockerClient); imageErr != nil {
				logger.Error("failed to restore image names", zap.Error(imageErr), zap.String("name", a.Name))
			}
			return
		}

		// reload: Update() changes the images of `a` before applying, so `a` is no longer the old app
		oldComposeApp, loadErr := LoadComposeAppFromConfigFile(a.Name, currentComposeFile)
		if loadErr != nil {
			err = fmt.Errorf("%w. The previous version could NOT be restored: %v", err, loadErr)
			return
		}
		err = previous.restore(ctx, service, dockerClient, oldComposeApp, api.CreateOptions{}, err)
	}()

	// save new compose file
	if err := file.WriteToFullPath(newComposeYAML, currentComposeFile, 0o600); err != nil {
		return err
	}

	newComposeApp, err := LoadComposeAppFromConfigFile(a.Name, currentComposeFile)
	if err != nil {
		return err
	}

	if err := newComposeApp.Pull(ctx, mustPull); err != nil {
		return err
	}

	go PublishEventWrapper(ctx, common.EventTypeContainerStartBegin, nil)

	defer PublishEventWrapper(ctx, common.EventTypeContainerStartEnd, nil)

	upAttempted = true
	if err := newComposeApp.UpWithCheckRequire(ctx, service); err != nil {
		if kept := previous.ranAndKept(ctx, dockerClient, a.Name, err); kept != nil {
			success = true // the new version ran: its compose file and containers stay
			return kept
		}
		return err
	}

	success = true // from here nothing is undone, see watch

	return previous.keep(previous.watch(ctx, dockerClient, a.Name))
}

func (a *ComposeApp) PullAndInstall(ctx context.Context) error {
	service, dockerClient, err := apiService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	// pull
	if err := a.Pull(ctx, false); err != nil {
		return err
	}

	// create
	if err := func() error {
		go PublishEventWrapper(ctx, common.EventTypeContainerCreateBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeContainerCreateEnd, nil)

		if err := a.Create(ctx, api.CreateOptions{}, service); err != nil {
			go PublishEventWrapper(ctx, common.EventTypeContainerCreateError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})
			return err
		}

		return nil
	}(); err != nil {
		return err
	}

	go PublishEventWrapper(ctx, common.EventTypeContainerStartBegin, nil)

	defer PublishEventWrapper(ctx, common.EventTypeContainerStartEnd, nil)

	if err := service.Start(ctx, a.Name, api.StartOptions{
		Wait: true,
	}); err != nil {
		go PublishEventWrapper(ctx, common.EventTypeContainerStartError, map[string]string{
			common.PropertyTypeMessage.Name: err.Error(),
		})
		return err
	}

	return nil
}

func (a *ComposeApp) Uninstall(ctx context.Context, deleteConfigFolder bool) error {
	service, dockerClient, err := apiService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	// stop
	if err := func() error {
		go PublishEventWrapper(ctx, common.EventTypeContainerStopBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeContainerStopEnd, nil)

		if err := service.Stop(ctx, a.Name, api.StopOptions{}); err != nil {
			go PublishEventWrapper(ctx, common.EventTypeContainerStopError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})

			return err
		}

		return nil
	}(); err != nil {
		return err
	}

	// remove
	go PublishEventWrapper(ctx, common.EventTypeContainerRemoveBegin, nil)

	defer PublishEventWrapper(ctx, common.EventTypeContainerRemoveEnd, nil)

	if err := service.Down(ctx, a.Name, api.DownOptions{
		RemoveOrphans: true,
		Images:        api.ImagePruneAll,
		Volumes:       deleteConfigFolder, // named volumes are the app's data too
	}); err != nil {
		go PublishEventWrapper(ctx, common.EventTypeImageRemoveError, map[string]string{
			common.PropertyTypeMessage.Name: err.Error(),
		})

		return err
	}

	if isInside(a.WorkingDir, config.AppInfo.AppsPath) {
		if err := file.RMDir(a.WorkingDir); err != nil {
			go PublishEventWrapper(ctx, common.EventTypeImageRemoveError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})
		}
	}

	if !deleteConfigFolder {
		return nil
	}

	if path := a.configFolder(); path != "" {
		if err := file.RMDir(path); err != nil {
			logger.Error("failed to remove compose app config folder", zap.Error(err), zap.String("path", path))

			go PublishEventWrapper(ctx, common.EventTypeImageRemoveError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})
		}
	}

	return nil
}

// appDataRoot is where apps keep their settings. Uninstalling deletes no bind folder outside it.
const appDataRoot = "/DATA/AppData"

// configFolder is the folder an uninstall may delete: <appDataRoot>/<app name>, if the app mounts something in it.
func (a *ComposeApp) configFolder() string {
	if a.Name == "" {
		return ""
	}

	own := filepath.Join(appDataRoot, a.Name)
	for _, app := range a.Services {
		for _, volume := range app.Volumes {
			source := filepath.Clean(volume.Source)
			if volume.Type == types.VolumeTypeBind && (source == own || isInside(source, own)) {
				return own
			}
		}
	}

	return ""
}

// isInside reports whether path is strictly below dir.
func isInside(path, dir string) bool {
	relative, err := filepath.Rel(dir, filepath.Clean(path))
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, "../")
}

func (a *ComposeApp) Apply(ctx context.Context, newComposeYAML []byte) error {
	// compare new ComposeApp with current ComposeApp
	if getNameFrom(newComposeYAML) != a.Name {
		return ErrComposeAppNotMatch
	}

	newComposeApp, err := NewComposeAppFromYAML(newComposeYAML, true, true)
	if err != nil {
		return err
	}

	if len(a.ComposeFiles) <= 0 {
		return ErrComposeFileNotFound
	}

	if len(a.ComposeFiles) > 1 {
		logger.Info("warning: multiple compose files found, only the first one will be used", zap.String("compose files", strings.Join(a.ComposeFiles, ",")))
	}

	// prepare for message bus events
	eventProperties := common.PropertiesFromContext(ctx)
	eventProperties[common.PropertyTypeAppName.Name] = a.Name

	// prepare for message bus events
	if err := newComposeApp.UpdateEventPropertiesFromStoreInfo(eventProperties); err != nil {
		logger.Info("failed to update event properties from store info", zap.Error(err), zap.String("name", a.Name))
	}

	go func(ctx context.Context) {
		PublishEventWrapper(ctx, common.EventTypeAppApplyChangesBegin, nil)

		defer PublishEventWrapper(ctx, common.EventTypeAppApplyChangesEnd, nil)

		if err := a.PullAndApply(ctx, newComposeYAML, false); err != nil {
			PublishEventWrapper(ctx, common.EventTypeAppApplyChangesError, map[string]string{
				common.PropertyTypeMessage.Name: err.Error(),
			})

			logger.Error("failed to apply changes to compose app", zap.Error(err), zap.String("name", a.Name))
		} else {
			RecheckImageUpdates(a.Name) // the image may have changed
		}
	}(ctx)

	return nil
}

func (a *ComposeApp) SetStatus(ctx context.Context, status codegen.RequestComposeAppStatus) error {
	service, dockerClient, err := apiService()
	if err != nil {
		return err
	}
	defer dockerClient.Close()

	eventProperties := common.PropertiesFromContext(ctx)
	eventProperties[common.PropertyTypeAppName.Name] = a.Name

	switch status {
	case codegen.RequestComposeAppStatusStart:
		go func(ctx context.Context) {
			go PublishEventWrapper(ctx, common.EventTypeAppStartBegin, nil)

			defer PublishEventWrapper(ctx, common.EventTypeAppStartEnd, nil)

			// to make sure the container is stopped
			// timeout is 20s
			for index := 0; index < 10; index++ {
				containerSummarys, err := service.Ps(ctx, a.Name, api.PsOptions{
					All: true,
				})
				if err != nil {
					logger.Error("failed to get compose app info", zap.Error(err), zap.String("name", a.Name))
				}
				isContainerExited := true
				for _, containerSummary := range containerSummarys {
					// to make sure every service of the container is stopped
					// I think "exited" can be replace by constant value.
					isContainerExited = isContainerExited && (containerSummary.State == "exited")
				}
				if isContainerExited {
					break
				}
				time.Sleep(2 * time.Second)
			}

			err := a.makeTempSources()
			if err == nil {
				err = service.Start(ctx, a.Name, api.StartOptions{Wait: true})
			}
			if err != nil {
				go PublishEventWrapper(ctx, common.EventTypeAppStartError, map[string]string{
					common.PropertyTypeMessage.Name: err.Error(),
				})

				logger.Error("failed to start compose app", zap.Error(err), zap.String("name", a.Name))
			}
		}(ctx)
	case codegen.RequestComposeAppStatusStop:
		go func(ctx context.Context) {
			go PublishEventWrapper(ctx, common.EventTypeAppStopBegin, nil)

			defer PublishEventWrapper(ctx, common.EventTypeAppStopEnd, nil)

			if err := service.Stop(ctx, a.Name, api.StopOptions{}); err != nil {
				go PublishEventWrapper(ctx, common.EventTypeAppStopError, map[string]string{
					common.PropertyTypeMessage.Name: err.Error(),
				})

				logger.Error("failed to stop compose app", zap.Error(err), zap.String("name", a.Name))
			}
		}(ctx)
	case codegen.RequestComposeAppStatusRestart:
		go func(ctx context.Context) {
			go PublishEventWrapper(ctx, common.EventTypeAppRestartBegin, nil)

			defer PublishEventWrapper(ctx, common.EventTypeAppRestartEnd, nil)

			err := a.makeTempSources()
			if err == nil {
				err = service.Restart(ctx, a.Name, api.RestartOptions{})
			}
			if err != nil {
				go PublishEventWrapper(ctx, common.EventTypeAppRestartError, map[string]string{
					common.PropertyTypeMessage.Name: err.Error(),
				})

				logger.Error("failed to restart compose app", zap.Error(err), zap.String("name", a.Name))
			}
		}(ctx)
	default:
		return ErrInvalidComposeAppStatus
	}

	return nil
}

func (a *ComposeApp) Logs(ctx context.Context, lines int) ([]byte, error) {
	service, dockerClient, err := apiService()
	if err != nil {
		return nil, err
	}
	defer dockerClient.Close()

	var buf bytes.Buffer

	consumer := formatter.NewLogConsumer(ctx, &buf, &buf, false, true, false)

	if err := service.Logs(ctx, a.Name, consumer, api.LogOptions{
		Project:  (*types.Project)(a),
		Services: a.serviceNames(),
		Follow:   false,
		Tail:     lo.If(lines < 0, "all").Else(strconv.Itoa(lines)),
	}); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func (a *ComposeApp) GetPortsInUse() (*codegen.ComposeAppValidationErrorsPortsInUse, error) {
	tcpPorts, udpPorts, err := port.ListPortsInUse()
	if err != nil {
		return nil, err
	}

	allPortsInUse := lo.Union(tcpPorts, udpPorts)

	tcpPortInUse := []string{}
	udpPortInUse := []string{}

	for _, name := range a.serviceNames() {
		s := a.Services[name]
		for _, p := range s.Ports {
			if lo.ContainsBy(allPortsInUse, func(portInUse int) bool { return strconv.Itoa(portInUse) == p.Published }) {
				switch strings.ToLower(p.Protocol) {
				case "tcp":
					tcpPortInUse = append(tcpPortInUse, p.Published)
				case "udp":
					udpPortInUse = append(udpPortInUse, p.Published)
				}
			}
		}
	}

	if len(tcpPortInUse) == 0 && len(udpPortInUse) == 0 {
		return nil, nil
	}

	portsInUse := struct {
		TCP *codegen.PortList "json:\"TCP,omitempty\""
		UDP *codegen.PortList "json:\"UDP,omitempty\""
	}{TCP: &tcpPortInUse, UDP: &udpPortInUse}

	return &codegen.ComposeAppValidationErrorsPortsInUse{PortsInUse: &portsInUse}, nil
}

// Try to update AppIcon and AppTitle in given event properties from store info
func (a *ComposeApp) UpdateEventPropertiesFromStoreInfo(eventProperties map[string]string) error {
	if eventProperties == nil {
		return fmt.Errorf("event properties is nil")
	}

	storeInfo, err := a.StoreInfo(false)
	if err != nil {
		return err
	}

	eventProperties[common.PropertyTypeAppIcon.Name] = storeInfo.Icon

	if storeInfo.Title == nil {
		return fmt.Errorf("compose app title not found in store info")
	}

	titles, err := json.Marshal(storeInfo.Title)
	if err != nil {
		return err
	}

	eventProperties[common.PropertyTypeAppTitle.Name] = string(titles)

	return nil
}

func (a *ComposeApp) HealthCheck() (bool, error) {
	storeInfo, err := a.StoreInfo(false)
	if err != nil {
		return false, err
	}

	scheme := "http"
	if storeInfo.Scheme != nil && *storeInfo.Scheme != "" {
		scheme = string(*storeInfo.Scheme)
	}

	hostname := common.Localhost
	if storeInfo.Hostname != nil && *storeInfo.Hostname != "" {
		hostname = *storeInfo.Hostname
	}

	url := fmt.Sprintf(
		"%s://%s:%s/%s",
		scheme,
		hostname,
		storeInfo.PortMap,
		strings.TrimLeft(storeInfo.Index, "/"),
	)

	logger.Info("checking compose app health at the specified web port...", zap.String("name", a.Name), zap.Any("url", url))

	client := resty.New()
	client.SetTimeout(30 * time.Second)
	client.SetHeader("Accept", "text/html")
	// ignore ssl error
	client.SetTLSClientConfig(&tls.Config{InsecureSkipVerify: true})
	response, err := client.R().Get(url)
	if err != nil {
		logger.Error("failed to check container health", zap.Error(err), zap.String("name", a.Name))
		return false, err
	}
	if response.StatusCode() == http.StatusOK || response.StatusCode() == http.StatusUnauthorized {
		return true, nil
	}

	logger.Error("compose app health check failed at the specified web port", zap.Any("name", a.Name), zap.Any("url", url), zap.String("status", fmt.Sprint(response.StatusCode())))
	return false, nil
}

// LoadComposeAppFromConfigFile loads an installed app as `docker compose` does, with the labels (project, service,
// working dir, compose files) by which the containers are found again.
func LoadComposeAppFromConfigFile(appID string, configFile string) (*ComposeApp, error) {
	dir := filepath.Dir(configFile)

	env := []string{fmt.Sprintf("%s=%s", "AppID", appID)}
	for k, v := range baseInterpolationMap() {
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}

	// not initialized: loading a project never talks to the daemon
	dockerCli, err := command.NewDockerCli()
	if err != nil {
		return nil, err
	}
	service, err := compose.NewComposeService(dockerCli)
	if err != nil {
		return nil, err
	}

	load := func(more ...cli.ProjectOptionsFn) (*types.Project, error) {
		return service.LoadProject(context.Background(), api.ProjectLoadOptions{
			ProjectName: appID,
			WorkingDir:  dir,
			ProjectOptionsFns: append([]cli.ProjectOptionsFn{
				cli.WithWorkingDirectory(dir), // this has to be the first option, otherwise it will assume the dir where this program is running is the working directory.

				cli.WithOsEnv,
				cli.WithDotEnv,
				cli.WithEnv(env),
				cli.WithConfigFileEnv,
				cli.WithDefaultConfigPath,
				cli.WithEnvFiles(),
				cli.WithName(appID),
			}, more...),
		})
	}

	project, err := load()
	if isLimitConflict(err) {
		if project, err = load(cli.WithConsistency(false)); err == nil {
			applyDeployLimits(project)
		}
	}
	if err != nil {
		return nil, err
	}

	for _, file := range project.ComposeFiles {
		if content, err := os.ReadFile(file); err == nil {
			keepAsWritten(content, project, true)
		}
	}

	return (*ComposeApp)(project), nil
}

// replaced in tests: no Docker daemon there
var (
	newAPIService = apiService
	pullImage     = docker.PullImage
	imageExists   = docker.ImageExists
)

var gpuCache *([]external.GPUInfo) = nil

func removeRuntime(a *ComposeApp) {
	if config.RemoveRuntimeIfNoNvidiaGPUFlag {

		// if gpuCache is nil, it means it is first time fetching gpu info
		if gpuCache == nil {
			value, err := external.GPUInfoList()
			if err != nil {
				gpuCache = &([]external.GPUInfo{})
			} else {
				gpuCache = &value
			}

			// without nvidia-smi 	// no gpu or first time fetching gpu info failed
		}
		if len(*gpuCache) == 0 {
			for name, service := range a.Services {
				service.Runtime = ""
				a.Services[name] = service
			}
		}
	}
}

func NewComposeAppFromYAML(yaml []byte, skipInterpolation, skipValidation bool, options ...func(*loader.Options)) (*ComposeApp, error) {
	tmpWorkingDir, err := os.MkdirTemp("", "casaos-compose-app-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpWorkingDir)

	// the WEBUI_PORT interpolate will tiger twice. In `pulished` and `port-map`.
	// So we need to promise multiple WEBUI_PORT interpolate is a same value.
	port, _ := port.GetAvailablePort("tcp")

	// a name for a file that has none, picked once: loading may happen twice
	fallbackName := ""
	if getNameFrom(yaml) == "" {
		logger.Info("compose app name is not specified, getting a name from one of our contributors :)")
		fallbackName = random.Name(nil)
		logger.Info("compose app name is given", zap.String("name", fallbackName))
	}

	load := func(skipConsistency bool) (*types.Project, error) {
		return loader.LoadWithContext(
			context.Background(),
			types.ConfigDetails{
				ConfigFiles: []types.ConfigFile{
					{
						Content: []byte(yaml),
					},
				},
				Environment: map[string]string{},

				// need to set a working dir because loader/normalize.go from github.com/compose-spec/compose-go makes
				// wrong assumption that the working dir is the same as the dir where this program is launched.
				WorkingDir: tmpWorkingDir,
			},
			append([]func(*loader.Options){func(o *loader.Options) {
				o.SkipInterpolation = skipInterpolation
				o.SkipValidation = skipValidation
				o.SkipConsistencyCheck = skipConsistency

				o.Interpolate.LookupValue = func(key string) (string, bool) {
					switch key {
					case "WEBUI_PORT":
						fmt.Printf("WEBUI_PORT is not specified, using %d\n", port)
						return strconv.Itoa(port), true
					}

					for k := range baseInterpolationMap() {
						if k == key {
							// example:  TZ => $TZ
							// we didn't want to interpolate base interpolation value.
							// they should be interpolated in LoadComposeAppFromConfig
							return fmt.Sprintf("$%s", k), true
						}
					}
					// the function may can to replace the above code.
					value, ok := os.LookupEnv(key)
					if ok {
						return value, true
					} else {
						return fmt.Sprintf("$%s", key), true
					}
				}

				if fallbackName != "" {
					o.SetProjectName(fallbackName, false)
				}
			}}, options...)...,
		)
	}

	project, err := load(false)
	if isLimitConflict(err) {
		if project, err = load(true); err == nil {
			applyDeployLimits(project)
		}
	}
	if err != nil {
		return nil, err
	}

	keepAsWritten(yaml, project, !skipInterpolation)

	composeApp := (*ComposeApp)(project)

	if composeApp.Extensions == nil {
		composeApp.Extensions = map[string]interface{}{}
	}

	storeInfo, err := composeApp.StoreInfo(false)

	if err != nil || storeInfo == nil || storeInfo.Title == nil {
		logger.Info("compose app does not have store info with title set, re-using app name as title", zap.String("app", composeApp.Name))
		composeApp.SetTitle(composeApp.Name, common.DefaultLanguage)
	}

	removeRuntime(composeApp)

	// pass icon information to v1 label for backward compatibility, because we are
	// still using `func getContainerStats()` from `container.go` to get container stats
	// (we are being lazy to upgrade that v1 API to v2 - please help if you can :D)
	if err == nil && storeInfo != nil && storeInfo.Icon != "" {
		for name, service := range composeApp.Services {
			if service.Labels == nil {
				service.Labels = map[string]string{}
			}
			service.Labels[v1.V1LabelIcon] = storeInfo.Icon
			composeApp.Services[name] = service
		}
	}

	return composeApp, nil
}

func getNameFrom(composeYAML []byte) string {
	var baseStructure struct {
		Name string `yaml:"name"`
	}

	if err := yaml.Unmarshal(composeYAML, &baseStructure); err != nil {
		return ""
	}

	return baseStructure.Name
}

func (a *ComposeApp) SetUncontrolled(uncontrolled bool) error {
	xCasaos := a.Extensions[common.ComposeExtensionNameXCasaOS]
	xCasaosMap, ok := xCasaos.(map[string]interface{})

	// set to controlled app
	if !ok {
		logger.Error("failed to get map compose app extensions", zap.String("composeAppID", a.Name))
		return ErrComposeExtensionNameXCasaOSNotFound
	} else {
		xCasaosMap[common.ComposeExtensionPropertyNameIsUncontrolled] = uncontrolled
		a.Extensions[common.ComposeExtensionNameXCasaOS] = xCasaosMap
	}

	return nil
}
