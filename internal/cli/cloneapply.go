package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mwing/isolated-dev/internal/clone"
	"github.com/mwing/isolated-dev/internal/runner"
)

// Getting work out of a clone used to be `dev clone path` and a git
// incantation the user had to compose. That is too much ceremony for the
// safer path: if reviewing an agent's work costs more than letting it edit
// your tree, people will let it edit your tree.
//
// So the round trip is two commands. `diff` shows what is in there, read
// with the project's own tools. `apply` brings it back, and refuses to do
// anything clever with it.

func newCloneDiffCmd(env *Env) *cobra.Command {
	var stat bool
	cmd := &cobra.Command{
		Use:   "diff",
		Short: "What is in this project's clone that is not in the project",
		Long: "Shows the commits the clone has and the project does not, then the\n" +
			"changes not yet committed there.\n\n" +
			"This is the review step. Nothing here has run on your machine: the\n" +
			"clone was mounted into a container, and what you are reading is the\n" +
			"result, on disk, with your own tools.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return diffClone(cmd.Context(), env, stat)
		},
	}
	cmd.Flags().BoolVar(&stat, "stat", false, "summarize by file instead of showing the patch")
	return cmd
}

func diffClone(ctx context.Context, env *Env, stat bool) error {
	path, err := requireClone(env)
	if err != nil {
		return err
	}

	commits, err := cloneGit(ctx, env, path, "log", "--branches", "--not", "--remotes",
		"--oneline")
	if err != nil {
		return err
	}
	if strings.TrimSpace(commits) != "" {
		// Sanitized: these lines are commit subjects, and a subject is a
		// field the committer chose. This is the review step, on a terminal
		// that executes some of what it is sent — an escape sequence here
		// could erase the line above it or redraw one commit as another,
		// which is precisely the trust the review depends on.
		fmt.Fprintf(env.Stdout, "Commits the project does not have:\n\n%s\n",
			clone.SanitizeLines(commits))
	}

	args := []string{"diff", "HEAD"}
	if stat {
		args = append(args, "--stat")
	}
	uncommitted, err := cloneGit(ctx, env, path, args...)
	if err != nil {
		return err
	}
	if strings.TrimSpace(uncommitted) != "" {
		// A patch body is the one place where sanitizing and fidelity
		// actually conflict, and the resolution is what the output is for.
		//
		// On a terminal it is being read, and every byte of it — the `+++
		// b/<path>` headers, the added lines — was chosen by the agent. That
		// is the attack this sanitizing exists for, and it is the default
		// output of the review command, so leaving it raw would have left
		// the largest surface open while cleaning the smaller ones.
		//
		// Redirected, it may be a patch someone means to apply, and a
		// replacement character in a CRLF file or a binary hunk would
		// corrupt it. So the rule is the one git uses for colour: decide by
		// where the output is going. `--stat` is filenames rather than
		// content and is safe to clean either way.
		if stat || goesToATerminal(env.Stdout) {
			uncommitted = clone.SanitizeLines(uncommitted)
		}
		fmt.Fprintf(env.Stdout, "Uncommitted in the clone:\n\n%s\n", uncommitted)
	}

	if strings.TrimSpace(commits) == "" && strings.TrimSpace(uncommitted) == "" {
		fmt.Fprintf(env.Stdout, "Nothing in %s that the project does not have.\n", path)
		return nil
	}
	fmt.Fprintf(env.Stdout, "\nBring it back:  dev clone apply\n")
	return nil
}

func newCloneApplyCmd(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Bring the clone's commits back into this project",
		Long: "Fetches the clone's commits onto a local branch, and fast-forwards\n" +
			"the current branch onto them when that is possible without a\n" +
			"decision.\n\n" +
			"It will not merge, rebase or resolve anything. Where a\n" +
			"fast-forward is not available the branch is left for you and the\n" +
			"command says so: an automatic merge is a decision about someone\n" +
			"else's code, made by a tool that cannot read it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return applyClone(cmd.Context(), env, branch)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", defaultApplyBranch,
		"local branch to fetch the clone's commits onto")
	return cmd
}

