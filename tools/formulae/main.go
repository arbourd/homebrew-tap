// Command formulae generates Homebrew formulae from the latest releases of projects in formulae.yaml.
//
// Usage:
//
//	formulae <name>                    print the formula for <name>
//	formulae --list                    print every name as a JSON array
//	formulae --matrix                  print the CI formula and runner pairs as a JSON array
//	formulae --matrix-files <json>     print the CI pairs for a JSON array of formula file paths
//	formulae --notes <name> <version>  print the release notes URL for <version>
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"
)

// Spec is a formula entry in formulae.yaml.
type Spec struct {
	Source   string `yaml:"source"`
	Repo     string `yaml:"repo"`
	Desc     string `yaml:"desc"`
	Homepage string `yaml:"homepage"`
	// TagPrefix defaults to "v". An empty string means bare tags.
	TagPrefix *string `yaml:"tag_prefix"`
	// VersionSuffix accepts tags with a suffix such as v1.2.3-fork.1.
	VersionSuffix bool `yaml:"version_suffix"`
	// ReleaseNotes is the PR link template and must contain #{version}.
	ReleaseNotes string       `yaml:"release_notes"`
	Deprecate    *Deprecation `yaml:"deprecate"`
	Conflicts    []string     `yaml:"conflicts"`
	// Platforms maps supported OS/arch keys such as darwin-arm64 to filenames that may contain #{version}.
	Platforms map[string]string `yaml:"platforms"`
	Install   []string          `yaml:"install"`
	Test      string            `yaml:"test"`
}

// Deprecation renders as deprecate!. Brew prints "deprecated because it <Because>".
type Deprecation struct {
	Date    string `yaml:"date"`
	Because string `yaml:"because"`
	// Replacement is the formula users should switch to.
	Replacement string `yaml:"replacement"`
}

func (d Deprecation) validate() error {
	if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
		return fmt.Errorf("deprecate date %q must be YYYY-MM-DD", d.Date)
	}
	// Brew style rejects these reasons.
	if d.Because == "" || strings.HasPrefix(d.Because, "it ") || strings.TrimRight(d.Because, ".!?") != d.Because {
		return fmt.Errorf("deprecate because %q must be non-empty, not start with \"it \" and not end with punctuation", d.Because)
	}
	return nil
}

func (s Spec) tagPrefix() string {
	if s.TagPrefix == nil {
		return "v"
	}
	return *s.TagPrefix
}

// Platform is a release target keyed by OS and architecture.
type Platform struct {
	Suffix    string
	Condition string
	Mac       bool
}

// This order determines the order of download blocks in the formula.
var platforms = []Platform{
	{"darwin-arm64", "OS.mac? && Hardware::CPU.arm?", true},
	{"darwin-amd64", "OS.mac? && Hardware::CPU.intel?", true},
	{"linux-amd64", "OS.linux? && Hardware::CPU.intel?", false},
	{"linux-arm64", "OS.linux? && Hardware::CPU.arm? && Hardware::CPU.is_64_bit?", false},
}

type File struct {
	SHA256   string
	Platform Platform
	URL      string
}

type Formula struct {
	Spec
	Class   string
	Version string
	Files   []File
}

func (f Formula) MacOnly() bool {
	return !slices.ContainsFunc(f.Files, func(file File) bool { return !file.Platform.Mac })
}

func (f Formula) LinuxOnly() bool {
	return !slices.ContainsFunc(f.Files, func(file File) bool { return file.Platform.Mac })
}

func (f Formula) archOnly(mac bool) string {
	var only []File
	for _, file := range f.Files {
		if file.Platform.Mac == mac {
			only = append(only, file)
		}
	}
	if len(only) != 1 {
		return ""
	}
	if strings.HasSuffix(only[0].Platform.Suffix, "arm64") {
		return "arm64"
	}
	return "intel"
}

// MacArch returns the single supported macOS arch, or "".
func (f Formula) MacArch() string { return f.archOnly(true) }

// LinuxArch returns the single supported Linux arch, or "".
func (f Formula) LinuxArch() string { return f.archOnly(false) }

func (s Spec) runners() []string {
	var mac, linux bool
	for _, p := range platforms {
		if _, ok := s.Platforms[p.Suffix]; ok {
			mac = mac || p.Mac
			linux = linux || !p.Mac
		}
	}

	var runners []string
	if mac {
		runners = append(runners, "macos-latest")
	}
	if linux {
		runners = append(runners, "ubuntu-latest")
	}
	return runners
}

const (
	requestTimeout = 10 * time.Second
	maxAttempts    = 3
)

