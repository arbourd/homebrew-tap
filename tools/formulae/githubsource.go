package main

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Versions go into the formula and the bump PR.
const versionPattern = `[0-9]+\.[0-9]+(\.[0-9]+)?`

var (
	versionRe = regexp.MustCompile(`^` + versionPattern + `$`)
	// suffixedVersionRe also accepts a -suffix, for specs with version_suffix.
	suffixedVersionRe = regexp.MustCompile(`^` + versionPattern + `(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$`)
)

type Asset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type Release struct {
	Tag    string  `json:"tag_name"`
	Assets []Asset `json:"assets"`
}

func fetchRelease(url string) (Release, error) {
	header := http.Header{"Accept": {"application/vnd.github+json"}}
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	return getJSON[Release](url, header)
}

func buildFormula(name string, spec Spec, r Release) (Formula, error) {
	prefix := spec.tagPrefix()
	version, ok := strings.CutPrefix(r.Tag, prefix)
	re, want := versionRe, "X.Y.Z"
	if spec.VersionSuffix {
		re, want = suffixedVersionRe, "X.Y.Z[-suffix]"
	}
	if !ok || !re.MatchString(version) {
		return Formula{}, fmt.Errorf("invalid tag %q, want %s%s", r.Tag, prefix, want)
	}
	formula := Formula{Spec: spec, Class: class(name), Version: version}

	var problems []string
	for _, p := range platforms {
		file, ok := spec.Platforms[p.Suffix]
		if !ok {
			continue
		}
		url := fmt.Sprintf("https://github.com/%s/releases/download/%s#{version}/%s", spec.Repo, prefix, file)
		asset := strings.ReplaceAll(file, "#{version}", version)
		i := slices.IndexFunc(r.Assets, func(a Asset) bool { return a.Name == asset })
		if i < 0 {
			problems = append(problems, asset+" is missing")
			continue
		}
		a := r.Assets[i]
		// Older GitHub release assets may lack digests.
		sha, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || !sha256Re.MatchString(sha) {
			problems = append(problems, asset+" has no valid sha256 digest")
			continue
		}
		formula.Files = append(formula.Files, File{SHA256: sha, Platform: p, URL: url})
	}
	if len(problems) > 0 {
		return Formula{}, fmt.Errorf("%s %s: %s", name, r.Tag, strings.Join(problems, ", "))
	}

	return formula, nil
}
