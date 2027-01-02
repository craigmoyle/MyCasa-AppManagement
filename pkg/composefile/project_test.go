package composefile_test

import (
	"encoding/json"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/composefile"
	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
	"gotest.tools/v3/assert"
)

func project() composefile.Project {
	return composefile.Project{
		Name: "p",
		Services: types.Services{"s": {Name: "s", ContainerSpec: types.ContainerSpec{
			Image:      "busybox",
			Devices:    []types.DeviceMapping{{Source: "/dev/a", Target: "/dev/b", Permissions: "rwm"}, {Source: "/dev/c", Target: "/dev/c", Permissions: "r"}},
			ExtraHosts: types.HostsList{"host.docker.internal": {"host-gateway"}},
			Volumes: []types.ServiceVolumeConfig{
				{Type: "bind", Source: "/x", Target: "/x", Bind: &types.ServiceVolumeBind{CreateHostPath: true}},
			},
		}}},
		Extensions: types.Extensions{"x-casaos": map[string]any{"main": "s"}},
	}
}

// The UI reads devices and extra_hosts as strings, and needs x-casaos.
func TestOutputLayout(t *testing.T) {
	type layout struct {
		Services map[string]struct {
			Devices    []string `json:"devices" yaml:"devices"`
			ExtraHosts []string `json:"extra_hosts" yaml:"extra_hosts"`
			Volumes    []struct {
				Bind map[string]bool `json:"bind" yaml:"bind"`
			} `json:"volumes" yaml:"volumes"`
		} `json:"services" yaml:"services"`
		CasaOS map[string]string `json:"x-casaos" yaml:"x-casaos"`
	}

	p := project()
	asJSON, err := json.Marshal(&p)
	assert.NilError(t, err)
	asYAML, err := yaml.Marshal(p)
	assert.NilError(t, err)

	for name, decode := range map[string]func(*layout) error{
		"json": func(l *layout) error { return json.Unmarshal(asJSON, l) },
		"yaml": func(l *layout) error { return yaml.Unmarshal(asYAML, l) },
	} {
		var got layout
		assert.NilError(t, decode(&got), name)
		s := got.Services["s"]
		assert.DeepEqual(t, s.Devices, []string{"/dev/a:/dev/b", "/dev/c:/dev/c:r"})
		assert.DeepEqual(t, s.ExtraHosts, []string{"host.docker.internal:host-gateway"})
		assert.Assert(t, s.Volumes[0].Bind["create_host_path"], name)
		assert.Equal(t, got.CasaOS["main"], "s", name)
	}
}
