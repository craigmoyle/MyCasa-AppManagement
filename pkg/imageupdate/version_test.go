package imageupdate

import "testing"

func TestNewestTag(t *testing.T) {
	tests := []struct {
		name    string
		current string
		tags    []string
		want    string
	}{
		{"patch+minor", "1.29.7", []string{"1.29.7", "1.29.8", "1.30.1", "1.9.0", "latest", "1.30.1-alpine", "1.31"}, "1.30.1"},
		{"v prefix", "v2.0.0", []string{"v2.0.1", "2.5.0", "v2.1.0"}, "v2.1.0"},
		{"alpine only compares with alpine", "16.2-alpine", []string{"16.2", "16.4", "16.4-alpine", "16.3-alpine", "17-alpine", "16.4-alpine3.19"}, "16.4-alpine"},
		{"linuxserver build counter", "5.12.0-ls289", []string{"5.12.0-ls290", "5.12.0-ls288", "5.12.0", "5.12.1-ls1", "5.12.0-ls1000"}, "5.12.1-ls1"},
		{"build counter only", "5.12.0-ls289", []string{"5.12.0-ls290", "5.12.0-ls288"}, "5.12.0-ls290"},
		{"numeric compare not lexical", "1.9.0", []string{"1.10.0", "1.9.1"}, "1.10.0"},
		{"component count is part of shape", "1.2.3", []string{"1.2", "2", "1.2.4.1", "1.2.4"}, "1.2.4"},
		{"latest is never compared", "latest", []string{"1.0.0", "latest"}, ""},
		{"stable is never compared", "stable", []string{"9.9.9"}, ""},
		{"branch-like ignored", "main", []string{"1.0.0"}, ""},
		{"prerelease ignored", "1.0.0-alpine", []string{"1.1.0-rc1", "1.1.0-beta", "1.1.0-alpine"}, "1.1.0-alpine"},
		{"prerelease ignored same shape", "2.0.0-x", []string{"2.1.0-beta", "2.1.0-x"}, "2.1.0-x"},
		{"current prerelease allows prerelease", "1.0.0-rc1", []string{"1.0.0-rc2", "1.0.0"}, "1.0.0-rc2"},
		{"alpine is not alpha", "3.1-alpine", []string{"3.2-alpine"}, "3.2-alpine"},
		{"hash-like suffix is not a version", "3f2a9c1", []string{"7f2a9c1"}, ""},
		{"nothing newer", "1.29.7", []string{"1.29.7", "1.29.6"}, ""},
		{"huge number is not a version", "99999999999999999999", []string{"1"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := newestTag(tc.current, tc.tags)
			if got != tc.want || ok != (tc.want != "") {
				t.Fatalf("newestTag(%q) = %q,%v want %q", tc.current, got, ok, tc.want)
			}
		})
	}
}
