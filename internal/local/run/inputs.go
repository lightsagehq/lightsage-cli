package run

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const InputsDir = "/opt/lightsage/inputs"

var DocsDir = docker.BoxWorkdir + "/docs"

type SetupStep struct {
	Label   string
	Command string
}

// RunSetup is what a run's box needs besides the agent: inputs for its eval kind and the user's named secrets.
type RunSetup struct {
	Mounts []types.Mount
	Files  []types.BoxFile
	// First runs in the empty workspace, before any file is put in the box: the eval's own setup, so a
	// create command finds an empty folder.
	First []SetupStep
	// Steps run in the box, in order, after the files are in and before the agent starts.
	Steps []SetupStep
	// Env holds secret values for the box's environment.
	Env map[string]string
	// Notes are added to the prompt so the agent knows where the inputs are.
	Notes []string
	// MCPServers names the run's MCP servers, for adapters that read tool names by server.
	MCPServers []string
}

type SetupContext struct {
	Config *types.Config
	// BaseDir is the folder that the config's relative paths resolve from.
	BaseDir string
	Driver  *agents.Driver
	// Env is the host environment that named secrets are read from.
	Env               map[string]string
	AllowOutsidePaths bool
}

func emptySetup() *RunSetup {
	return &RunSetup{Mounts: []types.Mount{}, Files: []types.BoxFile{}, First: []SetupStep{}, Steps: []SetupStep{}, Env: map[string]string{}, Notes: []string{}, MCPServers: []string{}}
}

func secretValue(c SetupContext, name string) string {
	if name == "" {
		return ""
	}
	v := c.Env[name]
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return v
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func safeName(file string) string {
	if n := unsafeChars.ReplaceAllString(filepath.Base(file), "_"); n != "" {
		return n
	}
	return "input"
}

var urlPattern = regexp.MustCompile(`(?i)^https?://`)

func isURL(v string) bool { return urlPattern.MatchString(v) }

type walked struct{ full, rel string }

func walk(dir string) ([]walked, error) {
	out := []walked{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && p != dir && (e.Name() == ".git" || e.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if e.Type().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, walked{p, filepath.ToSlash(rel)})
		}
		return nil
	})
	return out, err
}

func MCPServerFor(e types.CustomEval, c SetupContext) types.MCPServer {
	m := e.MCP
	if m.URL != "" {
		headers := map[string]string{}
		if token := secretValue(c, m.TokenEnv); token != "" {
			headers["Authorization"] = "Bearer " + token
		}
		return types.MCPServer{Name: m.Name, Transport: "http", URL: m.URL, Headers: headers}
	}
	words := capture.ShellWords(m.Command)
	command, args := "", []string{}
	if len(words) > 0 {
		command, args = words[0], words[1:]
	}
	env := map[string]string{}
	for _, name := range m.Env {
		if v := secretValue(c, name); v != "" {
			env[name] = v
		}
	}
	return types.MCPServer{Name: m.Name, Transport: "stdio", Command: command, Args: args, Env: env}
}

