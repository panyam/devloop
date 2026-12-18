package main

import (
	"fmt"
	"os"
	"strings"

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
	c.AddCommand(devOnCmd(), devOffCmd(), devStatusCmd())
	return c
}

// devGraph loads the graph with the target project read from the repo
// holding the current folder when name is empty. A worktree of a manifest
// project stands in for the manifest's clone.
func devGraph(name string) (*dagbump.Graph, string, error) {
	if name != "" {
		g, err := loadGraph()
		return g, name, err
	}
	m, err := loadManifest(true)
	if err != nil {
		return nil, "", err
	}
	cwd, _ := os.Getwd()
	spec, err := dagbump.NewSpec(cwd, "")
	if err != nil {
		return nil, "", fmt.Errorf("not in a git repo; name a project")
	}
	found := m.Find(dagbump.ExpandPath(spec.Path))
	if found == nil && spec.Remote != "" {
		for _, s := range m.Projects {
			if s.Remote == spec.Remote {
				found = s
				s.Path = spec.Path
			}
		}
	}
	if found == nil {
		return nil, "", fmt.Errorf("%s is not in the manifest; run dagbump add %s", spec.Path, spec.Path)
	}
	g, err := dagbump.BuildGraph(m)
	return g, found.Name, err
}

func devOnCmd() *cobra.Command {
	var to []string
	var dryRun bool
	c := &cobra.Command{
		Use:   "on [project]",
		Short: "Link a repo to local clones of every manifest project below it",
		Long: `Run again to refresh the links, for example after pnpm install replaced the
node_modules entries. --to name=folder links one project to another clone,
such as a feature worktree.`,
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
			plan, err := g.DevLinks(name, over)
			if err != nil {
				return err
			}
			fmt.Printf("dev on %s\n", name)
			s, err := plan.Apply(&dagbump.Runner{DryRun: dryRun, Out: os.Stdout})
			if err != nil {
				return err
			}
			for _, w := range plan.Warnings {
				fmt.Printf("  ! %s\n", w)
			}
			fmt.Printf("linked %d project(s)\n", len(s.Links))
			if plan.WorkFile == "dev.go.work" {
				fmt.Printf("%s tracks go.work, so Go sees the links only with:\n  export GOWORK=%s/dev.go.work\n", name, plan.Project.Dir)
			}
			if len(plan.Npm) > 0 {
				fmt.Println("npm links serve each clone's built output: run its build or watch script after a change")
			}
			return nil
		},
	}
	c.Flags().StringSliceVar(&to, "to", nil, "link a project to another clone: name=folder")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the links only")
	return c
}

func devOffCmd() *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "off [project]",
		Short: "Remove a repo's dev links",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, name, err := devGraph(optArg(args))
			if err != nil {
				return err
			}
			p := g.Project(name)
			fmt.Printf("dev off %s\n", name)
			s, err := dagbump.DevOff(p.Dir, &dagbump.Runner{DryRun: dryRun, Out: os.Stdout})
			if err != nil {
				return err
			}
			if s == nil {
				fmt.Println("not in dev mode")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the steps only")
	return c
}

func devStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status [project]",
		Short: "Show a repo's dev links and whether each clone is clean and pushed",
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
			if s == nil {
				fmt.Printf("%s: not in dev mode\n", name)
				return nil
			}
			if jsonOut {
				return printJSON(s)
			}
			fmt.Printf("%s: dev mode, %s\n", name, dash(s.WorkFile))
			return printDevLinks(s)
		},
	}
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
		if dirty {
			state = append(state, "uncommitted changes")
		}
		if !pushed {
			state = append(state, "HEAD not pushed")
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
