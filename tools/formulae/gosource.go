package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const goDL = "https://go.dev/dl/"

type goFile struct {
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Kind     string `json:"kind"`
}

type goRelease struct {
	Version string   `json:"version"`
	Files   []goFile `json:"files"`
}

var goVersionRe = regexp.MustCompile(`^go[0-9]+\.[0-9]+(\.[0-9]+)?$`)

func fetchGoReleases(url string) ([]goRelease, error) {
	return getJSON[[]goRelease](url, nil)
}

func buildGoFormula(name string, spec Spec, r goRelease) (Formula, error) {
	if !goVersionRe.MatchString(r.Version) {
		return Formula{}, fmt.Errorf("invalid version %q", r.Version)
	}
	formula := Formula{Spec: spec, Class: class(name), Version: strings.TrimPrefix(r.Version, "go")}
	var problems []string
	for _, p := range platforms {
		asset, ok := spec.Platforms[p.Suffix]
		if !ok {
			continue
		}
		filename := strings.ReplaceAll(asset, "#{version}", formula.Version)
		i := slices.IndexFunc(r.Files, func(f goFile) bool { return f.Kind == "archive" && f.Filename == filename })
		if i < 0 {
			problems = append(problems, filename+" has no archive")
			continue
		}
		f := r.Files[i]
		if !sha256Re.MatchString(f.SHA256) {
			problems = append(problems, fmt.Sprintf("%s has invalid sha256 %q", filename, f.SHA256))
			continue
		}
		formula.Files = append(formula.Files, File{SHA256: f.SHA256, Platform: p, URL: goDL + filename})
	}
	if len(problems) > 0 {
		return Formula{}, fmt.Errorf("%s: %s", r.Version, strings.Join(problems, ", "))
	}
	return formula, nil
}
