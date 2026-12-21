package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/readers"
	"github.com/lightsagehq/lightsage-cli/internal/local/run"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/lightsagehq/lightsage-cli/internal/output"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const (
	ExitPassed    = 0
	ExitFailed    = 1
	ExitUsage     = 2
	ExitSetup     = 3
	ExitInterrupt = 130
)

// Error is a local command's error with the exit code it ends the CLI with.
type Error struct {
	Code     int
	msg      string
	rendered bool
}

func (e *Error) Error() string  { return e.msg }
func (e *Error) ExitCode() int  { return e.Code }
func (e *Error) Rendered() bool { return e.rendered }

func usageError(format string, a ...any) error {
	return &Error{Code: ExitUsage, msg: fmt.Sprintf(format, a...)}
}

func setupError(format string, a ...any) error {
	return &Error{Code: ExitSetup, msg: fmt.Sprintf(format, a...)}
}

func failure(format string, a ...any) error {
	return &Error{Code: ExitFailed, msg: fmt.Sprintf(format, a...)}
}

// ExitCode is the exit code a local command's error asks for; ok is false for other errors.
func ExitCode(err error) (int, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.Code, true
	}
	return 0, false
}

// Deps is what commands reach outside the process through; tests swap these.
type Deps struct {
	Runner func() types.Runner
	Detect func(ctx context.Context) []agents.Detected
	// Env is the host environment that named secrets are read from.
	Env           map[string]string
	Image         string
	Stdin         io.Reader
	StdinTTY      bool
	HandleSignals bool
	// APIKey returns the hosted API key `lightsage auth login` saved, or "".
	APIKey func(cmd *cobra.Command) string
	// APIURL returns the hosted API base URL override, or "".
	APIURL      func(cmd *cobra.Command) string
	HTTP        *http.Client
	Version     string
	Home        string
	GitClone    func(ctx context.Context, url, dest string) error
	OpenBrowser func(url string) error
	// SaveAPIKey stores the hosted API key from `auth login --browser`; default SaveAPIKey.
	SaveAPIKey func(key string) (string, error)
	// Read overrides how products are read, for tests.
	Read readers.ReadProductOptions
	// Cwd overrides the working directory, for tests.
	Cwd string
}

func hostEnv() map[string]string {
	return agents.HostFromProcess().Env
}

func DefaultDeps(version string) Deps {
	env := hostEnv()
	home, _ := os.UserHomeDir()
	image := docker.RuntimeImage(nil)
	return Deps{
		Runner: func() types.Runner { return docker.New(docker.Options{}) },
		Detect: func(ctx context.Context) []agents.Detected {
			found := agents.Detect(ctx, agents.HostFromProcess(), nil)
			run.AddPlanModels(ctx, docker.New(docker.Options{}), image, found, run.DefaultPlanCache())
			return found
		},
		Env:           env,
		Image:         image,
		Stdin:         os.Stdin,
		StdinTTY:      term.IsTerminal(int(os.Stdin.Fd())),
		HandleSignals: true,
		APIKey:        apiKeyFromConfig,
		APIURL:        apiURLFromFlags,
		HTTP:          http.DefaultClient,
		Version:       version,
		Home:          home,
		GitClone:      gitCloneShallow,
		OpenBrowser:   openBrowser,
	}
}

type globals struct {
	config       string
	allowOutside bool
	cwd          string
}

func addGlobalFlags(cmd *cobra.Command) {
	cmd.Flags().StringP("config", "c", config.File, "config file")
	cmd.Flags().Bool("allow-outside-paths", false, "let lightsage.yaml name files outside its own folder")
}

func globalsOf(cmd *cobra.Command, d Deps) globals {
	g := globals{config: config.File, cwd: d.Cwd}
	if f := cmd.Flags().Lookup("config"); f != nil {
		g.config = f.Value.String()
	}
	g.allowOutside, _ = cmd.Flags().GetBool("allow-outside-paths")
	if g.cwd == "" {
		g.cwd, _ = os.Getwd()
	}
	return g
}

func (g globals) configPath() string {
	if filepath.IsAbs(g.config) {
		return g.config
	}
	return filepath.Join(g.cwd, g.config)
}

func (g globals) configName() string {
	if rel, err := filepath.Rel(g.cwd, g.configPath()); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return g.config
}

func (g globals) rel(p string) string {
	if rel, err := filepath.Rel(g.cwd, p); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return p
}

func machine(cmd *cobra.Command) bool { return output.IsMachineMode(cmd) }

// emit prints data in the requested machine format, otherwise text. Data goes through JSON first, so
// the output package renders it as plain data rather than as an SDK response envelope.
func emit(cmd *cobra.Command, data any, text string) error {
	if machine(cmd) {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		var plain any
		if err := json.Unmarshal(raw, &plain); err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		err = output.LocalResult(cmd, plain)
		cmd.SetOut(out)
		if buf.Len() > 0 && !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
			buf.WriteByte('\n')
		}
		if _, werr := out.Write(buf.Bytes()); err == nil {
			err = werr
		}
		return err
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), text)
	return err
}

func info(cmd *cobra.Command, format string, a ...any) {
	fmt.Fprintf(cmd.ErrOrStderr(), format+"\n", a...)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func getenv(d Deps) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := d.Env[k]
		return v, ok
	}
}

// render prints a failed command's error the way the output format asks, once.
func render(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: ExitFailed, msg: err.Error()}
	}
	if e.rendered {
		return e
	}
	if machine(cmd) {
		_ = emit(cmd, map[string]any{"error": e.msg, "exit_code": e.Code}, "")
	} else if e.msg != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), e.msg)
	}
	return &Error{Code: e.Code, msg: e.msg, rendered: true}
}

// runE wraps a command so its errors render once and carry their exit code.
func runE(d *Deps, fn func(cmd *cobra.Command, args []string, d Deps) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		return render(cmd, fn(cmd, args, *d))
	}
}

func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError("%s", err.Error())
		}
		return nil
	}
}

func flagError(_ *cobra.Command, err error) error { return usageError("%s", err.Error()) }

func loadRunConfig(g globals) (config.Loaded, error) {
	loaded, err := config.Require(g.configPath(), g.allowOutside)
	if err == nil {
		return loaded, nil
	}
	if config.IsNotExist(err) {
		return loaded, usageError("No %s here. Run `lightsage check <domain>` or `lightsage draft` to write one", g.configName())
	}
	var ce *config.ConfigError
	if errors.As(err, &ce) {
		return loaded, usageError("%s\nFix these, then run lightsage validate", ce.Error())
	}
	return loaded, err
}

func lookupOS(k string) (string, bool) { return os.LookupEnv(k) }

func hasEnv(k string) bool {
	_, ok := os.LookupEnv(k)
	return ok
}

func join(items []string) string { return strings.Join(items, ", ") }

// askLine asks question on stderr and reads one line from stdin; ok is false on EOF.
func askLine(cmd *cobra.Command, d Deps, question string) (string, bool) {
	fmt.Fprint(cmd.ErrOrStderr(), question)
	line, err := bufio.NewReader(d.Stdin).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(cmd.ErrOrStderr())
		return "", false
	}
	return strings.TrimSpace(line), true
}

func dirOf(p string) string { return filepath.Dir(p) }
