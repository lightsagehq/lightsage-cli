package types

import (
	"context"
	"errors"
)

type Harness string

const (
	ClaudeCode Harness = "claude-code"
	Codex      Harness = "codex"
	OpenCode   Harness = "opencode"
	Pi         Harness = "pi"
)

// AgentID is `<harness>:<public model>`, e.g. `claude-code:claude-sonnet-5-5`.
type AgentID string

type AgentRef struct {
	ID      AgentID
	Harness Harness
	Model   string
}

type Brand struct {
	Name    string   `json:"name" yaml:"name"`
	Domain  string   `json:"domain" yaml:"domain"`
	Aliases []string `json:"aliases" yaml:"aliases"`
}

type Competitor struct {
	Name    string   `json:"name" yaml:"name"`
	Domain  string   `json:"domain,omitempty" yaml:"domain,omitempty"`
	Aliases []string `json:"aliases" yaml:"aliases"`
}

// Entity is a brand or a competitor: anything an answer can mention.
type Entity struct {
	Name    string
	Domain  string
	Aliases []string
}

func (b Brand) Entity() Entity { return Entity{Name: b.Name, Domain: b.Domain, Aliases: b.Aliases} }
func (c Competitor) Entity() Entity {
	return Entity{Name: c.Name, Domain: c.Domain, Aliases: c.Aliases}
}

type DiscoveryPrompt struct {
	ID      string `json:"id" yaml:"id"`
	Text    string `json:"text" yaml:"text"`
	Topic   string `json:"topic" yaml:"topic"`
	Branded bool   `json:"branded" yaml:"branded"`
}

type PreferenceEval struct {
	ID         string `json:"id" yaml:"id"`
	Prompt     string `json:"prompt" yaml:"prompt"`
	Competitor string `json:"competitor" yaml:"competitor"`
}

type EvalKind string

const (
	KindCLI    EvalKind = "cli"
	KindAPI    EvalKind = "api"
	KindSDK    EvalKind = "sdk"
	KindMCP    EvalKind = "mcp"
	KindSkill  EvalKind = "skill"
	KindDocs   EvalKind = "docs"
	KindCustom EvalKind = "custom"
)

var EvalKinds = []EvalKind{KindCLI, KindAPI, KindSDK, KindMCP, KindSkill, KindDocs, KindCustom}

// RuleCheck is a deterministic check on what the agent did. Patterns are regular expressions.
type RuleCheck struct {
	Type         string `json:"type" yaml:"type"`
	Pattern      string `json:"pattern,omitempty" yaml:"pattern,omitempty"`
	Tool         string `json:"tool,omitempty" yaml:"tool,omitempty"`
	WithoutError *bool  `json:"withoutError,omitempty" yaml:"withoutError,omitempty"`
	Method       string `json:"method,omitempty" yaml:"method,omitempty"`
	Path         string `json:"path,omitempty" yaml:"path,omitempty"`
	Status       *int   `json:"status,omitempty" yaml:"status,omitempty"`
	URL          string `json:"url,omitempty" yaml:"url,omitempty"`
	Skill        string `json:"skill,omitempty" yaml:"skill,omitempty"`
}

type CLIInputs struct {
	Install   string `json:"install,omitempty" yaml:"install,omitempty"`
	BinaryDir string `json:"binaryDir,omitempty" yaml:"binaryDir,omitempty"`
	Tarball   string `json:"tarball,omitempty" yaml:"tarball,omitempty"`
	Bin       string `json:"bin,omitempty" yaml:"bin,omitempty"`
}

type APIInputs struct {
	OpenAPI string `json:"openapi" yaml:"openapi"`
	BaseURL string `json:"baseUrl" yaml:"baseUrl"`
	KeyEnv  string `json:"keyEnv,omitempty" yaml:"keyEnv,omitempty"`
}

type SDKInputs struct {
	Ecosystem string `json:"ecosystem" yaml:"ecosystem"`
	Package   string `json:"package,omitempty" yaml:"package,omitempty"`
	Path      string `json:"path,omitempty" yaml:"path,omitempty"`
}

type MCPInputs struct {
	Name     string   `json:"name" yaml:"name"`
	Command  string   `json:"command,omitempty" yaml:"command,omitempty"`
	URL      string   `json:"url,omitempty" yaml:"url,omitempty"`
	TokenEnv string   `json:"tokenEnv,omitempty" yaml:"tokenEnv,omitempty"`
	Env      []string `json:"env" yaml:"env"`
}

type SkillInputs struct {
	Path string `json:"path" yaml:"path"`
}

type DocsInputs struct {
	Files []string `json:"files" yaml:"files"`
	URL   string   `json:"url,omitempty" yaml:"url,omitempty"`
}

