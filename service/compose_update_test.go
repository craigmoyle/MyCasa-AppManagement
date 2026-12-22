package service_test

import (
	"strings"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/codegen"
	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/imageupdate"
	"github.com/IceWhaleTech/CasaOS-AppManagement/service"
	"github.com/compose-spec/compose-go/types"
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

	none := service.TagPlan{}
	newer := service.TagPlan{Apply: map[string]string{"web": "r/web:1.1"}}
	localNewer := service.TagPlan{Notes: []string{"`r/web:1.2` is newer than the store's `r/web:1.0`: left as it is."}}

	tests := []struct {
		name     string
		tags     service.TagPlan
		res      *imageupdate.AppResult
		force    bool
		kind     service.UpdatePlanKind
		services []string
		msgHas   string
	}{
		{"store tag strictly newer: store flow", newer, res(svcRes("web", imageupdate.StatusUpdateAvailable)), false, service.UpdatePlanStore, nil, ""},
		{"store tag strictly newer, no check result", newer, nil, false, service.UpdatePlanStore, nil, ""},
		{"store tag strictly newer + force", newer, nil, true, service.UpdatePlanStore, nil, ""},
		{"store app, nothing newer in the store: digest services only", none, res(svcRes("web", imageupdate.StatusUpdateAvailable), svcRes("db", imageupdate.StatusUpToDate)), false, service.UpdatePlanImages, []string{"web"}, ""},
		{"store app, local tag newer than the store: untouched, says so", localNewer, res(svcRes("web", imageupdate.StatusUpToDate)), false, service.UpdatePlanMessage, nil, "newer than the store"},
		{"store app, local newer, no check result: pull only, file untouched", localNewer, nil, false, service.UpdatePlanImages, all, ""},
		{"custom digest update pulls only flagged services", none, res(svcRes("web", imageupdate.StatusUpdateAvailable), svcRes("db", imageupdate.StatusUpToDate)), false, service.UpdatePlanImages, []string{"web"}, ""},
		{"custom without check result updates all", none, nil, false, service.UpdatePlanImages, all, ""},
		{"custom up to date: nothing to do", none, res(svcRes("web", imageupdate.StatusUpToDate), svcRes("db", imageupdate.StatusUnknown)), false, service.UpdatePlanMessage, nil, "up to date"},
		{"custom up to date + force updates all", none, res(svcRes("web", imageupdate.StatusUpToDate)), true, service.UpdatePlanImages, all, ""},
		{"custom tag-only: explain, do nothing", none, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpToDate)), false, service.UpdatePlanMessage, nil, "compose file"},
		{"custom tag + digest: digest services only", none, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpdateAvailable)), false, service.UpdatePlanImages, []string{"db"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := service.PlanUpdate(tt.tags, tt.res, all, tt.force)
			assert.Equal(t, p.Kind, tt.kind)
			assert.DeepEqual(t, p.Services, tt.services)
			if tt.kind == service.UpdatePlanStore {
				assert.DeepEqual(t, p.Tags, tt.tags.Apply)
			}
			if tt.msgHas != "" {
				assert.Assert(t, contains(p.Message, tt.msgHas), p.Message)
			}
		})
	}

	// the tag-only message names the image and both tags
	p := service.PlanUpdate(service.TagPlan{}, res(svcRes("web", imageupdate.StatusNewerTagAvailable)), all, false)
	for _, s := range []string{"r/web:1.0", "1.0", "1.1"} {
		assert.Assert(t, contains(p.Message, s), p.Message)
	}

	// the digest update mentions the tag-only service it will not touch
	p = service.PlanUpdate(service.TagPlan{}, res(svcRes("web", imageupdate.StatusNewerTagAvailable), svcRes("db", imageupdate.StatusUpdateAvailable)), all, false)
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

func svc(name, image string) types.ServiceConfig { return types.ServiceConfig{Name: name, Image: image} }

func TestPlanStoreTags(t *testing.T) {
	tests := []struct {
		name         string
		local, store []types.ServiceConfig
		apply        map[string]string
		noteHas      string
	}{
		{"store newer: store tag applied", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "r/web:1.1.0")}, map[string]string{"web": "r/web:1.1.0"}, ""},
		{"same tag: nothing", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "r/web:1.0.0")}, nil, ""},
		{"local newer than store: NEVER downgrade, note it", []types.ServiceConfig{svc("web", "r/web:1.2.0")}, []types.ServiceConfig{svc("web", "r/web:1.0.0")}, nil, "`r/web:1.2.0` is newer than the store's `r/web:1.0.0`"},
		{"local latest: untouched", []types.ServiceConfig{svc("web", "r/web:latest")}, []types.ServiceConfig{svc("web", "r/web:1.0.0")}, nil, ""},
		{"store latest: untouched", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "r/web:latest")}, nil, ""},
		{"other tag shape: untouched", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "r/web:2.0.0-alpine")}, nil, ""},
		{"other repository: untouched", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "o/web:2.0.0")}, nil, ""},
		{"per service: only the older one moves", []types.ServiceConfig{svc("web", "r/web:1.0.0"), svc("db", "r/db:5.1.0")}, []types.ServiceConfig{svc("web", "r/web:1.1.0"), svc("db", "r/db:5.0.0")}, map[string]string{"web": "r/web:1.1.0"}, "r/db:5.1.0"},
		{"service missing locally is ignored", []types.ServiceConfig{svc("web", "r/web:1.0.0")}, []types.ServiceConfig{svc("web", "r/web:1.0.0"), svc("db", "r/db:5.0.0")}, nil, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := service.PlanStoreTags(tt.local, tt.store)
			assert.DeepEqual(t, p.Apply, tt.apply)
			if tt.noteHas == "" {
				assert.Equal(t, len(p.Notes), 0)
			} else {
				assert.Assert(t, contains(strings.Join(p.Notes, "\n"), tt.noteHas), p.Notes)
			}
		})
	}
}