func applyClone(ctx context.Context, env *Env, branch string) error {
	path, err := requireClone(env)
	if err != nil {
		return err
	}
	project := env.Paths.ProjectDir

	// Uncommitted work in the clone cannot be fetched — git moves commits.
	// Saying so beats a silent partial result: the user asked for what is
	// in there, and this is the part that is not coming.
	own, carried, cerr := clone.Changes(ctx, env.Runner, path)
	if cerr != nil {
		fmt.Fprintf(env.Stderr, "Note: the clone's working tree could not be read, so anything "+
			"uncommitted there is unknown:\n        git -C %s status\n\n", path)
	} else if len(own) > 0 {
		// Stated as the contract, not as a shortfall. `apply` moves
		// commits; committing is the act that says "this is work", and
		// reaching into a working tree would mean deciding about untracked
		// files, ignored files and partial staging — judgements about code
		// this command has not read.
		fmt.Fprintf(env.Stderr, "Note: %d uncommitted change(s) stay in the clone — apply moves "+
			"commits.\n", len(own))
		if carried > 0 {
			fmt.Fprintf(env.Stderr, "      (%d more are unchanged copies of your own untracked files.)\n",
				carried)
		}
		fmt.Fprintf(env.Stderr, "      Commit them there and apply again if you want them:\n")
		fmt.Fprintf(env.Stderr, "        git -C %s status\n\n", path)
	}

	// The fetch runs in the project and reads the clone, so it starts
	// upload-pack inside a repository an agent controls. Quarantined for
	// the duration: uploadpack.packObjectsHook there names a program that
	// would otherwise run on the host.
	var out string
	if qerr := clone.WhileQuarantined(path, func() error {
		var ferr error
		// --no-tags for the reason the capture path already carries it: an
		// explicit refspec does not stop tag following, so without it a tag
		// the agent made lands in the user's own repository, where
		// `git describe` and release tooling read it.
		out, ferr = projectGit(ctx, env, project, "fetch", "--no-tags", path,
			fmt.Sprintf("HEAD:%s", branch), "--force")
		return ferr
	}); qerr != nil {
		return fmt.Errorf("fetching from the clone: %w", qerr)
	}
	if strings.TrimSpace(out) != "" {
		fmt.Fprintln(env.Stdout, clone.SanitizeLines(strings.TrimSpace(out)))
	}

	// Captures from runs that ended without anyone applying them. They are
	// usually the same work, already in the project, because consecutive
	// runs in one clone build on each other — so `apply` has to account for
	// them or it reports "nothing new" while they sit in a namespace the
	// user has no reason to know about.
	//
	// Usually is not always, and the difference is the whole point of the
	// refs. This fetches the clone's current HEAD; a capture made before
	// the clone was reset, replaced or rewound is not an ancestor of it. The
	// old wording said "they are included below" of every capture it had
	// listed, which was a claim about work it had not looked at — and if
	// nothing else moved, the run could then print "Nothing new" over the
	// top of stranded commits. Each one is checked, and the ones that did
	// not come along are named as work to recover rather than reported as
	// arrived.
	included, stranded := splitCaptures(ctx, env, project, branch)
	if len(included) > 0 {
		fmt.Fprintf(env.Stdout, "%d capture(s) from earlier runs are included:\n", len(included))
		for _, r := range included {
			fmt.Fprintf(env.Stdout, "  %s\n", r)
		}
		fmt.Fprintln(env.Stdout)
	}
	if len(stranded) > 0 {
		fmt.Fprintf(env.Stdout, "⚠  %d capture(s) are NOT in what was just fetched — the clone "+
			"has moved\n   since they were made, so this brings back different work:\n",
			len(stranded))
		for _, r := range stranded {
			fmt.Fprintf(env.Stdout, "     %s\n", r)
		}
		fmt.Fprintf(env.Stdout, "   Read one:  git log --oneline %s\n", stranded[0])
		fmt.Fprintf(env.Stdout, "   Take it:   git merge %s   (or cherry-pick)\n\n", stranded[0])
	}

	ahead, err := projectGit(ctx, env, project, "rev-list", "--count", "HEAD.."+branch)
	if err != nil {
		return err
	}
	if strings.TrimSpace(ahead) == "0" {
		fmt.Fprintf(env.Stdout, "Nothing new: the project already has everything on %s.\n", branch)
		if len(stranded) > 0 {
			// "Nothing new" is true of the clone and false of the project:
			// the captures above are work nobody has, and printing only the
			// first sentence is how they get forgotten.
			fmt.Fprintf(env.Stdout, "The %d capture(s) above are still only on their refs.\n",
				len(stranded))
		}
		return nil
	}

	identical, differ := untrackedCollisions(ctx, env, project, branch)
	if len(identical)+len(differ) > 0 {
		reportCollisions(env, branch, identical, differ)
	}
	_, ancestorErr := projectGit(ctx, env, project, "merge-base", "--is-ancestor", "HEAD", branch)
	fastForward := ancestorErr == nil
	if fastForward && len(identical)+len(differ) > 0 {
		again := "dev clone apply"
		if branch != defaultApplyBranch {
			again += " --branch " + shellQuote(branch)
		}
		fmt.Fprintf(env.Stdout, "Your branch is unchanged. It can fast-forward onto the clone's %s "+
			"commit(s) on %s once those files are out of the way:\n  %s\n",
			strings.TrimSpace(ahead), branch, again)
		return nil
	}

	// A fast-forward is the only move made without asking: it cannot produce
	// a conflict. Without --no-overwrite-ignore it silently replaces ignored
	// files the agent force-added.
	if fastForward {
		if out, err := projectGit(ctx, env, project, "merge", "--ff-only", "--no-overwrite-ignore", branch); err != nil {
			fmt.Fprintf(env.Stdout, "Your branch is unchanged. A fast-forward onto %s was possible "+
				"but git refused it:\n%s\n", branch, clone.SanitizeLines(strings.TrimSpace(out+" "+err.Error())))
			return nil
		}
	} else {
		// Lead with the branch the user is standing on. The command is
		// called `apply`, so "fetched onto clone-work" reads as a detail
		// while they look at an unchanged working tree and conclude it did
		// nothing — reported exactly that way. What happened to *their*
		// branch is the answer to the question they asked.
		fmt.Fprintf(env.Stdout, "Your branch is unchanged. The clone's %s commit(s) are here, "+
			"on %s.\n", strings.TrimSpace(ahead), branch)
		fmt.Fprintf(env.Stdout, "\nBoth histories have moved, so combining them is a judgement "+
			"about code\nthis command has not read. Yours to make:\n")
		fmt.Fprintf(env.Stdout, "  git log --oneline HEAD..%s  # what it did\n", branch)
		fmt.Fprintf(env.Stdout, "  git cherry-pick %s          # take it, if it is one commit\n", branch)
		fmt.Fprintf(env.Stdout, "  git merge %s                # keep both histories\n", branch)
		fmt.Fprintf(env.Stdout, "  git rebase %s               # replay yours on top\n", branch)
		if short, date, behind, ok := clonedBase(ctx, env, project, branch); ok && behind > 0 {
			fmt.Fprintf(env.Stdout, "\nThe clone's work starts from %s (%s); your branch has %d commit(s) "+
				"since that it never saw.\n", short, date, behind)
			if behind >= staleBehind {
				fmt.Fprintf(env.Stdout, "That is old enough for the code it changed to have moved: "+
					"review its commits\nagainst the current code, not only the conflicts.\n")
			}
		}
		return nil
	}
	fmt.Fprintf(env.Stdout, "Fast-forwarded onto %s commit(s) from the clone.\n",
		strings.TrimSpace(ahead))
	// The captures that landed have landed on a branch now, so their refs
	// are only pinning objects against gc. Dropped quietly: their whole
	// purpose was to hold the work until this moment. The stranded ones are
	// not offered to DropCapture at all — it would refuse them, since its
	// rule is that a capture is dropped only once its tip is reachable from
	// a branch, and asking it to refuse is not the same as not asking.
	for _, r := range included {
		_ = clone.DropCapture(ctx, env.Runner, project, r)
	}
	fmt.Fprintf(env.Stdout, "The clone still has them; `dev clone prune` removes it "+
		"once the project has everything.\n")
	return nil
}