// CustomEval is one Agent Experience eval. Exactly the inputs of its Kind are set.
type CustomEval struct {
	ID       string      `json:"id" yaml:"id"`
	Name     string      `json:"name" yaml:"name"`
	Kind     EvalKind    `json:"kind" yaml:"kind"`
	Prompt   string      `json:"prompt" yaml:"prompt"`
	Criteria []string    `json:"criteria" yaml:"criteria"`
	Rules    []RuleCheck `json:"rules" yaml:"rules"`
	// Setup holds shell commands that run in the empty workspace before the agent, such as a framework's create command.
	Setup []string     `json:"setup,omitempty" yaml:"setup,omitempty"`
	CLI   *CLIInputs   `json:"cli,omitempty" yaml:"cli,omitempty"`
	API   *APIInputs   `json:"api,omitempty" yaml:"api,omitempty"`
	SDK   *SDKInputs   `json:"sdk,omitempty" yaml:"sdk,omitempty"`
	MCP   *MCPInputs   `json:"mcp,omitempty" yaml:"mcp,omitempty"`
	Skill *SkillInputs `json:"skill,omitempty" yaml:"skill,omitempty"`
	Docs  *DocsInputs  `json:"docs,omitempty" yaml:"docs,omitempty"`
}

// Thresholds fail a CI run: misses allowed per score, as a count or a percentage.
type Thresholds map[RunKind]Threshold

type Threshold struct {
	Value   float64 `json:"value"`
	Percent bool    `json:"percent"`
}

type Config struct {
	Version     int               `json:"version"`
	Brand       Brand             `json:"brand"`
	Competitors []Competitor      `json:"competitors"`
	Agents      []AgentID         `json:"agents"`
	Samples     int               `json:"samples"`
	Parallel    int               `json:"parallel"`
	Secrets     []string          `json:"secrets"`
	FailOn      []string          `json:"failOn,omitempty"`
	Prompts     []DiscoveryPrompt `json:"prompts"`
	Preference  []PreferenceEval  `json:"preference"`
	Evals       []CustomEval      `json:"evals"`
}

type ConfigIssue struct {
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Message  string `json:"message"`
}

type RunOutput struct {
	Text     string
	ExitCode int
	TimedOut bool
}

type RunOptions struct {
	Timeout float64
	Cwd     string
	Env     map[string]string
	OnLine  func(line string, stream string)
}

var ErrBoxFileMissing = errors.New("no such file in the container")

// Box is one container: everything a run does in it goes through Run, Put and Get.
type Box interface {
	ID() string
	Run(ctx context.Context, command string, opts RunOptions) (RunOutput, error)
	Put(ctx context.Context, path string, data []byte, secret bool) error
	Get(ctx context.Context, path string) ([]byte, error)
	Close() error
}

type Mount struct {
	HostPath string
	BoxPath  string
	ReadOnly bool
}

type BoxSpec struct {
	Image    string
	Env      map[string]string
	Mounts   []Mount
	Workdir  string
	Platform string
	Labels   map[string]string
	Lifetime float64
}

type Runner interface {
	Name() string
	Available(ctx context.Context) error
	Create(ctx context.Context, spec BoxSpec) (Box, error)
	RemoveOrphans(ctx context.Context) int
}

type BoxFile struct {
	Path   string
	Data   []byte
	Secret bool
}

// RefreshableLogin is a login file with single-use refresh tokens, copied into the box and saved back.
type RefreshableLogin struct {
	HostPath string
	BoxPath  string
	Expiry   func(data string) *int64
	// ToBox turns the host file into the box's file; nil copies it as it is.
	ToBox func(host string) string
	// FromBox turns the box's file after a run into the new host file, given the host file now; nil copies it back.
	FromBox func(box, host string) string
}

// AgentCredentials holds what a signed-in agent needs in the box. Env values and files are secrets.
type AgentCredentials struct {
	Source    string
	Env       map[string]string
	Mounts    []Mount
	Files     []BoxFile
	ExpiresAt *int64
	Login     *RefreshableLogin
	// Kinds of login present, e.g. "chatgpt", "claude-subscription", "anthropic-key".
	Logins []string
	// ForModel returns the credentials runs of model use; nil means these.
	ForModel func(model string) *AgentCredentials
	// ChatGPTAccount names the ChatGPT login in Codex's auth.json these credentials run OpenAI models on;
	// "" when they don't use it.
	ChatGPTAccount string
	// PlanModels are the OpenAI models that login's plan can run, Codex's default first; nil when unknown.
	PlanModels []string
	// PlanAuth is a Codex auth.json for asking which models the plan offers, when the ChatGPT login is the
	// agent's own rather than Codex's; "" otherwise.
	PlanAuth string
}