// Setup builds the box inputs for a run. Discovery and preference runs get only the named secrets.
func Setup(r types.Run, c SetupContext) (*RunSetup, error) {
	setup := emptySetup()
	for _, name := range c.Config.Secrets {
		if v := secretValue(c, name); v != "" {
			setup.Env[name] = v
		}
	}
	if r.Kind != types.Experience {
		return setup, nil
	}
	i := slices.IndexFunc(c.Config.Evals, func(e types.CustomEval) bool { return e.ID == r.ItemID })
	if i < 0 {
		return nil, fmt.Errorf("No eval %q in the config", r.ItemID)
	}
	e := c.Config.Evals[i]
	resolve := func(p string) (string, error) { return config.ResolvePath(c.BaseDir, p, c.AllowOutsidePaths) }
	for _, command := range e.Setup {
		setup.First = append(setup.First, SetupStep{"Setup", command})
	}

	switch e.Kind {
	case types.KindCLI:
		if e.CLI.Install != "" {
			setup.Steps = append(setup.Steps, SetupStep{"CLI install", e.CLI.Install})
		}
		if e.CLI.BinaryDir != "" {
			host, err := resolve(e.CLI.BinaryDir)
			if err != nil {
				return nil, err
			}
			boxDir := InputsDir + "/bin"
			setup.Mounts = append(setup.Mounts, types.Mount{HostPath: host, BoxPath: boxDir, ReadOnly: true})
			setup.Steps = append(setup.Steps, SetupStep{"CLI install", "lightsage-install-bin " + boxDir})
		}
		if e.CLI.Tarball != "" {
			host, err := resolve(e.CLI.Tarball)
			if err != nil {
				return nil, err
			}
			boxFile := InputsDir + "/" + safeName(e.CLI.Tarball)
			setup.Mounts = append(setup.Mounts, types.Mount{HostPath: host, BoxPath: boxFile, ReadOnly: true})
			setup.Steps = append(setup.Steps, SetupStep{"CLI install", "npm install -g --no-audit --no-fund " + agents.ShellQuote(boxFile)})
		}
	case types.KindAPI:
		a := e.API
		if isURL(a.OpenAPI) {
			setup.Notes = append(setup.Notes, fmt.Sprintf("The API's OpenAPI spec is at %s.", a.OpenAPI))
		} else {
			ext := filepath.Ext(a.OpenAPI)
			if ext == "" {
				ext = ".yaml"
			}
			host, err := resolve(a.OpenAPI)
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(host)
			if err != nil {
				return nil, err
			}
			setup.Files = append(setup.Files, types.BoxFile{Path: docker.BoxWorkdir + "/openapi" + ext, Data: data})
			setup.Notes = append(setup.Notes, fmt.Sprintf("The API's OpenAPI spec is in ./openapi%s.", ext))
		}
		setup.Notes = append(setup.Notes, fmt.Sprintf("The API's base URL is %s.", a.BaseURL))
		if a.KeyEnv != "" {
			setup.Notes = append(setup.Notes, fmt.Sprintf("A test API key is in the %s environment variable.", a.KeyEnv))
		}
	case types.KindSDK:
		target := e.SDK.Package
		if e.SDK.Path != "" {
			host, err := resolve(e.SDK.Path)
			if err != nil {
				return nil, err
			}
			target = InputsDir + "/sdk/" + safeName(e.SDK.Path)
			setup.Mounts = append(setup.Mounts, types.Mount{HostPath: host, BoxPath: target, ReadOnly: true})
		}
		command := "pip install --user --quiet " + agents.ShellQuote(target)
		if e.SDK.Ecosystem == "npm" {
			command = fmt.Sprintf("cd %s && npm install --no-audit --no-fund %s", docker.BoxWorkdir, agents.ShellQuote(target))
		}
		setup.Steps = append(setup.Steps, SetupStep{"SDK install", command})
	case types.KindMCP:
		server := MCPServerFor(e, c)
		setup.Files = append(setup.Files, c.Driver.MCPConfig([]types.MCPServer{server}, docker.BoxWorkdir)...)
		setup.MCPServers = append(setup.MCPServers, server.Name)
	case types.KindSkill:
		dir, err := resolve(e.Skill.Path)
		if err != nil {
			return nil, err
		}
		files, err := agents.SkillFiles(c.Driver, dir, "")
		if err != nil {
			return nil, err
		}
		setup.Files = append(setup.Files, files...)
	case types.KindDocs:
		local := false
		for _, file := range e.Docs.Files {
			if isURL(file) {
				setup.Notes = append(setup.Notes, "Docs: "+file)
				continue
			}
			local = true
			full, err := resolve(file)
			if err != nil {
				return nil, err
			}
			info, err := os.Stat(full)
			if err != nil {
				return nil, err
			}
			entries := []walked{{full, filepath.Base(full)}}
			if info.IsDir() {
				if entries, err = walk(full); err != nil {
					return nil, err
				}
			}
			for _, entry := range entries {
				data, err := os.ReadFile(entry.full)
				if err != nil {
					return nil, err
				}
				setup.Files = append(setup.Files, types.BoxFile{Path: DocsDir + "/" + entry.rel, Data: data})
			}
		}
		if local {
			setup.Notes = append(setup.Notes, "The product's docs are in ./docs.")
		}
		if e.Docs.URL != "" {
			setup.Notes = append(setup.Notes, fmt.Sprintf("The product's docs are at %s.", e.Docs.URL))
		}
	}
	return setup, nil
}

func PromptWithNotes(prompt string, notes []string) string {
	if len(notes) == 0 {
		return prompt
	}
	return prompt + "\n\n" + strings.Join(notes, "\n")
}
