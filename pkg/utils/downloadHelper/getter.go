package downloadHelper

import (
	"context"
	"os"

	"github.com/hashicorp/go-getter"
)

// the store zip is about 1.5 MB, upstream-style ones with images about 300 MB
var maxDownloadBytes int64 = 2 << 30

func Download(src string, dst string) error {
	backgroundCtx := context.Background()
	// the server must not pick the next source or protocol (X-Terraform-Get)
	httpGetter := &getter.HttpGetter{Netrc: true, XTerraformGetDisabled: true, MaxBytes: maxDownloadBytes}
	client := &getter.Client{
		Ctx:     backgroundCtx,
		Src:     src,
		Dst:     dst,
		Mode:    getter.ClientModeAny,
		Options: []getter.ClientOption{},
		Getters: map[string]getter.Getter{"http": httpGetter, "https": httpGetter},
		// unpacked as root from a third-party zip: no setuid, setgid, sticky or group/other write
		Umask: os.ModeSetuid | os.ModeSetgid | os.ModeSticky | 0o022,
	}

	return client.Get()
}