// CredentialsFor returns the credentials runs of model use.
func CredentialsFor(c *AgentCredentials, model string) *AgentCredentials {
	if c == nil || c.ForModel == nil {
		return c
	}
	return c.ForModel(model)
}

type HostEnv struct {
	Home     string
	Platform string
	Env      map[string]string
}

type MCPServer struct {
	Name      string
	Transport string
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
	Headers   map[string]string
}

type InvocationInput struct {
	Prompt    string
	Model     string
	Workdir   string
	WebSearch bool
	NoTools   bool
}

type Invocation struct {
	Command string
	Files   []BoxFile
}

type Parser interface {
	Push(line string) []Event
	End() []Event
}

type Adapter interface {
	ID() string
	NewParser() Parser
}

type SearchResult struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

type Usage struct {
	InputTokens  *float64 `json:"inputTokens,omitempty"`
	OutputTokens *float64 `json:"outputTokens,omitempty"`
	CostUSD      *float64 `json:"costUsd,omitempty"`
}

// Event is one transcript event. Type picks which fields are set.
type Event struct {
	Seq      int            `json:"seq"`
	At       string         `json:"at,omitempty"`
	CallID   string         `json:"callId,omitempty"`
	Type     string         `json:"type"`
	Role     string         `json:"role,omitempty"`
	Text     string         `json:"text,omitempty"`
	Name     string         `json:"name,omitempty"`
	Input    any            `json:"input,omitempty"`
	Output   string         `json:"output,omitempty"`
	IsError  bool           `json:"isError,omitempty"`
	Cmd      string         `json:"cmd,omitempty"`
	ExitCode *int           `json:"exitCode,omitempty"`
	TimedOut bool           `json:"timedOut,omitempty"`
	Query    string         `json:"query,omitempty"`
	Results  []SearchResult `json:"results,omitempty"`
	URL      string         `json:"url,omitempty"`
	Status   *int           `json:"status,omitempty"`
	OK       bool           `json:"ok,omitempty"`
	Server   string         `json:"server,omitempty"`
	Tool     string         `json:"tool,omitempty"`
	Args     any            `json:"args,omitempty"`
	Error    string         `json:"error,omitempty"`
	Method   string         `json:"method,omitempty"`
	Message  string         `json:"message,omitempty"`
	Usage    *Usage         `json:"usage,omitempty"`
}

type TranscriptMeta struct {
	RunID     string  `json:"runId"`
	Agent     AgentID `json:"agent"`
	StartedAt string  `json:"startedAt"`
	EndedAt   string  `json:"endedAt"`
	ExitCode  *int    `json:"exitCode"`
	TimedOut  bool    `json:"timedOut"`
}

type Transcript struct {
	Meta   TranscriptMeta `json:"meta"`
	Events []Event        `json:"events"`
}

type BrandMention struct {
	Brand       string `json:"brand"`
	IsOwnBrand  bool   `json:"isOwnBrand"`
	Position    int    `json:"position"`
	Rank        int    `json:"rank,omitempty"`
	Recommended bool   `json:"recommended"`
	Seq         int    `json:"seq"`
}

type CaptureSearch struct {
	Seq     int            `json:"seq"`
	Query   string         `json:"query"`
	Results []SearchResult `json:"results"`
}

