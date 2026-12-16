package assets

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func installed(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := WriteLanguages(dir, false); err != nil {
		t.Fatal(err)
	}
	return dir
}

func driftOf(t *testing.T, dir, name string) (PluginDrift, bool) {
	t.Helper()
	for _, d := range LanguageDrift(dir) {
		if d.Name == name {
			return d, true
		}
	}
	return PluginDrift{}, false
}

func TestAFreshInstallHasNoDrift(t *testing.T) {
	if got := LanguageDrift(installed(t)); len(got) != 0 {
		t.Fatalf("drift = %+v", got)
	}
}

func TestAnOlderFileIsReported(t *testing.T) {
	dir := installed(t)
	if err := os.WriteFile(filepath.Join(dir, "rust", "Dockerfile.template"), []byte("FROM old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, ok := driftOf(t, dir, "rust")
	if !ok || !slices.Equal(d.Differ, []string{"Dockerfile.template"}) || d.Missing {
		t.Fatalf("drift = %+v", d)
	}
	if _, ok := driftOf(t, dir, "node"); ok {
		t.Error("an untouched plugin was reported")
	}
}

func TestAMissingPluginIsReportedAsMissing(t *testing.T) {
	dir := installed(t)
	if err := os.RemoveAll(filepath.Join(dir, "rust")); err != nil {
		t.Fatal(err)
	}
	if d, ok := driftOf(t, dir, "rust"); !ok || !d.Missing {
		t.Fatalf("drift = %+v", d)
	}
}

func TestAPluginTheBinaryDoesNotCarryIsLeftOut(t *testing.T) {
	dir := installed(t)
	if err := os.MkdirAll(filepath.Join(dir, "zig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := driftOf(t, dir, "zig"); ok {
		t.Fatal("a user's own plugin was reported as drift")
	}
}

// The golang plugin ships go.mod.tmpl; an install from before that kept a
// literal go.mod, which scaffolding reads first.
func TestAStaleLiteralShadowingATemplateIsReportedAndForceRemovesIt(t *testing.T) {
	dir := installed(t)
	stale := filepath.Join(dir, "golang", "go.mod")
	if err := os.WriteFile(stale, []byte("module old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, ok := driftOf(t, dir, "golang")
	if !ok || !slices.Contains(d.Shadow, "go.mod") {
		t.Fatalf("drift = %+v", d)
	}
	if _, err := WriteLanguages(dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatal("an install without --force removed a file")
	}
	if _, err := WriteLanguages(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale go.mod survived --force: %v", err)
	}
	if got := LanguageDrift(dir); len(got) != 0 {
		t.Fatalf("drift after --force = %+v", got)
	}
}

func TestForceLeavesADirectoryNamedLikeATemplateAlone(t *testing.T) {
	dir := installed(t)
	d := filepath.Join(dir, "golang", "main.go")
	if err := os.MkdirAll(filepath.Join(d, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteLanguages(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "keep")); err != nil {
		t.Fatal("--force removed a directory")
	}
	if dr, ok := driftOf(t, dir, "golang"); ok {
		t.Fatalf("a directory --force cannot remove is reported as drift: %+v", dr)
	}
}

func TestALinkToADirectoryIsNeitherShadowNorRemoved(t *testing.T) {
	dir := installed(t)
	link := filepath.Join(dir, "golang", "go.mod")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if d, ok := driftOf(t, dir, "golang"); ok {
		t.Fatalf("a link to a directory is reported as a shadow: %+v", d)
	}
	if _, err := WriteLanguages(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("--force removed a link that hides nothing: %v", err)
	}
}
