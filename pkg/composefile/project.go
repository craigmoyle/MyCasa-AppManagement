// Package composefile keeps the layout of the compose files the app writes and of the projects the API serves as it was
// with compose-go v1: the UI reads `devices` and `extra_hosts` as strings, and compose-go v2 writes them differently.
package composefile

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
)

// Project is types.Project with the output layout above. compose-go v2 has no JSON marshaller the standard library
// calls, so without this one the API would lose every `x-casaos`.
type Project types.Project

func (p Project) MarshalJSON() ([]byte, error) {
	m := map[string]any{"name": p.Name, "services": p.Services}
	if len(p.Networks) > 0 {
		m["networks"] = p.Networks
	}
	if len(p.Volumes) > 0 {
		m["volumes"] = p.Volumes
	}
	if len(p.Secrets) > 0 {
		m["secrets"] = p.Secrets
	}
	if len(p.Configs) > 0 {
		m["configs"] = p.Configs
	}
	for k, v := range p.Extensions {
		m[k] = v
	}

	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}

	// rewrite the encoded form: the values themselves must stay as compose-go has them
	var doc map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(b)))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	services, _ := doc["services"].(map[string]any)
	for name, service := range p.Services {
		out, ok := services[name].(map[string]any)
		if !ok {
			continue
		}
		if len(service.Devices) > 0 {
			out["devices"] = deviceStrings(service.Devices)
		}
		if len(service.ExtraHosts) > 0 {
			out["extra_hosts"] = service.ExtraHosts.AsList(":")
		}
		for i, volume := range service.Volumes {
			if volume.Bind != nil && bool(volume.Bind.CreateHostPath) {
				out["volumes"].([]any)[i].(map[string]any)["bind"].(map[string]any)["create_host_path"] = true
			}
		}
		if service.Deploy != nil && service.Deploy.Resources.Limits != nil && service.Deploy.Resources.Limits.NanoCPUs != 0 {
			limits := out["deploy"].(map[string]any)["resources"].(map[string]any)["limits"].(map[string]any)
			limits["cpus"] = cpus(service.Deploy.Resources.Limits.NanoCPUs)
		}
		if r := service.Deploy; r != nil && r.Resources.Reservations != nil && r.Resources.Reservations.NanoCPUs != 0 {
			reservations := out["deploy"].(map[string]any)["resources"].(map[string]any)["reservations"].(map[string]any)
			reservations["cpus"] = cpus(r.Resources.Reservations.NanoCPUs)
		}
	}

	return json.Marshal(doc)
}

func (p Project) MarshalYAML() (interface{}, error) {
	var doc yaml.Node
	if err := doc.Encode(types.Project(p)); err != nil {
		return nil, err
	}

	services := child(&doc, "services")
	for name, service := range p.Services {
		node := child(services, name)
		if node == nil {
			continue
		}

		if len(service.Devices) > 0 {
			if err := replace(node, "devices", deviceStrings(service.Devices)); err != nil {
				return nil, err
			}
		}
		if len(service.ExtraHosts) > 0 {
			if err := replace(node, "extra_hosts", service.ExtraHosts.AsList(":")); err != nil {
				return nil, err
			}
		}
		if len(service.EnvFiles) > 0 {
			if err := replace(node, "env_file", envFiles(service.EnvFiles)); err != nil {
				return nil, err
			}
		}
		for i, volume := range service.Volumes {
			if volume.Bind != nil && bool(volume.Bind.CreateHostPath) {
				target := child(node, "volumes").Content[i]
				if err := set(child(target, "bind"), "create_host_path", true); err != nil {
					return nil, err
				}
			}
		}
		if service.Deploy != nil {
			resources := child(child(node, "deploy"), "resources")
			for key, r := range map[string]*types.Resource{"limits": service.Deploy.Resources.Limits, "reservations": service.Deploy.Resources.Reservations} {
				if r != nil && r.NanoCPUs != 0 {
					if err := replace(child(resources, key), "cpus", cpus(r.NanoCPUs)); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	return &doc, nil
}

// deviceStrings is the short syntax, `host:container[:permissions]`. A device without a target is one that could not be
// split (a variable in it) and is written as it was.
func deviceStrings(devices []types.DeviceMapping) []string {
	result := make([]string, 0, len(devices))
	for _, d := range devices {
		if d.Target == "" {
			result = append(result, d.Source)
			continue
		}
		s := d.Source + ":" + d.Target
		if d.Permissions != "" && d.Permissions != "rwm" {
			s += ":" + d.Permissions
		}
		result = append(result, s)
	}
	return result
}

// envFiles keeps a plain required file as the string it was.
func envFiles(files []types.EnvFile) []any {
	result := make([]any, 0, len(files))
	for _, f := range files {
		if bool(f.Required) && f.Format == "" {
			result = append(result, f.Path)
			continue
		}
		result = append(result, f)
	}
	return result
}

// cpus is a string, as compose-go v1 had it.
func cpus(n types.NanoCPUs) string {
	return strconv.FormatFloat(float64(n), 'f', -1, 32)
}

// child is the value of key in a mapping node, or nil.
func child(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func replace(node *yaml.Node, key string, value any) error {
	target := child(node, key)
	if target == nil {
		return fmt.Errorf("compose file has no %q to write", key)
	}
	var encoded yaml.Node
	if err := encoded.Encode(value); err != nil {
		return err
	}
	*target = encoded
	return nil
}

// set adds key to a mapping node.
func set(node *yaml.Node, key string, value any) error {
	if node == nil || node.Kind != yaml.MappingNode {
		return fmt.Errorf("compose file has no mapping to write %q to", key)
	}
	var k, v yaml.Node
	if err := k.Encode(key); err != nil {
		return err
	}
	if err := v.Encode(value); err != nil {
		return err
	}
	node.Style = 0 // an empty mapping is encoded as {}
	node.Content = append(node.Content, &k, &v)
	return nil
}