type CapturePage struct {
	Seq   int    `json:"seq"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

type CaptureCommand struct {
	Seq             int    `json:"seq"`
	Cmd             string `json:"cmd"`
	ExitCode        *int   `json:"exitCode"`
	BlockedOnPrompt bool   `json:"blockedOnPrompt"`
}

type CaptureMCPCall struct {
	Seq     int    `json:"seq"`
	Server  string `json:"server"`
	Tool    string `json:"tool"`
	IsError bool   `json:"isError"`
	Error   string `json:"error,omitempty"`
}

type CaptureHTTPCall struct {
	Seq    int    `json:"seq"`
	Method string `json:"method"`
	Path   string `json:"path"`
	URL    string `json:"url"`
	Status *int   `json:"status"`
}

type CaptureSkill struct {
	Seq   int    `json:"seq"`
	Skill string `json:"skill"`
}

type Capture struct {
	Searches   []CaptureSearch   `json:"searches"`
	PagesRead  []CapturePage     `json:"pagesRead"`
	PagesCited []CapturePage     `json:"pagesCited"`
	Mentions   []BrandMention    `json:"mentions"`
	Commands   []CaptureCommand  `json:"commands"`
	MCPCalls   []CaptureMCPCall  `json:"mcpCalls"`
	HTTPCalls  []CaptureHTTPCall `json:"httpCalls"`
	SkillsUsed []CaptureSkill    `json:"skillsUsed"`
}

type RunKind string

const (
	Discovery  RunKind = "discovery"
	Preference RunKind = "preference"
	Experience RunKind = "experience"
)

var RunKinds = []RunKind{Discovery, Preference, Experience}

type Run struct {
	ID       string   `json:"id"`
	Kind     RunKind  `json:"kind"`
	ItemID   string   `json:"itemId"`
	EvalKind EvalKind `json:"evalKind,omitempty"`
	Agent    AgentID  `json:"agent"`
	Sample   int      `json:"sample"`
	Prompt   string   `json:"prompt"`
}

type RuleVerdict struct {
	RuleID  string `json:"ruleId"`
	Pass    bool   `json:"pass"`
	Message string `json:"message"`
	Seqs    []int  `json:"seqs"`
}

type JudgeVerdict struct {
	Criterion string `json:"criterion"`
	Pass      *bool  `json:"pass"`
	Reason    string `json:"reason"`
	Seqs      []int  `json:"seqs"`
}

type PreferenceOutcome struct {
	Winner  string   `json:"winner"`
	Reasons []string `json:"reasons"`
	Seqs    []int    `json:"seqs"`
}

type RunStatus string

const (
	StatusCompleted RunStatus = "completed"
	StatusTimedOut  RunStatus = "timed_out"
	StatusError     RunStatus = "error"
)

type RunResult struct {
	Run            Run                `json:"run"`
	Status         RunStatus          `json:"status"`
	Error          string             `json:"error,omitempty"`
	TranscriptPath string             `json:"transcriptPath"`
	Capture        Capture            `json:"capture"`
	RuleVerdicts   []RuleVerdict      `json:"ruleVerdicts"`
	JudgeVerdicts  []JudgeVerdict     `json:"judgeVerdicts"`
	Preference     *PreferenceOutcome `json:"preference,omitempty"`
	Miss           bool               `json:"miss"`
	Findings       []Finding          `json:"findings"`
	DurationMs     int64              `json:"durationMs"`
	// WorkspaceFiles lists the files in the workspace at the end of the run; nil when they weren't listed.
	WorkspaceFiles []string `json:"workspaceFiles"`
}

type RunRef struct {
	RunID string `json:"runId"`
	Seq   int    `json:"seq,omitempty"`
}

type Finding struct {
	RuleID   string   `json:"ruleId"`
	Score    RunKind  `json:"score"`
	Severity string   `json:"severity"`
	Message  string   `json:"message"`
	Runs     []RunRef `json:"runs"`
	ItemID   string   `json:"itemId,omitempty"`
	Key      string   `json:"key,omitempty"`
}

type ScoreCount struct {
	Misses int `json:"misses"`
	Total  int `json:"total"`
}

type ItemScore struct {
	Kind         RunKind   `json:"kind"`
	ItemID       string    `json:"itemId"`
	EvalKind     EvalKind  `json:"evalKind,omitempty"`
	Misses       int       `json:"misses"`
	Total        int       `json:"total"`
	Name         string    `json:"name,omitempty"`
	TopReason    string    `json:"topReason,omitempty"`
	AgentsMissed []AgentID `json:"agentsMissed,omitempty"`
}

type Scorecard struct {
	SessionID string                 `json:"sessionId"`
	CreatedAt string                 `json:"createdAt"`
	Agents    []AgentID              `json:"agents"`
	Scores    map[RunKind]ScoreCount `json:"scores"`
	Items     []ItemScore            `json:"items"`
	Findings  []Finding              `json:"findings"`
}

type Session struct {
	ID         string    `json:"id"`
	Command    string    `json:"command"`
	StartedAt  string    `json:"startedAt"`
	EndedAt    string    `json:"endedAt,omitempty"`
	Agents     []AgentID `json:"agents"`
	JudgeAgent AgentID   `json:"judgeAgent,omitempty"`
	ConfigHash string    `json:"configHash"`
	RunIDs     []string  `json:"runIds"`
}

type RuleContext struct {
	Config     *Config
	Run        Run
	Transcript Transcript
	Capture    Capture
	Diff       string
	Preference *PreferenceOutcome
}

type RuleIssue struct {
	Message  string
	Severity string
	Seqs     []int
	Key      string
}

type Rule struct {
	ID          string
	Description string
	AppliesTo   []RunKind
	Check       func(ctx RuleContext) []RuleIssue
}

func IntPtr(v int) *int { return &v }

func BoolPtr(v bool) *bool { return &v }
