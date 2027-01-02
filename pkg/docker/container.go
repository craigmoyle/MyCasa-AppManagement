/*
credit: https://github.com/containrrr/watchtower
*/
package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/IceWhaleTech/CasaOS-Common/utils"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/samber/lo"
)

func ImageName(containerInfo *container.InspectResponse) string {
	imageName := containerInfo.Config.Image

	if !strings.Contains(imageName, ":") {
		imageName = imageName + ":latest"
	}

	return imageName
}

func Container(ctx context.Context, id string) (*container.InspectResponse, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	result, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}

	return &result.Container, nil
}

func CloneContainer(ctx context.Context, id string, newName string) (string, error) {
	containerInfo, err := Container(ctx, id)
	if err != nil {
		return "", err
	}

	imageInfo, err := Image(ctx, containerInfo.Image)
	if err != nil {
		return "", err
	}

	config := runtimeConfig(containerInfo, imageInfo)
	hostConfig := hostConfig(containerInfo)
	endpoints, err := cloneEndpoints(ctx, id, containerInfo)
	if err != nil {
		return "", err
	}
	// one network goes in with the container, so that all its settings (a user-set MAC address included) apply on
	// every engine: before 29.3, connecting a network afterwards ignores the address
	first := primaryNetwork(containerInfo, endpoints)
	atCreate := map[string]*network.EndpointSettings{}
	if first != "" {
		atCreate[first] = endpoints[first]
	}

	cli, err := client.New(client.FromEnv)
	if err != nil {
		return "", err
	}
	defer cli.Close()

	newContainer, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:           config,
		HostConfig:       hostConfig,
		NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: atCreate},
		Name:             newName,
	})
	if err != nil {
		return "", err
	}

	if !(hostConfig.NetworkMode.IsHost()) {
		for name, endpoint := range endpoints {
			if name == first {
				continue
			}
			if _, err := cli.NetworkConnect(ctx, name, client.NetworkConnectOptions{Container: newContainer.ID, EndpointConfig: endpoint}); err != nil {
				return newContainer.ID, err
			}
		}
	}

	return newContainer.ID, nil
}

func RemoveContainer(ctx context.Context, id string) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	_, err = cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true})
	return err
}

func RenameContainer(ctx context.Context, id string, name string) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	_, err = cli.ContainerRename(ctx, id, client.ContainerRenameOptions{NewName: name})
	return err
}

func StartContainer(ctx context.Context, id string) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	result, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}

	if !result.Container.State.Running {
		_, err = cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
		return err
	}

	return nil
}

func StopContainer(ctx context.Context, id string) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	result, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}

	if result.Container.State.Running {
		if _, err := cli.ContainerStop(ctx, id, client.ContainerStopOptions{}); err != nil {
			return err
		}

		if err := WaitContainer(ctx, id, container.WaitConditionNotRunning); err != nil {
			return err
		}
	}

	return nil
}

func WaitContainer(ctx context.Context, id string, condition container.WaitCondition) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	wait := cli.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: condition})
	select {
	case err := <-wait.Error:
		return err
	case <-wait.Result:
		return nil
	}
}

// cloneEndpoints is the container's networks as its replacement connects to them. Inspect reports the generated MAC
// address of every endpoint, which the daemon would now take as a fixed one: only an address the user set is kept.
func cloneEndpoints(ctx context.Context, id string, containerInfo *container.InspectResponse) (map[string]*network.EndpointSettings, error) {
	// API 1.43 is the last one whose inspect tells a user-set address (Config.MacAddress)
	cli, err := client.New(client.FromEnv, client.WithAPIVersion("1.43"))
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	result, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	var legacy struct{ Config struct{ MacAddress string } }
	if err := json.Unmarshal(result.Raw, &legacy); err != nil {
		return nil, err
	}

	primary := primaryNetwork(containerInfo, containerInfo.NetworkSettings.Networks)

	endpoints := map[string]*network.EndpointSettings{}
	for name, endpoint := range containerInfo.NetworkSettings.Networks {
		clone := *endpoint
		clone.MacAddress = nil
		if name == primary && legacy.Config.MacAddress != "" {
			mac, err := net.ParseMAC(legacy.Config.MacAddress)
			if err != nil {
				return nil, err
			}
			clone.MacAddress = network.HardwareAddr(mac)
		}
		endpoints[name] = &clone
	}
	return endpoints, nil
}

// primaryNetwork is the network the container was created on: its network mode, or failing that the first by name.
func primaryNetwork(containerInfo *container.InspectResponse, endpoints map[string]*network.EndpointSettings) string {
	mode := string(containerInfo.HostConfig.NetworkMode)
	if mode == "default" {
		mode = "bridge"
	}
	if _, ok := endpoints[mode]; ok {
		return mode
	}
	names := make([]string, 0, len(endpoints))
	for name := range endpoints {
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func runtimeConfig(containerInfo *container.InspectResponse, imageInfo *image.InspectResponse) *container.Config {
	config := containerInfo.Config
	hostConfig := containerInfo.HostConfig
	imageConfig := imageInfo.Config

	if config.WorkingDir == imageConfig.WorkingDir {
		config.WorkingDir = ""
	}

	if config.User == imageConfig.User {
		config.User = ""
	}

	if hostConfig.NetworkMode.IsContainer() {
		config.Hostname = ""
	}

	if utils.CompareStringSlices(config.Entrypoint, imageConfig.Entrypoint) {
		config.Entrypoint = nil
		if utils.CompareStringSlices(config.Cmd, imageConfig.Cmd) {
			config.Cmd = nil
		}
	}

	config.Env = lo.Filter(config.Env, func(s string, i int) bool { return !lo.Contains(imageConfig.Env, s) })

	config.Labels = lo.OmitBy(config.Labels, func(k string, v string) bool {
		v2, ok := imageConfig.Labels[k]
		return ok && v == v2
	})

	config.Volumes = lo.OmitBy(config.Volumes, func(k string, v struct{}) bool {
		v2, ok := imageConfig.Volumes[k]
		return ok && v == v2
	})

	// subtract ports exposed in image from container
	for k := range config.ExposedPorts {
		if _, ok := imageConfig.ExposedPorts[k.String()]; ok {
			delete(config.ExposedPorts, k)
		}
	}

	if config.ExposedPorts == nil {
		config.ExposedPorts = network.PortSet{}
	}
	for p := range containerInfo.HostConfig.PortBindings {
		config.ExposedPorts[p] = struct{}{}
	}

	config.Image = ImageName(containerInfo)
	return config
}

func hostConfig(containerInfo *container.InspectResponse) *container.HostConfig {
	hostConfig := containerInfo.HostConfig

	for i, link := range hostConfig.Links {
		name := link[0:strings.Index(link, ":")]
		alias := link[strings.LastIndex(link, "/"):]

		hostConfig.Links[i] = fmt.Sprintf("%s:%s", name, alias)
	}

	return hostConfig
}
