package v2

import (
	"net/http"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"github.com/IceWhaleTech/CasaOS-Common/utils"
	"github.com/labstack/echo/v4"
)

// GetComposeUpdates returns the cached result of the last image update check. No registry traffic.
func (a *AppManagement) GetComposeUpdates(ctx echo.Context) error {
	var st imageupdate.Status
	if service.ImageUpdates != nil {
		st = service.ImageUpdates.Status()
	}

	return ctx.JSON(http.StatusOK, codegen.ComposeUpdatesOK{Message: utils.Ptr("ok"), Data: composeUpdatesFrom(st)})
}

// CheckComposeUpdates starts a background check (all apps, or one with {"app_id": "name"}) and returns at once.
func (a *AppManagement) CheckComposeUpdates(ctx echo.Context) error {
	var req codegen.ComposeUpdatesCheckRequest
	if ctx.Request().ContentLength != 0 {
		if err := ctx.Bind(&req); err != nil {
			message := err.Error()
			return ctx.JSON(http.StatusBadRequest, codegen.ResponseBadRequest{Message: &message})
		}
	}

	if service.ImageUpdates == nil || !service.ImageUpdates.Enabled() {
		return ctx.JSON(http.StatusAccepted, codegen.BaseResponse{Message: utils.Ptr("update check is disabled")})
	}

	appID := ""
	if req.AppId != nil {
		appID = *req.AppId
	}
	service.ImageUpdates.Trigger(appID)

	return ctx.JSON(http.StatusAccepted, codegen.BaseResponse{Message: utils.Ptr("check started")})
}

func composeUpdatesFrom(st imageupdate.Status) *codegen.ComposeUpdates {
	out := &codegen.ComposeUpdates{
		Enabled:         st.Enabled,
		Checking:        st.Checking,
		IntervalSeconds: int(st.Interval.Seconds()),
		LastRunAt:       st.LastRunAt,
		NextRunAt:       st.NextRunAt,
		Apps:            []codegen.ImageUpdateApp{},
	}

	for _, app := range st.Apps {
		item := codegen.ImageUpdateApp{
			AppId:           app.AppID,
			StoreAppId:      app.StoreAppID,
			UpdateAvailable: app.UpdateAvailable(),
			Services:        []codegen.ImageUpdateService{},
		}
		if item.UpdateAvailable {
			out.UpdateCount++
		}

		for _, s := range app.Services {
			item.Services = append(item.Services, codegen.ImageUpdateService{
				Service:   s.Service,
				Image:     s.Image,
				Kind:      s.Kind,
				Status:    s.Status,
				Current:   codegen.ImageUpdateTagDigest{Tag: s.Current.Tag, Digest: s.Current.Digest},
				Latest:    codegen.ImageUpdateTagDigest{Tag: s.Latest.Tag, Digest: s.Latest.Digest},
				Message:   s.Message,
				CheckedAt: s.CheckedAt,
			})
		}

		out.Apps = append(out.Apps, item)
	}

	return out
}
