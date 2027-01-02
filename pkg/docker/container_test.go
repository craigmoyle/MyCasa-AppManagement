package docker_test

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/docker"
	"github.com/IceWhaleTech/CasaOS-Common/utils/random"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/samber/lo"
	"go.uber.org/goleak"
	"gotest.tools/v3/assert"
)

func setupTestContainer(ctx context.Context, t *testing.T) *client.ContainerCreateResult {
	cli, err := client.New(client.FromEnv)
	assert.NilError(t, err)
	defer cli.Close()

	imageName := "alpine:latest"

	config := &container.Config{
		Image: imageName,
		Cmd:   []string{"tail", "-f", "/dev/null"},
		Env:   []string{"FOO=BAR"},
	}

	hostConfig := &container.HostConfig{}
	networkingConfig := &network.NetworkingConfig{}

	out, err := cli.ImagePull(ctx, imageName, client.ImagePullOptions{})
	assert.NilError(t, err)

	_, err = io.ReadAll(out)
	assert.NilError(t, err)

	response, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: config, HostConfig: hostConfig, NetworkingConfig: networkingConfig, Name: "test-" + random.RandomString(4, false),
	})
	assert.NilError(t, err)

	return &response
}

func TestCloneContainer(t *testing.T) {
	defer goleak.VerifyNone(t)

	if !docker.IsDaemonRunning() {
		t.Skip("Docker daemon is not running")
	}

	cli, err := client.New(client.FromEnv)
	assert.NilError(t, err)
	defer cli.Close()

	ctx := context.Background()

	// setup
	response := setupTestContainer(ctx, t)

	defer func() {
		_, err = cli.ContainerRemove(ctx, response.ID, client.ContainerRemoveOptions{})
		assert.NilError(t, err)
	}()

	err = docker.StartContainer(ctx, response.ID)
	assert.NilError(t, err)

	defer func() {
		err = docker.StopContainer(ctx, response.ID)
		assert.NilError(t, err)
	}()

	newID, err := docker.CloneContainer(ctx, response.ID, "test-"+random.RandomString(4, false))
	assert.NilError(t, err)

	defer func() {
		err := docker.RemoveContainer(ctx, newID)
		assert.NilError(t, err)
	}()

	err = docker.StartContainer(ctx, newID)
	assert.NilError(t, err)

	defer func() {
		err := docker.StopContainer(ctx, newID)
		assert.NilError(t, err)
	}()

	containerInfo, err := docker.Container(ctx, newID)
	assert.NilError(t, err)
	assert.Assert(t, lo.Contains(containerInfo.Config.Env, "FOO=BAR"))
}

func TestNonExistingContainer(t *testing.T) {
	containerInfo, err := docker.Container(context.Background(), "non-existing-container")
	assert.ErrorContains(t, err, "non-existing-container")
	assert.Assert(t, containerInfo == nil)
}

// Inspect reports a MAC address for every connected container: only one the user set may follow to the replacement.
func TestCloneKeepsOnlyAUserSetMacAddress(t *testing.T) {
	if !docker.IsDaemonRunning() {
		t.Skip("Docker daemon is not running")
	}
	ctx := context.Background()
	cli, err := client.New(client.FromEnv)
	assert.NilError(t, err)
	defer cli.Close()

	out, err := cli.ImagePull(ctx, "alpine:latest", client.ImagePullOptions{})
	assert.NilError(t, err)
	_, err = io.ReadAll(out)
	assert.NilError(t, err)

	set, err := net.ParseMAC("02:42:ac:11:99:99")
	assert.NilError(t, err)

	for name, mac := range map[string]network.HardwareAddr{"generated": nil, "set": network.HardwareAddr(set)} {
		t.Run(name, func(t *testing.T) {
			endpoints := map[string]*network.EndpointSettings{"bridge": {MacAddress: mac}}
			old, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
				Config:           &container.Config{Image: "alpine:latest", Cmd: []string{"sleep", "60"}},
				NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: endpoints},
				Name:             "test-" + random.RandomString(8, false),
			})
			assert.NilError(t, err)
			defer func() { _ = docker.RemoveContainer(ctx, old.ID) }()
			assert.NilError(t, docker.StartContainer(ctx, old.ID))

			running, err := docker.Container(ctx, old.ID)
			assert.NilError(t, err)
			before := running.NetworkSettings.Networks["bridge"].MacAddress.String()
			assert.Assert(t, before != "")

			newID, err := docker.CloneContainer(ctx, old.ID, "test-"+random.RandomString(8, false))
			assert.NilError(t, err)
			defer func() { _ = docker.RemoveContainer(ctx, newID) }()
			// the old one still holds its address, as when an app is recreated
			assert.NilError(t, docker.StartContainer(ctx, newID))

			clone, err := docker.Container(ctx, newID)
			assert.NilError(t, err)
			after := clone.NetworkSettings.Networks["bridge"].MacAddress.String()
			if mac == nil {
				assert.Assert(t, after != before, "the generated address %s was pinned", before)
			} else {
				assert.Equal(t, after, mac.String())
			}
		})
	}
}
