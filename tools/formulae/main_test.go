package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

var update = flag.Bool("update", false, "update golden files")

func noRetryDelay(t *testing.T) {
	t.Helper()
	old := retryDelay
	retryDelay = 0
	t.Cleanup(func() { retryDelay = old })
}

func TestRenderFormula(t *testing.T) {
	for name, spec := range specs {
		t.Run(name, func(t *testing.T) {
			var formula Formula
			var err error
			if spec.Source == "go" {
				formula, err = buildGoFormula(name, spec, supportedGoRelease())
			} else {
				formula, err = buildFormula(name, spec, release(name))
			}
			if err != nil {
				t.Fatalf("build error: %v", err)
			}
			got, err := renderFormula(formula)
			if err != nil {
				t.Fatalf("renderFormula() error: %v", err)
			}

			golden := filepath.Join("testdata", name+".rb.golden")
			if *update {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("cannot read golden file (run with -update to create): %v", err)
			}
			if got != string(want) {
				t.Errorf("renderFormula() does not match %s (run with -update to regenerate)\n--- got ---\n%s", golden, got)
			}
		})
	}
}

func TestDefaultReleaseNotes(t *testing.T) {
	if got, want := specs["git-get"].ReleaseNotes, "https://github.com/arbourd/git-get/releases/tag/v#{version}"; got != want {
		t.Errorf("git-get ReleaseNotes = %q, want %q", got, want)
	}
}

func TestSpecValidate(t *testing.T) {
	github := func(mutate func(*Spec)) Spec {
		s := Spec{Source: "github", Repo: "o/n", Homepage: "h", Desc: "d", Install: []string{"i"}, Test: "t",
			Platforms: map[string]string{"darwin-arm64": "a", "darwin-amd64": "a"}}
		mutate(&s)
		return s
	}
	golang := func(mutate func(*Spec)) Spec {
		return github(func(s *Spec) {
			s.Source, s.Repo, s.ReleaseNotes = "go", "", "n#{version}"
			mutate(s)
		})
	}
	unchanged := func(*Spec) {}

	for name, spec := range map[string]Spec{
		"github": github(unchanged),
		"go":     golang(unchanged),
		"no darwin intel": github(func(s *Spec) {
			s.Platforms = map[string]string{"darwin-arm64": "a", "linux-amd64": "b", "linux-arm64": "c"}
		}),
	} {
		t.Run(name, func(t *testing.T) {
			if err := spec.validate(); err != nil {
				t.Errorf("validate() error: %v", err)
			}
		})
	}

	for name, tt := range map[string]struct {
		spec Spec
		want string // substring of the error
	}{
		"no source":        {github(func(s *Spec) { s.Source = "" }), "source"},
		"bad source":       {github(func(s *Spec) { s.Source = "gitlab" }), "source"},
		"no repo":          {github(func(s *Spec) { s.Repo = "n" }), "repo"},
		"no homepage":      {github(func(s *Spec) { s.Homepage = "" }), "homepage"},
		"no desc":          {github(func(s *Spec) { s.Desc = "" }), "desc"},
		"no install":       {github(func(s *Spec) { s.Install = nil }), "install"},
		"no test":          {github(func(s *Spec) { s.Test = "" }), "test"},
		"notes no version": {github(func(s *Spec) { s.ReleaseNotes = "https://x/notes" }), "release_notes"},
		"no platforms":     {github(func(s *Spec) { s.Platforms = nil }), "platforms"},
		"bad platform":     {github(func(s *Spec) { s.Platforms = map[string]string{"plan9-amd64": "a"} }), "unknown platform"},
		"empty asset":      {github(func(s *Spec) { s.Platforms = map[string]string{"darwin-arm64": ""} }), "asset"},
		"asset path":       {github(func(s *Spec) { s.Platforms = map[string]string{"darwin-arm64": "x/a"} }), "asset"},
		"go with repo":     {golang(func(s *Spec) { s.Repo = "o/n" }), "repo"},
		"go conflicts":     {golang(func(s *Spec) { s.Conflicts = []string{"x"} }), "conflicts"},
		"go no notes":      {golang(func(s *Spec) { s.ReleaseNotes = "" }), "release_notes"},
		"go no homepage":   {golang(func(s *Spec) { s.Homepage = "" }), "homepage"},
		"go no platforms":  {golang(func(s *Spec) { s.Platforms = nil }), "platforms"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tt.spec.validate(); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("validate() error = %v, want one naming %s", err, tt.want)
			}
		})
	}
}

