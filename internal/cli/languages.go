package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	assets "github.com/mwing/isolated-dev"
	"github.com/mwing/isolated-dev/internal/langs"
)

func newLanguagesCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "languages",
		Short: "Language plugins: list them, and install or refresh them",
		Long: "Plugins live in ~/.dev-envs/languages and decide what a project is\n" +
			"detected as, what its image is built from, and what `dev new`\n" +
			"scaffolds.\n\n" +
			"This binary carries a copy, and the list marks every plugin that\n" +
			"differs from it. Yours win: an installed plugin is never\n" +
			"overwritten unless you ask with `dev languages install --force`.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return listLanguages(env)
		},
	}
	cmd.AddCommand(newLanguagesInstallCmd(env))
	return cmd
}

func listLanguages(env *Env) error {
	set, err := langs.Load(env.Paths.Languages)
	if err != nil {
		return err
	}
	names := set.Names()
	drift := map[string]assets.PluginDrift{}
	var missing, differ []string
	for _, d := range assets.LanguageDrift(env.Paths.Languages) {
		drift[d.Name] = d
		if d.Missing {
			missing = append(missing, d.Name)
			continue
		}
		differ = append(differ, d.Name)
		// A plugin that fails to load is absent from the set but still
		// installed, and still what --force would replace.
		if _, ok := set.Get(d.Name); !ok {
			names = append(names, d.Name)
		}
	}
	sort.Strings(names)

	if len(names) == 0 {
		fmt.Fprintf(env.Stdout, "No plugins installed in %s\n", env.Paths.Languages)
		fmt.Fprintln(env.Stdout, "Install the set this binary carries:  dev languages install")
		return nil
	}
	width := 0
	for _, n := range append(append([]string(nil), names...), missing...) {
		width = max(width, len(n))
	}
	for _, n := range names {
		d, ok := drift[n]
		if !ok {
			fmt.Fprintf(env.Stdout, "  %s\n", n)
			continue
		}
		fmt.Fprintf(env.Stdout, "  %-*s  %s\n", width, n, warnStyle.Render(driftLine(d)))
	}
	for _, n := range missing {
		fmt.Fprintf(env.Stdout, "  %-*s  %s\n", width, n, dimStyle.Render("not installed"))
	}
	fmt.Fprintf(env.Stdout, "\n%s\n", env.Paths.Languages)
	for _, note := range set.Notes {
		fmt.Fprintf(env.Stderr, "⚠  %s\n", note)
	}
	if len(differ) > 0 {
		fmt.Fprintf(env.Stdout, "\n%d plugin(s) differ from the copies this binary carries: an older\n"+
			"release's files, or your own edits. To take this binary's:\n"+
			"  dev languages install --force\n"+
			"It replaces every plugin file, so copy out any you have edited first.\n",
			len(differ))
	}
	if len(missing) > 0 {
		fmt.Fprintln(env.Stdout, "\nAdd the ones not installed, touching nothing else:  dev languages install")
	}
	return nil
}

func driftLine(d assets.PluginDrift) string {
	var parts []string
	if len(d.Differ) > 0 {
		parts = append(parts, "differs: "+strings.Join(d.Differ, ", "))
	}
	if len(d.Shadow) > 0 {
		parts = append(parts, "stale "+strings.Join(d.Shadow, ", ")+" hide this binary's .tmpl")
	}
	return strings.Join(parts, "; ")
}

func pluginDrift(env *Env, name string) (assets.PluginDrift, bool) {
	for _, d := range assets.LanguageDrift(env.Paths.Languages) {
		if d.Name == name && !d.Missing {
			return d, true
		}
	}
	return assets.PluginDrift{}, false
}

func newLanguagesInstallCmd(env *Env) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write the plugin set this binary carries into ~/.dev-envs",
		Long: "Adds plugins that are missing. Existing files are left alone: you\n" +
			"may have edited one, and reverting that silently would be this tool\n" +
			"overwriting work it did not create. --force replaces them, and\n" +
			"removes a stale file that would hide a carried .tmpl.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			written, err := assets.WriteLanguages(env.Paths.Languages, force)
			if err != nil {
				return err
			}
			if len(written) == 0 {
				fmt.Fprintln(env.Stdout, "Nothing to write: every plugin file is already there.")
				fmt.Fprintln(env.Stdout, "`--force` replaces them with this binary's copies.")
				return nil
			}
			for _, w := range written {
				fmt.Fprintf(env.Stdout, "  %s\n", w)
			}
			fmt.Fprintf(env.Stdout, "\n%d change(s) in %s\n", len(written), env.Paths.Languages)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "replace files that already exist")
	return cmd
}

// loadLanguages is the loader every command that needs plugins uses.
//
// It installs the embedded set first when nothing is installed. Loading
// directly is how `dev new` shipped a version that answered "available:"
// with nothing on a fresh machine while `dev run` two files away installed
// them correctly — a second call site is a second chance to forget.
func loadLanguages(env *Env) (*langs.Set, error) {
	ensureLanguages(env)
	return langs.Load(env.Paths.Languages)
}

// ensureLanguages installs the embedded plugins when none are present.
//
// A binary with no plugins detects nothing, builds nothing and scaffolds
// nothing — every command fails at once, for a reason the user cannot act
// on. Writing the set it carries is not a surprise: it is the tool's own
// data, and only the absence of any plugin at all triggers it.
func ensureLanguages(env *Env) {
	if entries, err := os.ReadDir(env.Paths.Languages); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return
			}
		}
	}
	written, err := assets.WriteLanguages(env.Paths.Languages, false)
	if err != nil || len(written) == 0 {
		return
	}
	fmt.Fprintf(env.Stderr, "Installed %d language plugin file(s) into %s\n",
		len(written), env.Paths.Languages)
}
