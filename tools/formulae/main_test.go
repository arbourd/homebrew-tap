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
	plat := map[string]string{"darwin-arm64": "a", "darwin-amd64": "a"}
	ok := Spec{Source: "github", Repo: "o/n", Homepage: "h", Platforms: plat, Desc: "d", Install: []string{"i"}, Test: "t"}
	if err := ok.validate(); err != nil {
		t.Fatalf("validate() error: %v", err)
	}
	// A tool without a macOS Intel build is valid.
	okSingle := Spec{Source: "github", Repo: "o/n", Homepage: "h", Platforms: map[string]string{"darwin-arm64": "a", "linux-amd64": "b", "linux-arm64": "c"}, Desc: "d", Install: []string{"i"}, Test: "t"}
	if err := okSingle.validate(); err != nil {
		t.Fatalf("validate() single arch error: %v", err)
	}
	okGo := Spec{Source: "go", Platforms: plat, Homepage: "h", ReleaseNotes: "n#{version}", Desc: "d", Install: []string{"i"}, Test: "t"}
	if err := okGo.validate(); err != nil {
		t.Fatalf("validate() error: %v", err)
	}
	for name, bad := range map[string]Spec{
		"no source":       {Repo: "o/n", Homepage: "h", Platforms: plat, Desc: "d", Install: []string{"i"}, Test: "t"},
		"source":          {Source: "gitlab", Repo: "o/n", Desc: "d", Install: []string{"i"}, Test: "t"},
		"go with repo":    {Source: "go", Platforms: plat, Repo: "o/n", Homepage: "h", ReleaseNotes: "n#{version}", Desc: "d", Install: []string{"i"}, Test: "t"},
		"release_notes":   {Source: "github", Repo: "o/n", Homepage: "h", Platforms: plat, ReleaseNotes: "https://x/notes", Desc: "d", Install: []string{"i"}, Test: "t"},
		"go no notes":     {Source: "go", Platforms: plat, Homepage: "h", Desc: "d", Install: []string{"i"}, Test: "t"},
		"go conflicts":    {Source: "go", Platforms: plat, Homepage: "h", ReleaseNotes: "n#{version}", Conflicts: []string{"x"}, Desc: "d", Install: []string{"i"}, Test: "t"},
		"go no platforms": {Source: "go", Homepage: "h", ReleaseNotes: "n#{version}", Desc: "d", Install: []string{"i"}, Test: "t"},
		"no homepage":     {Source: "github", Repo: "o/n", Platforms: plat, Desc: "d", Install: []string{"i"}, Test: "t"},
		"go no homepage":  {Source: "go", Platforms: plat, ReleaseNotes: "n#{version}", Desc: "d", Install: []string{"i"}, Test: "t"},
		"no platforms":    {Source: "github", Repo: "o/n", Homepage: "h", Desc: "d", Install: []string{"i"}, Test: "t"},
		"bad platform":    {Source: "github", Repo: "o/n", Homepage: "h", Platforms: map[string]string{"plan9-amd64": "a"}, Desc: "d", Install: []string{"i"}, Test: "t"},
		"empty asset":     {Source: "github", Repo: "o/n", Homepage: "h", Platforms: map[string]string{"darwin-arm64": ""}, Desc: "d", Install: []string{"i"}, Test: "t"},
		"asset path":      {Source: "github", Repo: "o/n", Homepage: "h", Platforms: map[string]string{"darwin-arm64": "x/a"}, Desc: "d", Install: []string{"i"}, Test: "t"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := bad.validate(); err == nil {
				t.Error("validate() error = nil")
			}
		})
	}
	for field, bad := range map[string]Spec{
		"repo":    {Source: "github", Repo: "n", Homepage: "h", Platforms: plat, Desc: "d", Install: []string{"i"}, Test: "t"},
		"desc":    {Source: "github", Repo: "o/n", Homepage: "h", Platforms: plat, Install: []string{"i"}, Test: "t"},
		"install": {Source: "github", Repo: "o/n", Homepage: "h", Platforms: plat, Desc: "d", Test: "t"},
		"test":    {Source: "github", Repo: "o/n", Homepage: "h", Platforms: plat, Desc: "d", Install: []string{"i"}},
	} {
		t.Run("no "+field, func(t *testing.T) {
			if err := bad.validate(); err == nil || !strings.Contains(err.Error(), field) {
				t.Errorf("validate() error = %v, want one naming %s", err, field)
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

// schemaValidator returns a func validating YAML source against formulae.schema.json.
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

// loaderValidate runs the loadSpecs path on YAML source.
func loaderValidate(src string) error {
	_, err := parseSpecs([]byte(src))
	return err
}

// The loader must reach the same verdict as the schema, so editors and load-time panics agree.
func TestSchemaLoaderAgree(t *testing.T) {
	schema := schemaValidator(t)
	const plat = "  platforms: {darwin-arm64: a, darwin-amd64: a, linux-amd64: a, linux-arm64: a}\n"
	const base = "  homepage: h\n  desc: d\n  install: [i]\n  test: t\n"
	const gh = "  source: github\n  repo: o/n\n" + base
	const goBase = "  source: go\n  release_notes: n#{version}\n" + base
	const goPlat = "  platforms: {darwin-arm64: a, darwin-amd64: a}\n"

	cases := map[string]struct {
		src string
		ok  bool
	}{
		"github":              {"a:\n" + gh + plat, true},
		"go":                  {"a:\n" + goBase + goPlat, true},
		"linux only":          {"a:\n" + gh + "  platforms: {linux-amd64: a, linux-arm64: a}\n", true},
		"single arch":         {"a:\n" + gh + "  platforms: {darwin-arm64: a}\n", true},
		"hyphen name":         {"a-b1:\n" + gh + plat, true},
		"empty install line":  {"a:\n" + strings.Replace(gh, "[i]", "['']", 1) + plat, false},
		"digit name":          {"1a:\n" + gh + plat, false},
		"upper name":          {"A:\n" + gh + plat, false},
		"double hyphen name":  {"a--b:\n" + gh + plat, false},
		"trailing hyphen":     {"a-:\n" + gh + plat, false},
		"repo no slash":       {"a:\n" + strings.Replace(gh, "o/n", "n", 1) + plat, false},
		"repo trailing slash": {"a:\n" + strings.Replace(gh, "o/n", "o/n/", 1) + plat, false},
		"repo leading slash":  {"a:\n" + strings.Replace(gh, "o/n", "/o/n", 1) + plat, false},
		"repo extra segment":  {"a:\n" + strings.Replace(gh, "o/n", "o/n/x", 1) + plat, false},
		"asset with slash":    {"a:\n" + gh + "  platforms: {darwin-arm64: x/a}\n", false},
		"go with conflicts":   {"a:\n" + goBase + goPlat + "  conflicts: [b]\n", false},
		"go no release_notes": {"a:\n  source: go\n" + base + goPlat, false},
		"unknown platform":    {"a:\n" + gh + "  platforms: {plan9-amd64: a}\n", false},
		"unknown key":         {"a:\n" + gh + plat + "  extra: x\n", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := schema(c.src) == nil; got != c.ok {
				t.Errorf("schema accepts = %v, want %v", got, c.ok)
			}
			if got := loaderValidate(c.src) == nil; got != c.ok {
				t.Errorf("loader accepts = %v, want %v", got, c.ok)
			}
		})
	}
}

func TestSchema(t *testing.T) {
	b, err := os.ReadFile("formulae.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	validate := schemaValidator(t)

	t.Run("formulae.yaml", func(t *testing.T) {
		if err := validate(string(specsYAML)); err != nil {
			t.Errorf("does not match schema: %v", err)
		}
	})

	// The schema must reject what Spec.validate and class() reject, or editors miss errors that panic at load.
	t.Run("rejects", func(t *testing.T) {
		const platforms = "  platforms: {darwin-arm64: a, darwin-amd64: a, linux-amd64: a, linux-arm64: a}\n"
		const base = "  source: github\n  repo: o/n\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n"
		for name, src := range map[string]string{
			"empty desc":       "a:\n  source: github\n  repo: o/n\n  homepage: h\n  desc: ''\n  install: [i]\n  test: t\n" + platforms,
			"empty test":       "a:\n  source: github\n  repo: o/n\n  homepage: h\n  desc: d\n  install: [i]\n  test: ''\n" + platforms,
			"empty install":    "a:\n  source: github\n  repo: o/n\n  homepage: h\n  desc: d\n  install: ['']\n  test: t\n" + platforms,
			"bad repo":         "a:\n  source: github\n  repo: n\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n" + platforms,
			"bad name":         "git--get:\n" + base + platforms,
			"no platforms":     "a:\n" + base,
			"empty platforms":  "a:\n" + base + "  platforms: {}\n",
			"empty asset":      "a:\n" + base + "  platforms: {darwin-arm64: ''}\n",
			"asset path":       "a:\n" + base + "  platforms: {darwin-arm64: x/a}\n",
			"go with repo":     "a:\n  source: go\n  repo: o/n\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n  release_notes: n#{version}\n",
			"go no notes":      "a:\n  source: go\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n",
			"go conflicts":     "a:\n  source: go\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  homepage: h\n  release_notes: n#{version}\n  conflicts: [x]\n  desc: d\n  install: [i]\n  test: t\n",
			"no homepage":      "a:\n  source: github\n  repo: o/n\n  desc: d\n  install: [i]\n  test: t\n" + platforms,
			"go no homepage":   "a:\n  source: go\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  desc: d\n  install: [i]\n  test: t\n",
			"notes no version": "a:\n" + base + platforms + "  release_notes: https://x/notes\n",
			"go no platforms":  "a:\n  source: go\n  homepage: h\n  release_notes: n#{version}\n  desc: d\n  install: [i]\n  test: t\n",
			"no source":        "a:\n  repo: o/n\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n" + platforms,
			"empty source":     "a:\n  source: ''\n  repo: o/n\n  homepage: h\n  desc: d\n  install: [i]\n  test: t\n" + platforms,
			"no repo":          "a:\n  source: github\n  homepage: h\n" + platforms + "  desc: d\n  install: [i]\n  test: t\n",
			"unknown platform": "a:\n" + base + "  platforms: {darwin-arm64: a, plan9-amd64: a}\n",
		} {
			t.Run(name, func(t *testing.T) {
				if validate(src) == nil {
					t.Error("schema accepted invalid entry")
				}
			})
		}
		for name, src := range map[string]string{
			"go":              "a:\n  source: go\n  platforms: {darwin-arm64: a, darwin-amd64: a}\n  homepage: h\n  release_notes: n#{version}\n  desc: d\n  install: [i]\n  test: t\n",
			"all platforms":   "a:\n" + base + platforms,
			"linux only":      "a:\n" + base + "  platforms: {linux-amd64: a, linux-arm64: a}\n",
			"no darwin intel": "a:\n" + base + "  platforms: {darwin-arm64: a, linux-amd64: a, linux-arm64: a}\n",
			"one platform":    "a:\n" + base + "  platforms: {darwin-arm64: a}\n",
			"macos only":      "a:\n" + base + "  platforms: {darwin-arm64: a, darwin-amd64: a}\n",
		} {
			t.Run(name, func(t *testing.T) {
				if err := validate(src); err != nil {
					t.Errorf("schema rejected valid entry: %v", err)
				}
			})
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

	// Spec fields and schema properties must match in both directions.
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

// constraints returns the lines Homebrew constraints render between version and the first url block.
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
	b, err := json.Marshal(matrix())
	if err != nil {
		t.Fatal(err)
	}
	// Decoding into maps checks the JSON keys the workflow reads as matrix.formula and matrix.os.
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
	for _, selection := range [][]string{
		{"git-get", "unregistered", "git-get"},
		{"unregistered"},
	} {
		want := []testJob{}
		for _, job := range matrix() {
			if slices.Contains(selection, job.Formula) {
				want = append(want, job)
			}
		}
		if got := matrix(selection...); !reflect.DeepEqual(got, want) {
			t.Errorf("matrix(%v) = %v, want %v", selection, got, want)
		}
	}
}

func TestMatrixFiles(t *testing.T) {
	for _, tt := range []struct {
		files string
		want  []testJob
	}{
		{`["Formula/git-get.rb","Formula/trash.rb"]`, matrix("git-get")},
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
