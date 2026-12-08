// Package assets carries the parts of this tool that are not the binary.
//
// A release binary used to be unable to produce either of them. The egress
// sidecar could only be built by `make proxy-image` from a checkout, and it
// is mandatory for every filtered run; the language plugins were written
// only by v1's installer, so a machine with just this tool detected nothing
// and scaffolded nothing. Both were invisible during development, because a
// developer always has the repository.
//
// Embedding them means the binary is the whole product. It also makes
// version skew detectable: the sidecar image is labelled with the hash of
// the source it was built from, so an image built by an older binary can be
// recognized rather than trusted.
package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Languages are the language plugins, installed into ~/.dev-envs/languages.
//
//go:embed all:languages
var Languages embed.FS

// ProxySource is everything `docker build` needs to produce the sidecar:
// the module, its source, and the Dockerfile. The build runs inside a
// golang image, so the host needs no toolchain and no checkout.
//
//go:embed all:cmd all:internal go.mod go.sum Dockerfile.proxy
var ProxySource embed.FS

// SourceHash identifies the sidecar source this binary carries.
//
// It is the version marker for the image: two binaries built from the same
// source agree, and a binary whose proxy has changed does not accept an
// image built before the change. Names and contents both feed it, so a
// file that is added or removed counts as a change.
func SourceHash() string {
	sum := sha256.New()
	paths := sortedPaths(ProxySource)
	for _, p := range paths {
		b, err := ProxySource.ReadFile(p)
		if err != nil {
			continue
		}
		sum.Write([]byte(p))
		sum.Write([]byte{0})
		sum.Write(b)
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

// LanguagesHash identifies the plugin set this binary carries, so a stale
// installation can be reported rather than assumed current.
func LanguagesHash() string {
	sum := sha256.New()
	for _, p := range sortedPaths(Languages) {
		b, err := Languages.ReadFile(p)
		if err != nil {
			continue
		}
		sum.Write([]byte(p))
		sum.Write([]byte{0})
		sum.Write(b)
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

func sortedPaths(fsys embed.FS) []string {
	var out []string
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		out = append(out, p)
		return nil
	})
	sort.Strings(out)
	return out
}

// WriteProxySource materializes the sidecar's build context into dir.
func WriteProxySource(dir string) error {
	return writeAll(ProxySource, ".", dir)
}

// PluginDrift: content alone cannot say which side is newer, so a file that
// differs is an older release's or the user's edit.
type PluginDrift struct {
	Name    string
	Missing bool
	Differ  []string
	// Shadow are installed files that hide a carried "<name>.tmpl":
	// scaffolding reads the literal name first, so a stale one wins.
	Shadow []string
}

// LanguageDrift omits plugins that match and plugins the binary does not carry.
func LanguageDrift(dir string) []PluginDrift {
	byName := map[string]*PluginDrift{}
	var order []string
	for _, p := range sortedPaths(Languages) {
		name, rel, ok := strings.Cut(strings.TrimPrefix(p, "languages/"), "/")
		if !ok {
			continue
		}
		d := byName[name]
		if d == nil {
			d = &PluginDrift{Name: name}
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				d.Missing = true
			}
			byName[name] = d
			order = append(order, name)
		}
		if d.Missing {
			continue
		}
		want, err := Languages.ReadFile(p)
		if err != nil {
			continue
		}
		got, err := os.ReadFile(filepath.Join(dir, name, filepath.FromSlash(rel)))
		if err != nil || string(got) != string(want) {
			d.Differ = append(d.Differ, rel)
		}
		if literal, ok := strings.CutSuffix(rel, ".tmpl"); ok {
			if _, err := os.Lstat(filepath.Join(dir, name, filepath.FromSlash(literal))); err == nil {
				d.Shadow = append(d.Shadow, literal)
			}
		}
	}
	var out []PluginDrift
	for _, name := range order {
		d := byName[name]
		if d.Missing || len(d.Differ) > 0 || len(d.Shadow) > 0 {
			out = append(out, *d)
		}
	}
	return out
}

// WriteLanguages installs the plugin set into dir.
//
// Existing files are left alone unless force is set: a user may have edited
// a plugin, and silently reverting that would be the tool overwriting work
// it did not create. The returned list is what was written.
func WriteLanguages(dir string, force bool) ([]string, error) {
	var written []string
	err := fs.WalkDir(Languages, "languages", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "languages/")
		target := filepath.Join(dir, rel)
		if !force {
			if _, statErr := os.Stat(target); statErr == nil {
				return nil
			}
		}
		b, err := Languages.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, b, 0o644); err != nil {
			return err
		}
		written = append(written, rel)
		if literal, ok := strings.CutSuffix(target, ".tmpl"); ok && force {
			if info, err := os.Lstat(literal); err == nil && !info.IsDir() {
				if err := os.Remove(literal); err != nil {
					return err
				}
				written = append(written, strings.TrimSuffix(rel, ".tmpl")+" (removed)")
			}
		}
		return nil
	})
	return written, err
}

func writeAll(fsys embed.FS, root, dir string) error {
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := fsys.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
