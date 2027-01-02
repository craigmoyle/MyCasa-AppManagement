package docker_test

import (
	"context"
	"io"
	"testing"

	"github.com/IceWhaleTech/CasaOS-AppManagement/pkg/docker"
	"github.com/moby/moby/client"
	"go.uber.org/goleak"
	"gotest.tools/v3/assert"
)

func TestCompareDigest(t *testing.T) {
	defer goleak.VerifyNone(t)

	if !docker.IsDaemonRunning() {
		t.Skip("Docker daemon is not running")
	}

	cli, err := client.New(client.FromEnv)
	assert.NilError(t, err)
	defer cli.Close()

	ctx := context.Background()

	imageName := "alpine:latest"

	out, err := cli.ImagePull(ctx, imageName, client.ImagePullOptions{})
	assert.NilError(t, err)
	defer out.Close()

	str, err := io.ReadAll(out)
	assert.NilError(t, err)

	t.Log(string(str))

	imageInfo, err := cli.ImageInspect(ctx, imageName)
	assert.NilError(t, err)

	match, err := docker.CompareDigest(imageName, imageInfo.RepoDigests)
	assert.NilError(t, err)

	assert.Assert(t, match)
}
