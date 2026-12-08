package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installedHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	if err := h.run(t, "languages", "install"); err != nil {
		t.Fatal(err)
	}
	h.stdout.Reset()
	return h
}

func TestLanguagesNamesAPluginOlderThanTheBinary(t *testing.T) {
	h := installedHarness(t)
	if err := h.run(t, "languages"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.stdout.String(), "differ") {
		t.Fatalf("a fresh install reported drift:\n%s", h.stdout)
	}

	h.stdout.Reset()
	if err := os.WriteFile(filepath.Join(h.paths.Languages, "rust", "Dockerfile.template"),
		[]byte("FROM rust:1.75\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.run(t, "languages"); err != nil {
		t.Fatal(err)
	}
	out := h.stdout.String()
	for _, want := range []string{"differs: Dockerfile.template", "dev languages install --force"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "differs:") && !strings.Contains(line, "rust") {
			t.Errorf("drift attributed to the wrong plugin: %q", line)
		}
	}
}

func TestLanguagesNamesAStaleFileThatHidesATemplate(t *testing.T) {
	h := installedHarness(t)
	if err := os.WriteFile(filepath.Join(h.paths.Languages, "golang", "go.mod"),
		[]byte("module old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.run(t, "languages"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "stale go.mod hide this binary's .tmpl") {
		t.Fatalf("output:\n%s", h.stdout)
	}
}

func TestLanguagesOffersInstallForAMissingPlugin(t *testing.T) {
	h := installedHarness(t)
	if err := os.RemoveAll(filepath.Join(h.paths.Languages, "rust")); err != nil {
		t.Fatal(err)
	}
	if err := h.run(t, "languages"); err != nil {
		t.Fatal(err)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "not installed") || strings.Contains(out, "--force") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestDoctorReportsPluginDrift(t *testing.T) {
	h := installedHarness(t)
	if err := os.WriteFile(filepath.Join(h.paths.Languages, "rust", "language.yaml"),
		[]byte("name: rust\nversions: [\"1.75\"]\ndetection:\n  files: [Cargo.toml]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = h.run(t, "doctor")
	if !strings.Contains(h.stdout.String(), "rust differ from this binary's copies") {
		t.Fatalf("doctor output:\n%s", h.stdout)
	}
}
