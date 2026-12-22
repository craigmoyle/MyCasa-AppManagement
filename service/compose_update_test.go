package service_test

import (
	"strings"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"gotest.tools/v3/assert"
)

func svcRes(name, status string) imageupdate.ServiceResult {
	r := imageupdate.ServiceResult{Service: name, Image: "r/" + name + ":1.0", Status: status, Kind: imageupdate.KindDigest}
	if status == imageupdate.StatusNewerTagAvailable {
		r.Kind = imageupdate.KindTag
		r.Current.Tag = "1.0"
		r.Latest.Tag = "1.1"
	}
	return r
}

func TestPlanUpdate(t *testing.T) {
	all := []string{"web", "db"}

	res := func(s ...imageupdate.ServiceResult) *imageupdate.AppResult {
		return &imageupdate.AppResult{AppID: "app", Services: s}
	}

	tests := []struct {
		name     string
		isStore  bool
		res      *imageupdate.AppResult
		force    bool
		kind     service.UpdatePlanKind
		services []string
		msgHas   string
	}{
		{"store app keeps the store flow", true, res(svcRes("web", imageupdate.StatusUpdateAvailable)), false, service.UpdatePlanStore, nil, ""},
		{"store app without check result", true, nil, false, service.UpdatePlanStore, nil, ""},
		{"custom digest update pulls only flagged services", false, res(svcRes("web", imageupdate.StatusUpdateAvailable), svcRes("db", imageupdate.StatusUpToDate)), false, service.UpdatePlanImages, []string{"web"}, ""},
		{"custom without check result updates all", false, nil, false, service.UpdatePlanImages, all, ""},
		{"custom up to date: nothing to do", false, res(svcRes("web", imageupdate.StatusUpToDate), svcRes("db", imageupdate.StatusUnknown)), false, service.UpdatePlanMessage, nil, "up to date"},
		{"custom up to date + force updates all", false, res(svcRes("web", imageupdate.StatusUpToDate)), true, service.UpdatePlanImages, all, ""},
		{"custom tag-only: explain, do nothing", false, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpToDate)), false, service.UpdatePlanMessage, nil, "compose file"},
		{"custom tag + digest: digest services only", false, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpdateAvailable)), false, service.UpdatePlanImages, []string{"db"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := service.PlanUpdate(tt.isStore, tt.res, all, tt.force)
			assert.Equal(t, p.Kind, tt.kind)
			assert.DeepEqual(t, p.Services, tt.services)
			if tt.msgHas != "" {
				assert.Assert(t, contains(p.Message, tt.msgHas), p.Message)
			}
		})
	}

	// the tag-only message names the image and both tags
	p := service.PlanUpdate(false, res(svcRes("web", imageupdate.StatusNewerTagAvailable)), all, false)
	for _, s := range []string{"r/web:1.0", "1.0", "1.1"} {
		assert.Assert(t, contains(p.Message, s), p.Message)
	}

	// the digest update mentions the tag-only service it will not touch
	p = service.PlanUpdate(false, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpdateAvailable)), all, false)
	assert.Assert(t, contains(p.Message, "r/web:1.0"), p.Message)
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestIsStoreManaged(t *testing.T) {
	id := "Syncthing"
	empty := ""
	yes, no := true, false

	tests := []struct {
		name       string
		info       *codegen.ComposeAppStoreInfo
		storeFound bool
		want       bool
	}{
		{"store app", &codegen.ComposeAppStoreInfo{StoreAppID: &id}, true, true},
		{"no x-casaos (plain app)", nil, false, false},
		{"custom: no store id", &codegen.ComposeAppStoreInfo{StoreAppID: &empty}, false, false},
		{"custom: nil store id", &codegen.ComposeAppStoreInfo{}, true, false},
		{"gone from store", &codegen.ComposeAppStoreInfo{StoreAppID: &id}, false, false},
		{"uncontrolled", &codegen.ComposeAppStoreInfo{StoreAppID: &id, IsUncontrolled: &yes}, true, false},
		{"controlled explicit", &codegen.ComposeAppStoreInfo{StoreAppID: &id, IsUncontrolled: &no}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, service.IsStoreManaged(tt.info, tt.storeFound), tt.want)
		})
	}
}

func TestTryStartUpgrade(t *testing.T) {
	m := service.NewAppStoreManagement()
	assert.Assert(t, m.TryStartUpgrade("a"))
	assert.Assert(t, m.IsUpdating("a"))
	assert.Assert(t, !m.TryStartUpgrade("a"), "second update of the same app is rejected")
	assert.Assert(t, m.TryStartUpgrade("b"))
	m.FinishUpgrade("a")
	assert.Assert(t, !m.IsUpdating("a"))
	assert.Assert(t, m.TryStartUpgrade("a"))
}