func TestParseSpecsUnknownKey(t *testing.T) {
	const entry = "x:\n  source: github\n  repo: o/n\n  desc: d\n  homepage: h\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  install: [i]\n  test: t\n"
	if _, err := parseSpecs([]byte(entry)); err != nil {
		t.Fatalf("parseSpecs() valid entry error: %v", err)
	}
	_, err := parseSpecs([]byte(entry + "  plaftorms: {}\n"))
	if err == nil || !strings.Contains(err.Error(), "plaftorms") {
		t.Errorf("parseSpecs() with unknown key error = %v, want one naming plaftorms", err)
	}
}

func schemaValidator(t *testing.T) func(string) error {
	t.Helper()
	b, err := os.ReadFile("formulae.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("formulae.schema.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("formulae.schema.json")
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	return func(src string) error {
		var v any
		if err := yaml.Unmarshal([]byte(src), &v); err != nil {
			return err
		}
		return sch.Validate(v)
	}
}

// Editors and the loader should agree on which entries are valid.
func TestSchemaLoaderAgree(t *testing.T) {
	schema := schemaValidator(t)
	const plat = "  platforms: {darwin-arm64: a, darwin-amd64: a, linux-amd64: a, linux-arm64: a}\n"
	const base = "  homepage: h\n  desc: d\n  install: [i]\n  test: t\n"
	const gh = "  source: github\n  repo: o/n\n" + base
	const goBase = "  source: go\n  release_notes: n#{version}\n" + base
	const goPlat = "  platforms: {darwin-arm64: a, darwin-amd64: a}\n"
	edit := func(src, old, new string) string { return strings.Replace(src, old, new, 1) }

	for name, c := range map[string]struct {
		src string
		ok  bool
	}{
		"github":              {"a:\n" + gh + plat, true},
		"go":                  {"a:\n" + goBase + goPlat, true},
		"macos only":          {"a:\n" + gh + goPlat, true},
		"linux only":          {"a:\n" + gh + "  platforms: {linux-amd64: a, linux-arm64: a}\n", true},
		"no darwin intel":     {"a:\n" + gh + "  platforms: {darwin-arm64: a, linux-amd64: a, linux-arm64: a}\n", true},
		"single arch":         {"a:\n" + gh + "  platforms: {darwin-arm64: a}\n", true},
		"hyphen name":         {"a-b1:\n" + gh + plat, true},
		"digit name":          {"1a:\n" + gh + plat, false},
		"upper name":          {"A:\n" + gh + plat, false},
		"double hyphen name":  {"a--b:\n" + gh + plat, false},
		"trailing hyphen":     {"a-:\n" + gh + plat, false},
		"no source":           {"a:\n" + edit(gh, "  source: github\n", "") + plat, false},
		"empty source":        {"a:\n" + edit(gh, "source: github", "source: ''") + plat, false},
		"no repo":             {"a:\n" + edit(gh, "  repo: o/n\n", "") + plat, false},
		"repo no slash":       {"a:\n" + edit(gh, "o/n", "n") + plat, false},
		"repo trailing slash": {"a:\n" + edit(gh, "o/n", "o/n/") + plat, false},
		"repo leading slash":  {"a:\n" + edit(gh, "o/n", "/o/n") + plat, false},
		"repo extra segment":  {"a:\n" + edit(gh, "o/n", "o/n/x") + plat, false},
		"no homepage":         {"a:\n" + edit(gh, "  homepage: h\n", "") + plat, false},
		"empty desc":          {"a:\n" + edit(gh, "desc: d", "desc: ''") + plat, false},
		"empty test":          {"a:\n" + edit(gh, "test: t", "test: ''") + plat, false},
		"empty install line":  {"a:\n" + edit(gh, "[i]", "['']") + plat, false},
		"notes no version":    {"a:\n" + gh + plat + "  release_notes: https://x/notes\n", false},
		"no platforms":        {"a:\n" + gh, false},
		"empty platforms":     {"a:\n" + gh + "  platforms: {}\n", false},
		"unknown platform":    {"a:\n" + gh + "  platforms: {darwin-arm64: a, plan9-amd64: a}\n", false},
		"empty asset":         {"a:\n" + gh + "  platforms: {darwin-arm64: ''}\n", false},
		"asset with slash":    {"a:\n" + gh + "  platforms: {darwin-arm64: x/a}\n", false},
		"unknown key":         {"a:\n" + gh + plat + "  extra: x\n", false},
		"go with repo":        {"a:\n" + goBase + goPlat + "  repo: o/n\n", false},
		"go with conflicts":   {"a:\n" + goBase + goPlat + "  conflicts: [b]\n", false},
		"go no release_notes": {"a:\n  source: go\n" + base + goPlat, false},
		"go no homepage":      {"a:\n" + edit(goBase, "  homepage: h\n", "") + goPlat, false},
		"go no platforms":     {"a:\n" + goBase, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := schema(c.src) == nil; got != c.ok {
				t.Errorf("schema accepts = %v, want %v", got, c.ok)
			}
			if _, err := parseSpecs([]byte(c.src)); (err == nil) != c.ok {
				t.Errorf("loader accepts = %v, want %v", err == nil, c.ok)
			}
		})
	}
}

