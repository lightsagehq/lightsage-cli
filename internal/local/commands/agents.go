package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
)

type modelRow struct {
	ID       types.AgentID `json:"id"`
	Model    string        `json:"model"`
	Default  bool          `json:"default"`
	Runnable bool          `json:"runnable"`
	Reason   string        `json:"reason,omitempty"`
}

type agentRow struct {
	Harness  types.Harness `json:"harness"`
	Label    string        `json:"label"`
	SignedIn bool          `json:"signedIn"`
	Source   string        `json:"source,omitempty"`
	Default  types.AgentID `json:"default"`
	Logins   []string      `json:"logins"`
	Models   []modelRow    `json:"models"`
	SignIn   string        `json:"signIn,omitempty"`
}

func agentRows(detected []agents.Detected) []agentRow {
	byHarness := map[types.Harness]agents.Detected{}
	for _, d := range detected {
		byHarness[d.Harness] = d
	}
	rows := []agentRow{}
	for _, h := range agents.Harnesses {
		driver := agents.Drivers[h]
		found, signedIn := byHarness[h]
		if signedIn {
			driver = found.Driver
		}
		row := agentRow{Harness: h, Label: driver.Label, SignedIn: signedIn, Logins: []string{}, Models: []modelRow{}}
		if signedIn {
			row.Source = found.Credentials.Source
			if found.Credentials.Logins != nil {
				row.Logins = found.Credentials.Logins
			}
		} else {
			row.SignIn = driver.SignIn
		}
		defaultModel := driver.DefaultModel
		if signedIn {
			defaultModel = driver.DefaultFor(found.Credentials)
		}
		row.Default = agents.ID(h, defaultModel)
		models := append([]string{}, agents.KnownModels[h]...)
		if signedIn {
			// Models the ChatGPT plan offers that this CLI doesn't know yet, such as a new release.
			for _, m := range found.Credentials.PlanModels {
				if !slices.Contains(models, m) {
					models = append(models, m)
				}
			}
		}
		if !slices.Contains(models, defaultModel) {
			models = append([]string{defaultModel}, models...)
		}
		for _, m := range models {
			mr := modelRow{ID: agents.ID(h, m), Model: m, Default: m == defaultModel, Runnable: signedIn}
			if !signedIn {
				mr.Reason = "not signed in"
			} else if driver.Supports != nil {
				if err := driver.Supports(m, found.Credentials); err != nil {
					mr.Runnable, mr.Reason = false, err.Error()
				}
			}
			row.Models = append(row.Models, mr)
		}
		rows = append(rows, row)
	}
	return rows
}

func renderAgents(rows []agentRow) string {
	lines := []string{}
	for _, r := range rows {
		state := "not signed in"
		if r.SignedIn {
			state = "signed in"
			if r.Source != "" {
				state += " (" + r.Source + ")"
			}
			state += ", default " + string(r.Default)
		}
		lines = append(lines, fmt.Sprintf("%s (%s): %s", r.Label, r.Harness, state))
		for _, m := range r.Models {
			mark := "  "
			if m.Runnable {
				mark = "✓ "
			}
			line := "  " + mark + string(m.ID)
			if m.Default {
				line += " (default)"
			}
			if !m.Runnable && r.SignedIn && m.Reason != "" {
				line += ": " + m.Reason
			}
			lines = append(lines, line)
		}
		if !r.SignedIn && r.SignIn != "" {
			lines = append(lines, "  To sign in: "+r.SignIn)
		}
		lines = append(lines, "")
	}
	lines = append(lines, "Run one with: lightsage check --agents <id>. OpenCode and Pi also take any provider/model their login or key covers.")
	return strings.Join(lines, "\n")
}

func runAgents(cmd *cobra.Command, _ []string, d Deps) error {
	rows := agentRows(d.Detect(cmd.Context()))
	return emit(cmd, rows, renderAgents(rows))
}

// installAgents makes the existing `agents` group list the local agents when run without a subcommand.
func installAgents(root *cobra.Command, d *Deps) {
	var group *cobra.Command
	for _, c := range root.Commands() {
		if c.Name() == "agents" {
			group = c
		}
	}
	if group == nil {
		group = &cobra.Command{Use: "agents"}
		root.AddCommand(group)
	}
	group.Short = "List the coding agents on this machine and whether each is signed in (agents list: the hosted catalog)"
	group.Long = "List the coding agents and models on this machine, and whether you're signed in to each.\n\n`lightsage agents list` lists the coding-agent harness and model combinations Lightsage runs hosted."
	group.Args = usageArgs(cobra.NoArgs)
	group.RunE = runE(d, runAgents)
}
