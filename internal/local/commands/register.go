package commands

import (
	"github.com/spf13/cobra"
)

const (
	hostedGroup = "hosted"
	localGroup  = "local"
)

var setupCommands = map[string]bool{"auth": true, "configure": true, "whoami": true, "version": true, "explore": true, "help": true, "completion": true}

// Register adds the local commands to the CLI's root, next to the hosted ones, and extends `auth login`
// and `agents`. d is read when a command runs, so callers may change it until then.
func Register(root *cobra.Command, d *Deps) {
	installLogin(root, d)
	installAgents(root, d)

	root.AddGroup(
		&cobra.Group{ID: localGroup, Title: "Local commands (run your own coding agents; no account needed):"},
		&cobra.Group{ID: hostedGroup, Title: "Hosted commands (need lightsage auth login):"},
	)
	for _, c := range root.Commands() {
		if c.GroupID == "" && !setupCommands[c.Name()] && c.Name() != "agents" {
			c.GroupID = hostedGroup
		}
	}

	validate := &cobra.Command{Use: "validate", Short: "Check lightsage.yaml against the schema and rules", Args: usageArgs(cobra.NoArgs), RunE: runE(d, runValidate)}
	compare := &cobra.Command{Use: "compare [before] [after]", Short: "Compare Agent Experience between two local runs (default: the last two; one run compares it with the newest)", Args: usageArgs(cobra.MaximumNArgs(2)), RunE: runE(d, runCompare)}
	judge := &cobra.Command{Use: "judge [session] [runId]", Short: "Judge a local session's saved transcripts again with your coding agent, e.g. after changing criteria", Args: usageArgs(cobra.MaximumNArgs(2)), RunE: runE(d, runJudge)}
	judge.Flags().String("agent", "", "agent that judges (default: the judge the session used, else the first signed-in agent in lightsage.yaml)")
	instructions := &cobra.Command{Use: "instructions [topic]", Short: "Print guidance for coding agents that use the local commands", Args: usageArgs(cobra.MaximumNArgs(1)), RunE: runE(d, runInstructions)}
	installSkill := &cobra.Command{Use: "install-skill", Short: "Install the lightsage-cli Agent Skill for your coding agents", Args: usageArgs(cobra.NoArgs), RunE: runE(d, runInstallSkill)}
	installSkill.Flags().String("agent", "", "claude-code, codex, opencode or pi (default: all found)")
	installSkill.Flags().Bool("project", false, "install into this project instead of your home folder")
	installSkill.Flags().String("dir", "", "install into this folder instead")
	installSkill.Flags().Bool("from-github", false, "install every skill from github.com/lightsagehq/lightsage-skills")
	installSkill.Flags().Bool("dry-run", false, "show what would be copied")

	for _, c := range []*cobra.Command{newDoctorCmd(d), newCheckCmd(d), validate, newDraftCmd(d), newEvalCmd(d), compare, judge, instructions, installSkill, newUploadCmd(d)} {
		c.GroupID = localGroup
		c.SilenceUsage, c.SilenceErrors = true, true
		c.SetFlagErrorFunc(flagError)
		if c.Name() != "eval" {
			addGlobalFlags(c)
		}
		for _, sub := range c.Commands() {
			sub.SetFlagErrorFunc(flagError)
		}
		root.AddCommand(c)
	}
	for _, c := range root.Commands() {
		if c.Name() == "agents" {
			c.GroupID = localGroup
		}
	}
}