const defaultApplyBranch = "clone-work"

var staleBehind = 100

func reportCollisions(env *Env, branch string, identical, differ []string) {
	fmt.Fprintf(env.Stdout, "These untracked files in your tree are also added by the clone's "+
		"commits,\nand git will not merge or fast-forward over them:\n")
	for _, p := range identical {
		fmt.Fprintf(env.Stdout, "  identical  %s\n", clone.SanitizeLines(p))
	}
	for _, p := range differ {
		fmt.Fprintf(env.Stdout, "  differs    %s\n", clone.SanitizeLines(p))
	}
	if len(identical) > 0 {
		// In dev's own home and unique per run: a shared fixed directory in
		// the system temp is one another account can plant a link at, and
		// one the next run overwrites.
		aside := filepath.Join(env.Paths.Home, "clone-aside", time.Now().Format("20060102-150405"))
		// One destination per directory: a flat one makes a/x and b/x collide.
		byDir := map[string][]string{}
		var dirs []string
		for _, p := range identical {
			d := filepath.Dir(p)
			if _, ok := byDir[d]; !ok {
				dirs = append(dirs, d)
			}
			byDir[d] = append(byDir[d], shellQuote(p))
		}
		var steps []string
		for _, d := range dirs {
			dest := shellQuote(filepath.Join(aside, d))
			steps = append(steps, fmt.Sprintf("mkdir -p %s && mv -- %s %s/", dest, strings.Join(byDir[d], " "), dest))
		}
		fmt.Fprintf(env.Stdout, "The identical ones lose nothing when moved aside; the clone's "+
			"commits bring them back:\n  %s\n", clone.SanitizeLines(strings.Join(steps, " && ")))
	}
	if len(differ) > 0 {
		fmt.Fprintf(env.Stdout, "Compare one that differs before moving it:\n  git cat-file blob %s | diff -- %s -\n",
			clone.SanitizeLines(shellQuote(branch+":"+differ[0])), clone.SanitizeLines(shellQuote(differ[0])))
	}
	fmt.Fprintln(env.Stdout)
}

