package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwing/isolated-dev/internal/langs"
)

// plugin writes a language plugin with the given scaffolding files.
func plugin(t *testing.T, decl string, files map[string]string) *langs.Language {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "language.yaml"), []byte(decl), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, err := langs.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	l, ok := set.Get("demo")
	if !ok {
		t.Fatalf("plugin did not load: %v", set.Notes)
	}
	return l
}

const decl = `name: demo
versions: ["1.0", "2.0"]
detection:
  files: [demo.toml]
files:
  scaffolding: [demo.toml, "src/main.demo", .gitignore]
`

func TestScaffoldWritesNestedFilesWithSubstitutions(t *testing.T) {
	l := plugin(t, decl, map[string]string{
		"demo.toml":     "name = \"{{PROJECT_NAME}}\"\nversion = \"{{VERSION}}\"\n",
		"src/main.demo": "print(\"hello from {{PROJECT_NAME}}\")\n",
		".gitignore":    "/build\n",
	})
	dir := t.TempDir()

	plan, err := Build(l, dir, Vars{ProjectName: "my-app", Version: "2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(false); err != nil {
		t.Fatal(err)
	}

	body, err := os.ReadFile(filepath.Join(dir, "demo.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `name = "my-app"`) ||
		!strings.Contains(string(body), `version = "2.0"`) {
		t.Fatalf("substitutions not applied:\n%s", body)
	}
	// Scaffolding may nest, e.g. src/main.rs.
	if _, err := os.Stat(filepath.Join(dir, "src", "main.demo")); err != nil {
		t.Errorf("nested file not created: %v", err)
	}
}

func TestScaffoldRefusesToOverwrite(t *testing.T) {
	// Scaffolding into a directory that already has work in it is far more
	// often a mistake than an intention, and it is unrecoverable.
	l := plugin(t, decl, map[string]string{"demo.toml": "new\n"})
	dir := t.TempDir()
	existing := filepath.Join(dir, "demo.toml")
	if err := os.WriteFile(existing, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := Build(l, dir, Vars{ProjectName: "x", Version: "1.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Conflicts) != 1 {
		t.Fatalf("conflicts = %v", plan.Conflicts)
	}
	if err := plan.Apply(false); err == nil {
		t.Fatal("overwrote an existing file")
	}
	body, _ := os.ReadFile(existing)
	if string(body) != "mine\n" {
		t.Fatalf("file was modified anyway: %q", body)
	}

	if err := plan.Apply(true); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(existing); string(body) != "new\n" {
		t.Errorf("--force did not overwrite: %q", body)
	}
}

func TestNothingIsWrittenWhenAnythingConflicts(t *testing.T) {
	// The plan is computed before anything is written, so a conflict stops
	// the whole operation rather than half of it.
	l := plugin(t, decl, map[string]string{
		"demo.toml":     "a\n",
		"src/main.demo": "b\n",
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.toml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, _ := Build(l, dir, Vars{ProjectName: "x", Version: "1.0"})
	_ = plan.Apply(false)

	if _, err := os.Stat(filepath.Join(dir, "src", "main.demo")); err == nil {
		t.Error("a partial scaffold was written despite the conflict")
	}
}

func TestDeclaredButMissingFilesAreReportedNotInvented(t *testing.T) {
	// Content this tool made up would be a surprise attributed to the
	// plugin.
	l := plugin(t, decl, map[string]string{"demo.toml": "a\n"})
	plan, err := Build(l, t.TempDir(), Vars{ProjectName: "x", Version: "1.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Missing) != 2 {
		t.Fatalf("missing = %v, want the two files the plugin did not ship", plan.Missing)
	}
	if len(plan.Files) != 1 {
		t.Fatalf("files = %v", plan.Paths())
	}
}

func TestPluginWithNoScaffoldingIsAnError(t *testing.T) {
	l := plugin(t, "name: demo\nversions: [\"1\"]\ndetection:\n  files: [x]\n", nil)
	if _, err := Build(l, t.TempDir(), Vars{}); err == nil {
		t.Fatal("a plugin with nothing to scaffold produced a plan")
	}
}

func TestShippedPluginsUseOnlySubstitutedPlaceholders(t *testing.T) {
	// A placeholder the renderer does not know survives into the project the
	// user just created: `dev new golang` wrote a go.mod saying
	// `go {{GO_VERSION}}`, which is not a version and does not build. v1's
	// bash substituted that name; nothing in v2 does, and the plugin
	// README documented it as available for years afterwards.
	set, err := langs.Load("../../languages")
	if err != nil {
		t.Fatal(err)
	}
	if set.Len() == 0 {
		t.Fatal("no shipped plugins loaded; this guard would pass vacuously")
	}

	for _, l := range set.All() {
		t.Run(l.Name, func(t *testing.T) {
			plan, err := Build(l, t.TempDir(), Vars{
				ProjectName: "demo", Version: l.DefaultVersion(),
			})
			if err != nil {
				t.Fatal(err)
			}
			bodies := map[string]string{}
			for _, f := range plan.Files {
				bodies[f.Path] = f.Body
			}
			raw, err := os.ReadFile(l.DockerfileTemplate())
			if err != nil {
				t.Fatal(err)
			}
			bodies[filepath.Base(l.DockerfileTemplate())] = langs.RenderDockerfile(
				string(raw), langs.TemplateVars{ProjectName: "demo", Version: l.DefaultVersion()})

			for name, body := range bodies {
				if i := strings.Index(body, "{{"); i >= 0 {
					end := strings.Index(body[i:], "}}")
					if end < 0 {
						end = len(body) - i
					}
					t.Errorf("%s keeps %s, which nothing substitutes",
						name, body[i:i+end+2])
				}
			}
		})
	}
}

// A plugin cannot always ship the filename it scaffolds: a directory
// holding a go.mod is a nested module, which the toolchain excludes from
// the parent — and therefore from the binary's embedded copy of the
// plugins. The golang plugin shipped without its go.mod and main.go for
// exactly that reason, and nothing reported it.
func TestScaffoldAcceptsATmplSuffixOnThePluginsCopy(t *testing.T) {
	l := plugin(t, `name: demo
versions: ["1.25"]
detection:
  files: [go.mod]
files:
  scaffolding: [go.mod]
`, map[string]string{"go.mod.tmpl": "module {{PROJECT_NAME}}\n\ngo {{VERSION}}\n"})

	plan, err := Build(l, t.TempDir(), Vars{ProjectName: "demo", Version: "1.25"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Missing) != 0 {
		t.Fatalf("reported missing: %v", plan.Missing)
	}
	if len(plan.Files) != 1 || plan.Files[0].Path != "go.mod" {
		t.Fatalf("plan = %+v, want one file written as go.mod", plan.Files)
	}
	if plan.Files[0].Body != "module demo\n\ngo 1.25\n" {
		t.Fatalf("body = %q", plan.Files[0].Body)
	}
}

func TestADirectoryNamedLikeTheFileFallsBackToTheTmpl(t *testing.T) {
	l := plugin(t, `name: demo
versions: ["1.25"]
detection:
  files: [go.mod]
files:
  scaffolding: [go.mod]
`, map[string]string{"go.mod.tmpl": "module {{PROJECT_NAME}}\n"})
	if err := os.MkdirAll(filepath.Join(l.Dir, "go.mod"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err := Build(l, t.TempDir(), Vars{ProjectName: "demo", Version: "1.25"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 1 || plan.Files[0].Body != "module demo\n" {
		t.Fatalf("plan = %+v", plan.Files)
	}
}

func TestALiteralFileWinsOverItsTmpl(t *testing.T) {
	l := plugin(t, `name: demo
versions: ["1.25"]
detection:
  files: [go.mod]
files:
  scaffolding: [go.mod]
`, map[string]string{"go.mod": "literal\n", "go.mod.tmpl": "template\n"})
	plan, err := Build(l, t.TempDir(), Vars{ProjectName: "demo", Version: "1.25"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 1 || plan.Files[0].Body != "literal\n" {
		t.Fatalf("plan = %+v", plan.Files)
	}
}
