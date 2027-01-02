package service

// What compose-go v1 and compose v2 did with a compose file, where v2 and v5 would do something else.

import (
	"path"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
)

// isLimitConflict: compose-go v2 rejects a limit set both on the service and under `deploy` with different values.
// v2.23.3 accepted the file and installed apps have such files, so they are loaded without the consistency check
// and then settled with applyDeployLimits.
func isLimitConflict(err error) bool {
	if err == nil {
		return false
	}
	for _, key := range []string{"mem_limit", "mem_reservation", "cpus", "pids_limit"} {
		if strings.Contains(err.Error(), "can't set distinct values on '"+key+"'") {
			return true
		}
	}
	return false
}

// applyDeployLimits gives both places the value v2.23.3 applied: the one under `deploy` if set, else the service's.
func applyDeployLimits(project *types.Project) {
	for name, service := range project.Services {
		if service.Deploy == nil {
			continue
		}
		if limits := service.Deploy.Resources.Limits; limits != nil {
			settle(&service.MemLimit, &limits.MemoryBytes)
			settle(&service.PidsLimit, &limits.Pids)
			cpus := float32(limits.NanoCPUs)
			settle(&service.CPUS, &cpus)
			limits.NanoCPUs = types.NanoCPUs(cpus)
		}
		if reservations := service.Deploy.Resources.Reservations; reservations != nil {
			settle(&service.MemReservation, &reservations.MemoryBytes)
		}
		project.Services[name] = service
	}
}

func settle[T comparable](service, deploy *T) {
	var unset T
	if *deploy == unset {
		*deploy = *service
	} else if *service != unset {
		*service = *deploy
	}
}

// keepAsWritten restores from the file's text what compose-go v2 no longer tells apart:
//   - a long-syntax bind mount with a `bind` section creates a missing host folder only if it says create_host_path
//     (v2 now assumes so; see also prepare, for mounts without the section);
//   - without interpolation, a `devices` entry with a variable cannot be split, and v2 drops it.
func keepAsWritten(content []byte, project *types.Project, interpolated bool) {
	var doc struct {
		Services map[string]struct {
			Volumes []any `yaml:"volumes"`
			Devices []any `yaml:"devices"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(content, &doc) != nil {
		return
	}

	for name, written := range doc.Services {
		service, ok := project.Services[name]
		if !ok {
			continue
		}

		for _, entry := range written.Volumes {
			volume, _ := entry.(map[string]any)
			bind, ok := volume["bind"].(map[string]any)
			target, _ := volume["target"].(string)
			if !ok || bind["create_host_path"] != nil {
				continue
			}
			for i, v := range service.Volumes {
				if v.Bind != nil && v.Target == path.Clean(target) {
					service.Volumes[i].Bind.CreateHostPath = false
				}
			}
		}

		if !interpolated && len(written.Devices) == len(service.Devices) {
			for i, entry := range written.Devices {
				if device, ok := entry.(string); ok && strings.Contains(device, "$") {
					service.Devices[i] = types.DeviceMapping{Source: device} // written back as it is
				}
			}
		}
	}
}