// splitCaptures divides this branch's captures into the ones the fetched
// branch already contains and the ones it does not.
//
// Reachability, asked of git, rather than inferred from the fact that a
// capture exists. `merge-base --is-ancestor` is the question exactly: is
// this tip already part of what is about to be applied.
func splitCaptures(ctx context.Context, env *Env, project, branch string) (included, stranded []string) {
	refs, err := clone.CapturedRefs(ctx, env.Runner, project,
		clone.CurrentBranch(ctx, env.Runner, project))
	if err != nil {
		return nil, nil
	}
	for _, ref := range refs {
		if _, err := projectGit(ctx, env, project, "merge-base", "--is-ancestor",
			ref, branch); err == nil {
			included = append(included, ref)
			continue
		}
		stranded = append(stranded, ref)
	}
	return included, stranded
}

// goesToATerminal reports whether output written here is being read by a
// person rather than captured.
//
// The distinction decides whether clone-derived bytes are sanitized: a
// reader needs the escape sequences neutralized, a file needs the bytes.
// Anything that is not an *os.File is a buffer or a pipe — something
// capturing the output — so it gets the bytes.
func goesToATerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && isTerminal(f)
}

// requireClone resolves this project's clone, or explains its absence.
func requireClone(env *Env) (string, error) {
	path := clone.Dir(env.Paths.Home, projectSlug(env.Paths.ProjectDir))
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return "", fmt.Errorf("this project has no clone; `dev agent run` makes one, " +
			"and `dev run --clone` does too")
	}
	return path, nil
}

// cloneGit reads a clone through the one hardened, config-quarantined path.
//
// It used to forward straight to git, so `dev clone diff` ran against a
// repository an agent had been writing to with that repository's own
// config in force — the hardening in internal/clone stopped at the package
// boundary, which is exactly where a second way of doing the same thing
// gets written.
func cloneGit(ctx context.Context, env *Env, dir string, args ...string) (string, error) {
	return clone.Read(ctx, env.Runner, dir, args...)
}

func projectGit(ctx context.Context, env *Env, dir string, args ...string) (string, error) {
	return gitIn(ctx, env, dir, args...)
}

func gitIn(ctx context.Context, env *Env, dir string, args ...string) (string, error) {
	res, err := env.Runner.Run(ctx, runner.Command{Path: "git", Args: args, Dir: dir})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return res.Stdout, fmt.Errorf("git %s: %s", strings.Join(args, " "),
			strings.TrimSpace(res.Stderr))
	}
	return res.Stdout, nil
}

// isGitRepo reports whether a directory is inside a git work tree.
//
// Used to tell "the clone failed" apart from "there was never a repository
// to clone", which are different messages: one is a fault, the other is a
// fact about the project the user did not have to state.
func isGitRepo(ctx context.Context, env *Env, dir string) bool {
	out, err := gitIn(ctx, env, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}