// Tests set retryDelay to zero to skip waiting.
var retryDelay = time.Second

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

//go:embed formulae.yaml
var specsYAML []byte

var specs = loadSpecs()

func loadSpecs() map[string]Spec {
	m, err := parseSpecs(specsYAML)
	if err != nil {
		panic(err)
	}
	return m
}

func parseSpecs(src []byte) (map[string]Spec, error) {
	var m map[string]Spec
	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("cannot parse formulae.yaml: %w", err)
	}
	for name, spec := range m {
		if !nameRe.MatchString(name) {
			return nil, fmt.Errorf("formulae.yaml: %s: name must start with a letter and be lowercase words joined by single hyphens", name)
		}
		if err := spec.validate(); err != nil {
			return nil, fmt.Errorf("formulae.yaml: %s: %w", name, err)
		}
		if spec.ReleaseNotes == "" {
			spec.ReleaseNotes = "https://github.com/" + spec.Repo + "/releases/tag/" + spec.tagPrefix() + "#{version}"
			m[name] = spec
		}
	}
	return m, nil
}

// nameRe matches the schema's propertyNames pattern.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// repoRe matches the schema's repo pattern.
var repoRe = regexp.MustCompile(`^[^/]+/[^/]+$`)

func (s Spec) validate() error {
	switch {
	case s.Source != "github" && s.Source != "go":
		return fmt.Errorf("source must be github or go, got %q", s.Source)
	case s.Source == "go" && (s.Repo != "" || s.Conflicts != nil || s.TagPrefix != nil || s.VersionSuffix):
		return errors.New("repo, tag_prefix, version_suffix and conflicts do not apply to source go")
	case s.Homepage == "":
		return errors.New("homepage is required")
	case s.Source == "go" && s.ReleaseNotes == "":
		return errors.New("release_notes is required for source go")
	case s.ReleaseNotes != "" && !strings.Contains(s.ReleaseNotes, "#{version}"):
		return errors.New("release_notes must contain #{version}")
	case s.Source == "github" && !repoRe.MatchString(s.Repo):
		return fmt.Errorf("repo %q must be owner/name", s.Repo)
	case s.Desc == "":
		return errors.New("desc is required")
	case len(s.Install) == 0:
		return errors.New("install is required")
	case s.Test == "":
		return errors.New("test is required")
	case slices.Contains(s.Install, ""):
		return errors.New("install lines must not be empty")
	case len(s.Platforms) == 0:
		return errors.New("platforms is required")
	}
	if s.Deprecate != nil {
		if err := s.Deprecate.validate(); err != nil {
			return err
		}
	}
	for _, suffix := range slices.Sorted(maps.Keys(s.Platforms)) {
		if !slices.ContainsFunc(platforms, func(p Platform) bool { return p.Suffix == suffix }) {
			return fmt.Errorf("unknown platform %q", suffix)
		}
		if asset := s.Platforms[suffix]; asset == "" || strings.Contains(asset, "/") {
			return fmt.Errorf("platforms %s: asset %q must be a non-empty file name", suffix, asset)
		}
	}
	return nil
}

