package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/panyam/devloop/dagbump"
	"github.com/spf13/cobra"
)

func devCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "dev",
		Short: "Build a repo against local clones of the projects below it",
		Long: `dev on points a repo at the local clone of every manifest project below it, so
a change in a dependency shows up without a release. Go links go in an
untracked go.work, or dev.go.work when the repo tracks its own go.work. npm
links replace the installed node_modules entries with links to the clones. No
tracked file changes.

With no project, dev works on the repo holding the current folder, even when
that is a worktree other than the manifest's clone.`,
	}
	c.AddCommand(devOnCmd(), devOffCmd(), devPushCmd(), devTagCmd(), devCheckCmd(), devStatusCmd(), devWatchCmd())
	return c
}

// devGraph loads the graph with the target project read from the repo
// holding the current folder when name is empty. A worktree of a manifest
// project stands in for the manifest's clone.
func devGraph(name string) (*dagbump.Graph, string, error) {
	return devGraphWith(name, dagbump.BuildGraph)
}

func devGraphWith(name string, build func(*dagbump.Manifest) (*dagbump.Graph, error)) (*dagbump.Graph, string, error) {
	m, err := loadManifest(true)
	if err != nil {
		return nil, "", err
	}
	if name != "" {
		g, err := build(m)
		return g, name, err
	}
	cwd, _ := os.Getwd()
	spec, err := dagbump.NewSpec(cwd, "")
	if err != nil {
		return nil, "", fmt.Errorf("not in a git repo; name a project")
	}
	found, byRemote := cwdSpec(m, spec)
	if found == nil {
		return nil, "", fmt.Errorf("%s is not in the manifest; run dagbump add %s", spec.Path, spec.Path)
	}
	if byRemote {
		found.Path = spec.Path
	}
	g, err := build(m)
	return g, found.Name, err
}

// cwdSpec finds the manifest project of the repo spec describes: by path,
// or by remote for another worktree of a manifest clone, when byRemote is set.
func cwdSpec(m *dagbump.Manifest, spec *dagbump.ProjectSpec) (found *dagbump.ProjectSpec, byRemote bool) {
	if found := m.Find(dagbump.ExpandPath(spec.Path)); found != nil {
		return found, false
	}
	if spec.Remote != "" {
		for _, s := range m.Projects {
			if s.Remote == spec.Remote {
				found = s
			}
		}
	}
	return found, found != nil
}

// cwdDevProject names the manifest project of the repo holding the current
// folder when that repo is in dev mode, and "" otherwise.
func cwdDevProject(m *dagbump.Manifest) string {
	cwd, _ := os.Getwd()
	spec, err := dagbump.NewSpec(cwd, "")
	if err != nil {
		return ""
	}
	found, _ := cwdSpec(m, spec)
	if found == nil {
		return ""
	}
	if s, err := dagbump.ReadDevState(dagbump.ExpandPath(spec.Path)); err != nil || s == nil {
		return ""
	}
	return found.Name
}

