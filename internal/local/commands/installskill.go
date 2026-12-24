package commands

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/readers"
	"github.com/lightsagehq/lightsage-cli/internal/local/skill"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
)

const SkillsRepo = "https://github.com/lightsagehq/lightsage-skills.git"

type skillDirs struct{ user, project, marker string }

// skillDirsFor is where each agent loads Skills from: in the user's home, or in the project.
var skillDirsFor = map[types.Harness]skillDirs{
	types.ClaudeCode: {".claude/skills", ".claude/skills", ".claude"},
	types.Codex:      {".agents/skills", ".agents/skills", ".codex"},
	types.OpenCode:   {".config/opencode/skills", ".opencode/skills", ".config/opencode"},
	types.Pi:         {".pi/agent/skills", ".pi/skills", ".pi"},
}

type SkillCopy struct {
	Skill   string         `json:"skill"`
	Harness *types.Harness `json:"harness"`
	From    string         `json:"from"`
	To      string         `json:"to"`
	dir     string
	data    []byte
}

type skillTarget struct {
	harness *types.Harness
	dir     string
}

func detectHarnesses(home string) []types.Harness {
	out := []types.Harness{}
	for _, h := range agents.Harnesses {
		if _, err := os.Stat(filepath.Join(home, skillDirsFor[h].marker)); err == nil {
			out = append(out, h)
		}
	}
	return out
}

func gitCloneShallow(ctx context.Context, url, dest string) error {
	c := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--quiet", url, dest)
	c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return failure("git clone %s failed: %s", url, msg)
	}
	return nil
}

func skillTargets(cmd *cobra.Command, cwd, home string) ([]skillTarget, error) {
	if dir, _ := cmd.Flags().GetString("dir"); dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		return []skillTarget{{dir: dir}}, nil
	}
	names := []string{}
	for _, h := range agents.Harnesses {
		names = append(names, string(h))
	}
	var harnesses []types.Harness
	if agent, _ := cmd.Flags().GetString("agent"); agent != "" {
		if !agents.IsHarness(agent) {
			return nil, usageError("Unknown agent %q. Use %s", agent, join(names))
		}
		harnesses = []types.Harness{types.Harness(agent)}
	} else if harnesses = detectHarnesses(home); len(harnesses) == 0 {
		return nil, setupError("No coding agent found in %s. Pass --agent (%s) or --dir", home, join(names))
	}
	project, _ := cmd.Flags().GetBool("project")
	seen := map[string]bool{}
	out := []skillTarget{}
	for _, h := range harnesses {
		dir := filepath.Join(home, skillDirsFor[h].user)
		if project {
			dir = filepath.Join(cwd, skillDirsFor[h].project)
		}
		if seen[dir] {
			continue
		}
		seen[dir] = true
		out = append(out, skillTarget{harness: &h, dir: dir})
	}
	return out, nil
}

func copyDir(from, to string) error {
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	return filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(from, p)
		target := filepath.Join(to, rel)
		if e.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !e.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func (c SkillCopy) apply() error {
	if c.data != nil {
		if err := os.RemoveAll(c.To); err != nil {
			return err
		}
		if err := os.MkdirAll(c.To, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(c.To, "SKILL.md"), c.data, 0o644)
	}
	return copyDir(c.dir, c.To)
}

func runInstallSkill(cmd *cobra.Command, _ []string, d Deps) error {
	g := globalsOf(cmd, d)
	home := d.Home
	targets, err := skillTargets(cmd, g.cwd, home)
	if err != nil {
		return err
	}
	type source struct {
		name, from, dir string
		data            []byte
	}
	sources := []source{{name: skill.Name, from: "lightsage (built in)", data: []byte(skill.SKILL())}}
	fromGithub, _ := cmd.Flags().GetBool("from-github")
	if fromGithub {
		temp, err := os.MkdirTemp("", "lightsage-skills-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp)
		repo := filepath.Join(temp, "repo")
		if err := d.GitClone(cmd.Context(), SkillsRepo, repo); err != nil {
			return err
		}
		root, depth := repo, 4
		if info, err := os.Stat(filepath.Join(repo, "skills")); err == nil && info.IsDir() {
			root, depth = filepath.Join(repo, "skills"), 2
		}
		found, err := readers.FindSkills(root, depth)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return failure("No SKILL.md found in %s", SkillsRepo)
		}
		// Keep the local workflow matched to this binary, even on a repository refresh.
		for _, s := range found {
			if slices.ContainsFunc(sources, func(r source) bool { return r.name == s.Name }) {
				continue
			}
			rel, _ := filepath.Rel(repo, s.Path)
			sources = append(sources, source{name: s.Name, from: strings.TrimSuffix(SkillsRepo, ".git") + "/" + filepath.ToSlash(rel), dir: s.Path})
		}
	}
	slices.SortFunc(sources, func(a, b source) int { return strings.Compare(a.name, b.name) })

	copies := []SkillCopy{}
	for _, t := range targets {
		for _, s := range sources {
			copies = append(copies, SkillCopy{Skill: s.name, Harness: t.harness, From: s.from, To: filepath.Join(t.dir, s.name), dir: s.dir, data: s.data})
		}
	}
	dry, _ := cmd.Flags().GetBool("dry-run")
	if !dry {
		for _, c := range copies {
			if err := c.apply(); err != nil {
				return err
			}
		}
	}
	shown := func(p string) string {
		if home != "" && strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
		return p
	}
	verb := "Installed"
	if dry {
		verb = "Would copy"
	}
	lines := []string{}
	for _, t := range targets {
		names := []string{}
		for _, c := range copies {
			if filepath.Dir(c.To) == t.dir {
				names = append(names, c.Skill)
			}
		}
		line := fmt.Sprintf("%s %s to %s", verb, join(names), shown(t.dir))
		if t.harness != nil {
			line += fmt.Sprintf(" (%s)", *t.harness)
		}
		lines = append(lines, line)
	}
	src := "built in"
	if fromGithub {
		src = SkillsRepo
	}
	return emit(cmd, map[string]any{"dryRun": dry, "source": src, "copies": copies}, strings.Join(lines, "\n"))
}