func main() {
	switch {
	case len(os.Args) == 2 && os.Args[1] == "--list":
		printJSON(names())
		return
	case len(os.Args) == 2 && os.Args[1] == "--matrix":
		printJSON(matrix(names()))
		return
	case len(os.Args) == 3 && os.Args[1] == "--matrix-files":
		jobs, err := matrixFiles(os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		printJSON(jobs)
		return
	case len(os.Args) == 4 && os.Args[1] == "--notes":
		spec, err := lookup(os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(strings.ReplaceAll(spec.ReleaseNotes, "#{version}", os.Args[3]))
		return
	case len(os.Args) != 2:
		log.Fatalf("usage: formulae <name> | --list | --matrix | --matrix-files <json> | --notes <name> <version>; names: %s", strings.Join(names(), ", "))
	}

	name := os.Args[1]
	spec, err := lookup(name)
	if err != nil {
		log.Fatal(err)
	}

	formula, err := latest(name, spec)
	if err != nil {
		log.Fatalf("cannot build %s: %v", name, err)
	}
	s, err := renderFormula(formula)
	if err != nil {
		log.Fatalf("cannot render formula: %v", err)
	}
	fmt.Print(s)
}

func lookup(name string) (Spec, error) {
	spec, ok := specs[name]
	if !ok {
		return Spec{}, fmt.Errorf("unknown formula %q; names: %s", name, strings.Join(names(), ", "))
	}
	return spec, nil
}

type testJob struct {
	Formula string `json:"formula"`
	OS      string `json:"os"`
}

// matrix skips names absent from the registry.
func matrix(selected []string) []testJob {
	jobs := []testJob{}
	for _, name := range names() {
		if !slices.Contains(selected, name) {
			continue
		}
		for _, runner := range specs[name].runners() {
			jobs = append(jobs, testJob{name, runner})
		}
	}
	return jobs
}

// matrixFiles lists the test jobs for a JSON array of Formula/<name>.rb paths.
func matrixFiles(input string) ([]testJob, error) {
	var files []string
	if err := json.Unmarshal([]byte(input), &files); err != nil {
		return nil, fmt.Errorf("invalid formula file list: %w", err)
	}
	selected := make([]string, 0, len(files))
	for _, file := range files {
		selected = append(selected, strings.TrimSuffix(path.Base(file), ".rb"))
	}
	return matrix(selected), nil
}

func printJSON(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		log.Fatal(err)
	}
}

func latest(name string, spec Spec) (Formula, error) {
	switch spec.Source {
	case "go":
		releases, err := fetchGoReleases(goDL + "?mode=json")
		if err != nil {
			return Formula{}, err
		}
		if len(releases) == 0 {
			return Formula{}, errors.New("no Go releases found")
		}
		return buildGoFormula(name, spec, releases[0])
	case "github":
		release, err := fetchRelease("https://api.github.com/repos/" + spec.Repo + "/releases/latest")
		if err != nil {
			return Formula{}, err
		}
		return buildFormula(name, spec, release)
	default:
		return Formula{}, fmt.Errorf("unknown source %q", spec.Source)
	}
}

func names() []string {
	return slices.Sorted(maps.Keys(specs))
}

// getJSON decodes the JSON at url, trying up to maxAttempts times.
func getJSON[T any](url string, header http.Header) (T, error) {
	client := &http.Client{Timeout: requestTimeout}
	for attempt := 1; ; attempt++ {
		v, err := getJSONOnce[T](client, url, header)
		if err == nil || attempt == maxAttempts {
			return v, err
		}
		log.Printf("attempt %d/%d failed: %v", attempt, maxAttempts, err)
		time.Sleep(time.Duration(attempt) * retryDelay)
	}
}

func getJSONOnce[T any](client *http.Client, url string, header http.Header) (T, error) {
	var v T
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return v, err
	}
	if header != nil {
		req.Header = header.Clone()
	}

	res, err := client.Do(req)
	if err != nil {
		return v, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return v, fmt.Errorf("GET %s: unexpected status: %s", url, res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return v, fmt.Errorf("GET %s: cannot decode JSON: %w", url, err)
	}
	return v, nil
}

// class turns a formula name into its Ruby class name: git-get -> GitGet.
func class(name string) string {
	var b strings.Builder
	for p := range strings.SplitSeq(name, "-") {
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}

func indent(n int, s string) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}
	return strings.Join(lines, "\n")
}

var formulaTmpl = template.Must(template.New("formula").Funcs(template.FuncMap{"indent": indent, "join": strings.Join}).Parse(tmpl))

func renderFormula(formula Formula) (string, error) {
	var buf strings.Builder
	if err := formulaTmpl.Execute(&buf, formula); err != nil {
		return "", err
	}
	return buf.String(), nil
}

const tmpl = `# This file was generated by tools/formulae. DO NOT EDIT.
class {{ .Class }} < Formula
  desc "{{ .Desc }}"
  homepage "{{ .Homepage }}"
  version "{{ .Version }}"
{{- with .Deprecate }}

  deprecate! date: "{{ .Date }}", because: "{{ .Because }}"{{ with .Replacement }}, replacement_formula: "{{ . }}"{{ end }}
{{- end }}
{{- if .MacOnly }}
  depends_on :macos
{{- else if .LinuxOnly }}
  depends_on :linux
{{- end }}
{{- with .MacArch }}
  on_macos do
    depends_on arch: :{{ . }}
  end
{{- end }}
{{- with .LinuxArch }}
  on_linux do
    depends_on arch: :{{ . }}
  end
{{- end }}
{{ range .Files }}
  if {{ .Platform.Condition }}
    url "{{ .URL }}"
    sha256 "{{ .SHA256 }}"
  end
{{ end }}
{{ if .Conflicts }}{{ range .Conflicts }}  conflicts_with "{{ . }}"
{{ end }}
{{ end }}  def install
{{ indent 4 (join .Install "\n") }}
  end

  test do
{{ indent 4 .Test }}
  end
end
`