func devOnCmd() *cobra.Command {
	var to []string
	var dryRun, share bool
	c := &cobra.Command{
		Use:   "on [project]",
		Short: "Link a repo to local clones of every manifest project below it",
		Long: `Run again to refresh the links, for example after pnpm install replaced the
node_modules entries. --to name=folder links one project to another clone,
such as a feature worktree.

A clone that can't be shared gets a worktree of its own, beside it, on branch
dev/<repo>-<branch> from origin's default branch. That happens when another
repo in dev mode links the clone, when it has uncommitted changes, or when it
is off its default branch. A new worktree gets npm install and build when the
repo uses npm. dev on again keeps the worktree, and dev off removes it once
it holds nothing unpushed. --share links the clones as they are.

It also makes the clone's pre-push hook run dagbump dev check, so a plain git
push in dev mode stops until dev push has pinned the moved clones. With no
hook it installs one: local-ci's, when the repo has scripts/local-ci.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			over := map[string]string{}
			for _, t := range to {
				k, v, ok := strings.Cut(t, "=")
				if !ok {
					return fmt.Errorf("--to %s: want name=folder", t)
				}
				over[k] = v
			}
			// A real run prints a summary; the steps show only on a
			// failure, or with --dry-run.
			var steps bytes.Buffer
			r := &dagbump.Runner{DryRun: dryRun, Out: &steps}
			if dryRun {
				fmt.Printf("dev on %s (dry run)\n", name)
				r.Out = os.Stdout
			}
			var isos []*dagbump.Isolation
			if !share {
				if isos, err = g.DevIsolations(name, over); err != nil {
					return err
				}
			}
			plan, err := g.DevLinksIsolated(name, over, isos, r)
			if err != nil {
				os.Stdout.Write(steps.Bytes())
				return err
			}
			if _, err := plan.Apply(r); err != nil {
				os.Stdout.Write(steps.Bytes())
				return err
			}
			note, err := dagbump.InstallDevGuard(plan.Project.Dir, r)
			if err != nil {
				os.Stdout.Write(steps.Bytes())
				return fmt.Errorf("the links are on, but git push won't check them: %w", err)
			}
			if dryRun {
				fmt.Printf("  # %s\n", dash(note))
			} else {
				plan.NoteOwners(g.DevStates(plan.Project.Dir))
				fmt.Print(plan.Summary(note))
			}
			if len(isos) > 0 {
				fmt.Print(isolationSummary(isos))
			}
			if problems := plan.Problems(); problems != "" {
				fmt.Printf("\n%s", problems)
			}
			var next []string
			if plan.WorkFile == "dev.go.work" {
				next = append(next, fmt.Sprintf("%s tracks go.work, so Go sees the links only with:\n    export GOWORK=%s/dev.go.work", name, plan.Project.Dir))
			}
			if len(plan.Npm) > 0 {
				next = append(next, "dagbump dev watch rebuilds the npm clones when they change")
			}
			if len(next) > 0 {
				fmt.Printf("\n  %s\n", strings.Join(next, "\n  "))
			}
			return nil
		},
	}
	c.Flags().StringSliceVar(&to, "to", nil, "link a project to another clone: name=folder")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the links only")
	c.Flags().BoolVar(&share, "share", false, "link every manifest clone, even one another repo in dev mode links")
	return c
}

func devOffCmd() *cobra.Command {
	var dryRun, pin, release bool
	var pinOpts dagbump.DevPinOptions
	c := &cobra.Command{
		Use:   "off [project]",
		Short: "Remove a repo's dev links",
		Long: `--pin first pins Go requires to the linked clones' pushed HEADs and commits
the pins, as dev push does without the push.

--release writes dagbump.plan after unlinking. Its seeds are the repo and the
picked clones with unreleased commits, and it keeps only the units the repo
depends on, as plan --to does. Fill in bump and notes, then run dagbump apply.
apply works in the clones the plan was written from, so a worktree stays the
target.

--only and --all pick the clones as they do for dev push.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if pin && release {
				return fmt.Errorf("pick one of --pin and --release")
			}
			build := dagbump.BuildGraph
			if release {
				build = dagbump.BuildGraphFetched
			}
			g, name, err := devGraphWith(optArg(args), build)
			if err != nil {
				return err
			}
			p := g.Project(name)
			r := &dagbump.Runner{DryRun: dryRun, Out: os.Stdout}
			var seeds []*dagbump.Unit
			if release {
				if seeds, err = g.DevReleaseSeeds(p, pinOpts); err != nil {
					return err
				}
			}
			if pin {
				fmt.Printf("pin %s\n", name)
				if _, err := g.DevPin(p, r, pinOpts); err != nil {
					return err
				}
			}
			fmt.Printf("dev off %s\n", name)
			s, err := dagbump.DevOffSharing(p.Dir, r, g.DevStates(p.Dir))
			if err != nil {
				return err
			}
			if s == nil {
				fmt.Println("not in dev mode")
			} else {
				g.RemoveDevWorktrees(s, r)
			}
			if !release {
				return nil
			}
			plan, err := g.Plan(dagbump.PlanOptions{Seeds: seeds, Target: p.Units})
			if err != nil {
				return err
			}
			pf, err := g.NewPlanFile(plan, []string{name}, false)
			if err != nil {
				return err
			}
			path := dagbump.PlanPath("")
			if dryRun {
				fmt.Printf("would write %s: %d unit(s)\n", path, len(pf.Units))
				return nil
			}
			if err := pf.Save(path); err != nil {
				return err
			}
			fmt.Printf("wrote %s: %d unit(s), %d need bump and notes; fill them in, then run dagbump apply\n", path, len(pf.Units), pf.Unfilled())
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the steps only")
	c.Flags().BoolVar(&release, "release", false, "write a plan that releases the picked clones up to this repo")
	c.Flags().BoolVar(&pin, "pin", false, "pin Go requires to the linked clones' HEADs first")
	pinFlags(c, &pinOpts)
	return c
}

func devPushCmd() *cobra.Command {
	var dryRun bool
	var opts dagbump.DevPinOptions
	c := &cobra.Command{
		Use:   "push [project]",
		Short: "Push moved clones' branches, pin the repo's requires to them, commit, and push",
		Long: `It pins the clones whose HEAD moved since dev on, which are the ones changed
for this work. --only names the clones to pin, and --all pins every link.

Each Go require on a picked module moves to that clone's HEAD with go get: a
HEAD at a tag pins to the tag, and an untagged HEAD to a pseudo-version, which
plan and release treat as needing a release first. The commit is "Pin dev
deps". The dev links stay, so CI builds the pins while you keep building the
clones.

When one picked clone requires another, dev push pins the requiring clone
first, in its own repo, with its own "Pin dev deps" commit and a push. Its
users then pin to that new HEAD.

A linked npm package with commits since its last release gets a dev
prerelease, such as v1.4.1-dev.2: the next patch, and one past the highest
dev number on origin. The release commit goes on a detached HEAD, and only
its tag is pushed, so the clone's branch stays as it was. npm publishes it
under the dev dist-tag, from dagbump or from the repo's workflow. The repo
then pins the exact version, and its Go requires on that unit pin to the
same tag. dev push waits up to --wait for npm to serve it.

First it pushes each picked clone whose HEAD is on no remote branch, when the
clone is on a branch other than its default, such as the dev/<repo>-<branch>
branch of a worktree dev on made. It refuses when the repo has uncommitted
changes, and when a picked clone has uncommitted changes, or an unpushed HEAD
on its default branch or detached.

dagbump push is the same command.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			fmt.Printf("dev push %s\n", name)
			subject, err := g.DevPush(g.Project(name), &dagbump.Runner{DryRun: dryRun, Out: os.Stdout}, opts)
			if err != nil {
				return err
			}
			if subject != "" {
				fmt.Printf("done: %s\n", subject)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the steps only")
	pinFlags(c, &opts)
	return c
}

func pinFlags(c *cobra.Command, opts *dagbump.DevPinOptions) {
	c.Flags().StringSliceVar(&opts.Only, "only", nil, "pin only these linked projects, moved or not")
	c.Flags().BoolVar(&opts.All, "all", false, "pin every linked project")
	c.Flags().DurationVar(&opts.Wait, "wait", 15*time.Minute, "how long to wait for npm to serve a dev prerelease")
}

func devCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check [project]",
		Short: "Refuse a push that would leave CI building something other than the dev links",
		Long: `The pre-push hook runs it, and dev on installs that hook. It passes at once
when the repo is not in dev mode. In dev mode it fails when dev push would
still pin a clone, or when a linked clone has uncommitted changes or an
unpushed HEAD. The message lists each moved clone and how far its HEAD is
from its last tag, then gives the command for each way on: dagbump dev push
for work in progress, dagbump dev off --release for a release, and dagbump
dev off for a push that doesn't need the clones. git push --no-verify skips
the hook.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				cwd, _ := os.Getwd()
				if s, err := dagbump.ReadDevState(cwd); err == nil && s == nil {
					return nil
				}
			}
			g, name, err := devGraph(optArg(args))
			if err == nil {
				err = g.DevCheck(g.Project(name))
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "dagbump dev check (the pre-push guard): %v\n", err)
				os.Exit(1)
			}
			return nil
		},
	}
}

func devStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status [project]",
		Short: "Show a repo's dev links, and the repos in dev mode that link it",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			p := g.Project(name)
			s, err := dagbump.ReadDevState(p.Dir)
			if err != nil {
				return err
			}
			deps := g.DevDependents(p)
			if jsonOut {
				return printJSON(struct {
					State      *dagbump.DevState      `json:"state"`
					Dependents []dagbump.DevDependent `json:"dependents"`
				}{s, deps})
			}
			if s == nil {
				fmt.Printf("%s: not in dev mode\n", name)
			} else {
				fmt.Printf("%s: dev mode, %s\n", name, dash(s.WorkFile))
				if err := printDevLinks(s); err != nil {
					return err
				}
			}
			return printDevDependents(name, deps)
		},
	}
}

// printDevDependents lists the repos in dev mode that link a folder of the
// project, so a session about to work in one knows who else builds from it.
func printDevDependents(name string, deps []dagbump.DevDependent) error {
	if len(deps) == 0 {
		fmt.Printf("\nno repo in dev mode links %s\n", name)
		return nil
	}
	fmt.Printf("\nrepos in dev mode that link %s:\n", name)
	w := table()
	fmt.Fprintln(w, "REPO\tFOLDER\tSTATE")
	for _, d := range deps {
		var state []string
		if d.Worktree {
			state = append(state, "own worktree")
		}
		if d.Moved {
			state = append(state, "moved since its dev on")
		}
		if len(state) == 0 {
			state = append(state, "linked")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", d.Repo, dagbump.CompactPath(d.Dir), strings.Join(state, ", "))
	}
	return w.Flush()
}

func printDevLinks(s *dagbump.DevState) error {
	w := table()
	fmt.Fprintln(w, "PROJECT\tCLONE\tHEAD\tSTATE")
	for _, l := range s.Links {
		head, dirty, pushed, err := dagbump.DevLinkHealth(l.Dir)
		if err != nil {
			return err
		}
		var state []string
		if l.Head != "" && head != l.Head {
			state = append(state, "moved since dev on")
		}
		if dirty {
			state = append(state, "uncommitted changes")
		}
		if !pushed {
			state = append(state, "HEAD not pushed")
		}
		if l.Worktree {
			state = append(state, "own worktree")
		}
		if len(state) == 0 {
			state = append(state, "clean, pushed")
		}
		if len(head) > 12 {
			head = head[:12]
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", l.Project, dagbump.CompactPath(l.Dir), head, strings.Join(state, ", "))
	}
	for _, n := range s.Npm {
		fmt.Fprintf(w, "%s\t%s\tnpm\tlinked\n", n.Package, dagbump.CompactPath(n.Target))
	}
	return w.Flush()
}

func devWatchCmd() *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "watch [project]",
		Short: "Run each linked npm package's watch script until stopped",
		Long: `A linked npm package serves the clone's built output, so the repo sees an edit
only after the clone rebuilds. watch runs the first of each linked package's
watch, dev and build:watch scripts, with each line prefixed by the package
name, until Ctrl-C or SIGTERM. A devloop rule can run it:

  - name: npm-links
    commands: ["dagbump dev watch"]`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			cmds, none, err := g.DevWatch(g.Project(name))
			if err != nil {
				return err
			}
			for _, n := range none {
				fmt.Printf("! %s has no watch, dev or build:watch script\n", n)
			}
			if len(cmds) == 0 {
				return fmt.Errorf("no linked npm package to watch")
			}
			for _, w := range cmds {
				fmt.Printf("(%s) $ %s\n", dagbump.CompactPath(w.Dir), w.Command)
			}
			if dryRun {
				return nil
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var wg sync.WaitGroup
			errs := make(chan error, len(cmds))
			for _, w := range cmds {
				wg.Add(1)
				go func(w dagbump.WatchCmd) {
					defer wg.Done()
					if err := runPrefixed(ctx, w); err != nil && ctx.Err() == nil {
						errs <- fmt.Errorf("%s: %w", w.Package, err)
					}
				}(w)
			}
			wg.Wait()
			close(errs)
			return <-errs
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the commands only")
	return c
}

// runPrefixed runs a watch command, prefixing each output line with the
// package name.
func runPrefixed(ctx context.Context, w dagbump.WatchCmd) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", w.Command)
	cmd.Dir = w.Dir
	ownGroup(cmd)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			fmt.Printf("[%s] %s\n", w.Package, sc.Text())
		}
	}()
	err := cmd.Run()
	pw.Close()
	return err
}