func TestSchema(t *testing.T) {
	b, err := os.ReadFile("formulae.schema.json")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("formulae.yaml", func(t *testing.T) {
		if err := schemaValidator(t)(string(specsYAML)); err != nil {
			t.Errorf("does not match schema: %v", err)
		}
	})

	var s struct {
		AdditionalProperties struct {
			Properties map[string]struct {
				PropertyNames struct {
					Enum []string `json:"enum"`
				} `json:"propertyNames"`
			} `json:"properties"`
		} `json:"additionalProperties"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	props := s.AdditionalProperties.Properties

	t.Run("fields", func(t *testing.T) {
		seen := map[string]bool{}
		rt := reflect.TypeOf(Spec{})
		for i := range rt.NumField() {
			key, _, _ := strings.Cut(rt.Field(i).Tag.Get("yaml"), ",")
			seen[key] = true
			if _, ok := props[key]; !ok {
				t.Errorf("Spec field %q is missing from the schema", key)
			}
		}
		for key := range props {
			if !seen[key] {
				t.Errorf("schema property %q is not a Spec field", key)
			}
		}
	})

	t.Run("platforms", func(t *testing.T) {
		var want []string
		for _, p := range platforms {
			want = append(want, p.Suffix)
		}
		if got := props["platforms"].PropertyNames.Enum; !slices.Equal(got, want) {
			t.Errorf("schema platforms enum = %v, want %v", got, want)
		}
	})
}

// constraints extracts the lines between version and the first download block.
func constraints(t *testing.T, files []File) string {
	t.Helper()
	got, err := renderFormula(Formula{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(got, "  version \"\"\n")
	header, _, _ := strings.Cut(rest, "  if ")
	return strings.TrimSpace(header)
}

func TestRenderConstraints(t *testing.T) {
	darwinArm, darwinIntel := File{Platform: platforms[0]}, File{Platform: platforms[1]}
	linuxIntel, linuxArm := File{Platform: platforms[2]}, File{Platform: platforms[3]}
	for name, tc := range map[string]struct {
		files []File
		want  string
	}{
		"all four":        {[]File{darwinArm, darwinIntel, linuxIntel, linuxArm}, ""},
		"macos only":      {[]File{darwinArm, darwinIntel}, "depends_on :macos"},
		"linux only":      {[]File{linuxIntel, linuxArm}, "depends_on :linux"},
		"no darwin intel": {[]File{darwinArm, linuxIntel, linuxArm}, "on_macos do\n    depends_on arch: :arm64\n  end"},
		"no darwin arm":   {[]File{darwinIntel, linuxIntel, linuxArm}, "on_macos do\n    depends_on arch: :intel\n  end"},
		"no linux arm":    {[]File{darwinArm, darwinIntel, linuxIntel}, "on_linux do\n    depends_on arch: :intel\n  end"},
		"one macos file":  {[]File{darwinArm}, "depends_on :macos\n  on_macos do\n    depends_on arch: :arm64\n  end"},
		"one linux file":  {[]File{linuxIntel}, "depends_on :linux\n  on_linux do\n    depends_on arch: :intel\n  end"},
		"arm only":        {[]File{darwinArm, linuxArm}, "on_macos do\n    depends_on arch: :arm64\n  end\n  on_linux do\n    depends_on arch: :arm64\n  end"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := constraints(t, tc.files); got != tc.want {
				t.Errorf("constraints = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunners(t *testing.T) {
	tests := map[string]struct {
		platforms []string
		want      []string
	}{
		"both":       {[]string{"darwin-arm64", "linux-amd64"}, []string{"macos-latest", "ubuntu-latest"}},
		"mac only":   {[]string{"darwin-arm64", "darwin-amd64"}, []string{"macos-latest"}},
		"linux only": {[]string{"linux-arm64"}, []string{"ubuntu-latest"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			spec := Spec{Platforms: map[string]string{}}
			for _, p := range tt.platforms {
				spec.Platforms[p] = "asset"
			}
			if got := spec.runners(); !slices.Equal(got, tt.want) {
				t.Errorf("runners() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatrix(t *testing.T) {
	b, err := json.Marshal(matrix(names()))
	if err != nil {
		t.Fatal(err)
	}
	// The workflow reads matrix.formula and matrix.os.
	var jobs []map[string]string
	if err := json.Unmarshal(b, &jobs); err != nil {
		t.Fatal(err)
	}

	got := map[string][]string{}
	for _, job := range jobs {
		got[job["formula"]] = append(got[job["formula"]], job["os"])
	}
	want := map[string][]string{}
	for name, spec := range specs {
		want[name] = spec.runners()
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("matrix = %v, want %v", got, want)
	}
}

func TestMatrixSelection(t *testing.T) {
	all := matrix(names())
	for _, selection := range [][]string{
		{"git-get", "unregistered", "git-get"},
		{"unregistered"},
		nil,
	} {
		want := []testJob{}
		for _, job := range all {
			if slices.Contains(selection, job.Formula) {
				want = append(want, job)
			}
		}
		if got := matrix(selection); !reflect.DeepEqual(got, want) {
			t.Errorf("matrix(%v) = %v, want %v", selection, got, want)
		}
	}
}

func TestMatrixFiles(t *testing.T) {
	for _, tt := range []struct {
		files string
		want  []testJob
	}{
		{`["Formula/git-get.rb","Formula/trash.rb"]`, matrix([]string{"git-get"})},
		{`[]`, []testJob{}},
	} {
		got, err := matrixFiles(tt.files)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("matrixFiles(%s) = %v, %v; want %v", tt.files, got, err, tt.want)
		}
	}
	if _, err := matrixFiles("invalid JSON"); err == nil {
		t.Error("matrixFiles accepted invalid JSON")
	}
}
