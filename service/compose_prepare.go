package service

import (
	"context"
	"strings"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-Common/utils/file"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/compose-spec/compose-go/types"
	"github.com/docker/compose/v2/pkg/api"
	"go.uber.org/zap"
)

// prepare makes a loaded project ready for the daemon. Containers are only ever created through Up and Create below,
// which call it, so no path can skip it. It changes the copy in memory only: the compose file keeps what was written.
// Running it twice is harmless.
func (a *ComposeApp) prepare() error {
	removeRuntime(a)

	for i, app := range a.Services {
		// prepare source path for bind mounts if not exist (named, anonymous and tmpfs volumes have no host path)
		for _, volume := range app.Volumes {
			if _, ok := a.Volumes[volume.Source]; ok || volume.Type != types.VolumeTypeBind || volume.Source == "" {
				continue
			}

			if err := file.IsNotExistMkDir(volume.Source); err != nil {
				return err
			}
		}

		// drop devices this host does not have: store apps list devices of several boards
		var devices []string
		for _, deviceMap := range app.Devices {
			devicePath := strings.SplitN(deviceMap, ":", 2)[0]
			if file.CheckNotExist(devicePath) {
				logger.Info("device not found", zap.String("device", devicePath))
				continue
			}
			devices = append(devices, deviceMap)
		}
		a.Services[i].Devices = devices
	}

	// Global env vars belong to apps CasaOS manages; a plain compose project is left as it is.
	if _, managed := a.Extensions[common.ComposeExtensionNameXCasaOS]; managed {
		a.injectEnvVariableToComposeApp()
	}

	return nil
}

// Up is `docker compose up -d` on the prepared project. The zero CreateOptions means every service. Not --wait: that
// fails a one-shot service that exits 0. Callers that must know the app stayed up use previousApp.watch.
func (a *ComposeApp) Up(ctx context.Context, service api.Service, create api.CreateOptions) error {
	if err := a.prepare(); err != nil {
		return err
	}

	create.Inherit = true // a recreated container keeps its anonymous volumes, as with `docker compose up`

	return service.Up(ctx, (*codegen.ComposeApp)(a), api.UpOptions{
		Create: create,
		Start:  api.StartOptions{CascadeStop: true},
	})
}

// Create creates the containers of the prepared project without starting them.
func (a *ComposeApp) Create(ctx context.Context, options api.CreateOptions, service api.Service) error {
	if err := a.prepare(); err != nil {
		return err
	}

	return service.Create(ctx, (*codegen.ComposeApp)(a), options)
}