// isolationSummary lists the dependencies dev on gave a worktree of their
// own, and why each clone could not be shared.
func isolationSummary(isos []*dagbump.Isolation) string {
	var b strings.Builder
	b.WriteString("\n  own worktrees, since these clones can't be shared:\n")
	for _, i := range isos {
		fmt.Fprintf(&b, "    %s: %s on %s (%s: %s)\n", i.Project, dagbump.CompactPath(i.Dir), i.Branch, dagbump.CompactPath(i.Clone), i.Reason)
	}
	b.WriteString("  Work on these dependencies in those folders. dev push pins their branches once pushed.\n")
	return b.String()
}

func devTagCmd() *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "tag [project]",
		Short: "Tag a repo in dev mode as a -dev prerelease over its pinned clones",
		Long: `Cuts the next patch's -dev.N prerelease of each lib unit of the repo, such as
v0.9.10-dev.1 after v0.9.9, over the pins dagbump push committed. The release
commit goes on a detached HEAD, only its tag is pushed, and npm gets the
version under the dev dist-tag, so latest doesn't move. A dependent can
require the dev version to test the change before anything releases.

It refuses until dagbump dev check passes, and when the repo has uncommitted
changes or an unpushed HEAD. dagbump release and dagbump apply make the
regular releases.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			fmt.Printf("dev tag %s\n", name)
			vers, err := g.DevTag(g.Project(name), &dagbump.Runner{DryRun: dryRun, Out: os.Stdout})
			for _, u := range sortedNames(vers) {
				fmt.Printf("tagged %s %s\n", u, vers[u])
			}
			return err
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the steps only")
	return c
}

func sortedNames(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
