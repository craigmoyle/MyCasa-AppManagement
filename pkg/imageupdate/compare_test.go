package imageupdate

import "testing"

func TestCompareImageTags(t *testing.T) {
	tests := []struct {
		name         string
		local, store string
		want         TagOrder
	}{
		{"store newer patch", "linuxserver/sonarr:4.0.17", "linuxserver/sonarr:4.0.19", TagStoreNewer},
		{"local newer (bumped in Settings)", "linuxserver/sonarr:4.0.20", "linuxserver/sonarr:4.0.19", TagLocalNewer},
		{"same", "plexinc/pms-docker:1.43.3", "plexinc/pms-docker:1.43.3", TagSame},
		{"numeric not lexical", "r/x:1.9.0", "r/x:1.10.0", TagStoreNewer},
		{"local registry with port", "localhost:5000/app:1.2.0", "localhost:5000/app:1.0.0", TagLocalNewer},
		{"local registry with port, store newer", "localhost:5000/app:1.0.0", "localhost:5000/app:1.3.0", TagStoreNewer},
		{"docker hub spellings are one repo", "linuxserver/sonarr:4.0.1", "docker.io/linuxserver/sonarr:4.0.2", TagStoreNewer},
		{"linuxserver build counter", "r/x:5.12.0-ls289", "r/x:5.12.0-ls290", TagStoreNewer},
		{"different repository", "lscr.io/linuxserver/sonarr:4.0.1", "linuxserver/sonarr:4.0.2", TagUnrelated},
		{"different shape", "r/x:4.0.1", "r/x:4.0.2-alpine", TagUnrelated},
		{"different component count", "r/x:4", "r/x:4.0.2", TagUnrelated},
		{"local latest, store pinned", "r/x:latest", "r/x:1.0.0", TagUnrelated},
		{"local pinned, store latest", "r/x:1.0.0", "r/x:latest", TagUnrelated},
		{"both latest", "r/x:latest", "r/x:latest", TagSame},
		{"no tag means latest", "r/x", "r/x:latest", TagSame},
		{"local pinned by digest", "r/x@sha256:" + zeros(64), "r/x:1.0.0", TagUnrelated},
		{"store prerelease is not an upgrade", "r/x:1.0.0-alpine", "r/x:1.1.0-rc1", TagUnrelated},
		{"unparsable image", "${IMAGE}", "r/x:1.0.0", TagUnrelated},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompareImageTags(tc.local, tc.store); got != tc.want {
				t.Fatalf("CompareImageTags(%q, %q) = %v, want %v", tc.local, tc.store, got, tc.want)
			}
		})
	}
}

func zeros(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = '0'
	}
	return string(b)
}
