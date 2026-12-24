package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// runHandoff exports one immutable-in-the-output snapshot. It never writes to
// either workflow or tries to turn the planning item into an implementation task.
func runHandoff(ctx context.Context, args []string, out, stderr io.Writer, runner rigcli.Runner) int {
	f := flag.NewFlagSet("rig-crew handoff", flag.ContinueOnError)
	f.SetOutput(stderr)
	task := f.String("task", "", "team-handoff item slug or ID")
	repo := f.String("repo", "", "repository containing the planning item (default current directory)")
	f.Bool("json", false, "print JSON (the only output)")
	if f.Parse(args) != nil || f.NArg() != 0 || strings.TrimSpace(*task) == "" || strings.HasPrefix(*task, "-") {
		fmt.Fprintln(stderr, "usage: rig-crew handoff --task <item> [--repo <dir>] [--json]")
		return 2
	}
	fail := func(format string, args ...any) int {
		fmt.Fprintf(stderr, "rig-crew handoff: "+format+"\n", args...)
		return 1
	}
	argv := []string{"rig", "task", "show", *task, "--json"}
	if *repo != "" {
		argv = append(argv, "--repo", *repo)
	}
	res, err := runner.Run(ctx, argv)
	if err != nil {
		return fail("%v", err)
	}
	if res.ExitCode != 0 {
		return fail("%s", strings.TrimSpace(string(res.Stderr)))
	}
	var snapshot struct {
		ID, State, RecordedState string
		OpenFindings             *int
		Workflow                 struct {
			Name    string
			Version int
		}
		Fields map[string]json.RawMessage
	}
	if err := json.Unmarshal(res.Stdout, &snapshot); err != nil {
		return fail("invalid task snapshot: %v", err)
	}
	if snapshot.ID == "" || snapshot.Workflow.Name != "team-handoff" || snapshot.Workflow.Version != 1 {
		return fail("expected a team-handoff v1 item")
	}
	if snapshot.State != "ready" || snapshot.RecordedState != "ready" || snapshot.OpenFindings == nil || *snapshot.OpenFindings != 0 {
		return fail("item must be ready with no open decisions")
	}
	for _, name := range []string{"problem", "audience", "outcome", "scope", "approach", "task-split"} {
		var value string
		if json.Unmarshal(snapshot.Fields[name], &value) != nil || strings.TrimSpace(value) == "" {
			return fail("missing or empty %s", name)
		}
	}
	var acceptance []string
	if json.Unmarshal(snapshot.Fields["acceptance"], &acceptance) != nil || len(acceptance) == 0 {
		return fail("missing or empty acceptance")
	}
	for _, criterion := range acceptance {
		if strings.TrimSpace(criterion) == "" {
			return fail("empty acceptance criterion")
		}
	}
	if _, err := out.Write(res.Stdout); err != nil {
		return fail("%v", err)
	}
	return 0
}
