package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func release(name string) Release {
	r := Release{Tag: "v1.2.3"}
	for i, p := range platforms {
		file, ok := specs[name].Platforms[p.Suffix]
		if !ok {
			continue
		}
		r.Assets = append(r.Assets, Asset{
			Name:   strings.ReplaceAll(file, "#{version}", "1.2.3"),
			Digest: fmt.Sprintf("sha256:%064d", i+1),
		})
	}
	r.Assets = append(r.Assets, Asset{Name: "checksums.txt"})
	return r
}

func TestBuildFormula(t *testing.T) {
	empty := ""
	spec := Spec{Repo: "o/tool", TagPrefix: &empty, Platforms: map[string]string{
		"darwin-arm64": "tool-macos-arm64",
		"linux-amd64":  "tool-linux-amd64",
	}}
	r := Release{Tag: "1.2.3", Assets: []Asset{
		{Name: "tool-macos-arm64", Digest: "sha256:" + sha("a")},
		{Name: "tool-linux-amd64", Digest: "sha256:" + sha("b")},
		{Name: "tool-macos-x86", Digest: "sha256:" + sha("c")},
	}}

	got, err := buildFormula("tool", spec, r)
	if err != nil {
		t.Fatalf("buildFormula() error: %v", err)
	}
	const url = "https://github.com/o/tool/releases/download/#{version}/"
	want := []File{
		{URL: url + "tool-macos-arm64", SHA256: sha("a"), Platform: platforms[0]},
		{URL: url + "tool-linux-amd64", SHA256: sha("b"), Platform: platforms[2]},
	}
	if got.Version != "1.2.3" || !slices.Equal(got.Files, want) {
		t.Errorf("buildFormula() = %s %+v, want 1.2.3 %+v", got.Version, got.Files, want)
	}

	r.Tag = "v1.2.3"
	if _, err := buildFormula("tool", spec, r); err == nil {
		t.Error("buildFormula() accepted v tag with empty tag_prefix")
	}

	spec.VersionSuffix = true
	for tag, ok := range map[string]bool{
		"1.2.3":           true,
		"1.2.3-fork.1":    true,
		"1.2-rc1":         true,
		"1.2.3-":          false,
		"1.2.3-fork..1":   false,
		"1.2.3-fork/1":    false,
		"1.2.3-a\"\nevil": false,
	} {
		r.Tag = tag
		got, err := buildFormula("tool", spec, r)
		if (err == nil) != ok {
			t.Errorf("buildFormula() with version_suffix and tag %q: error = %v, want ok %v", tag, err, ok)
		}
		if ok && got.Version != tag {
			t.Errorf("buildFormula() version = %q, want %q", got.Version, tag)
		}
	}
}

func TestBuildFormulaInvalid(t *testing.T) {
	tests := map[string]struct {
		mutate func(*Release)
		want   string // substring of the error
	}{
		"tag":              {func(r *Release) { r.Tag = "v1.2.3\"\nevil" }, "invalid tag"},
		"tag no v":         {func(r *Release) { r.Tag = "1.2.3" }, "invalid tag"},
		"tag prerelease":   {func(r *Release) { r.Tag = "v1.2.3-rc1" }, "invalid tag"},
		"missing asset":    {func(r *Release) { r.Assets = r.Assets[1:] }, "darwin-arm64.tar.gz is missing"},
		"digest missing":   {func(r *Release) { r.Assets[0].Digest = "" }, "darwin-arm64.tar.gz has no valid sha256"},
		"digest empty":     {func(r *Release) { r.Assets[0].Digest = "sha256:" }, "no valid sha256"},
		"digest not hex":   {func(r *Release) { r.Assets[0].Digest = "sha256:" + sha("z") }, "no valid sha256"},
		"digest no prefix": {func(r *Release) { r.Assets[0].Digest = sha("a") }, "no valid sha256"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := release("git-open")
			tt.mutate(&r)
			if _, err := buildFormula("git-open", specs["git-open"], r); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("buildFormula() error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestFetchRelease(t *testing.T) {
	noRetryDelay(t)

	t.Setenv("GITHUB_TOKEN", "tok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no auth", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1.2.3","assets":[{"name":"a","digest":"sha256:abc"}]}`)
	}))
	defer srv.Close()

	got, err := fetchRelease(srv.URL)
	if err != nil {
		t.Fatalf("fetchRelease() error: %v", err)
	}
	if got.Tag != "v1.2.3" || len(got.Assets) != 1 || got.Assets[0].Digest != "sha256:abc" {
		t.Errorf("fetchRelease() = %+v", got)
	}

	t.Setenv("GITHUB_TOKEN", "")
	if _, err := fetchRelease(srv.URL); err == nil {
		t.Error("fetchRelease() without token error = nil, want error")
	}
}
