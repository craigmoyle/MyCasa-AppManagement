/*
credit: https://github.com/containrrr/watchtower
*/
package docker

import (
	"context"
	"io"

	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
)

func Image(ctx context.Context, imageName string) (*image.InspectResponse, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	imageInfo, err := cli.ImageInspect(ctx, imageName)
	if err != nil {
		return nil, err
	}

	return &imageInfo.InspectResponse, nil
}

func PullImage(ctx context.Context, imageName string, handleOut func(io.ReadCloser)) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	defer cli.Close()

	opts, err := GetPullOptions(imageName)
	if err != nil {
		return err
	}

	out, err := cli.ImagePull(ctx, imageName, opts)
	if err != nil {
		return err
	}
	defer out.Close()

	if handleOut != nil {
		handleOut(out)
	} else {
		if _, err := io.ReadAll(out); err != nil {
			return err
		}
	}

	return nil
}

// ImageExists tells whether the image is already on this host.
func ImageExists(ctx context.Context, imageName string) bool {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return false
	}
	defer cli.Close()

	_, err = cli.ImageInspect(ctx, imageName)
	return err == nil
}
