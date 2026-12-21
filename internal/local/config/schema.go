package config

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

type schema struct {
	issues []types.ConfigIssue
}

func join(path string, key any) string {
	if path == "" {
		return fmt.Sprint(key)
	}
	return fmt.Sprintf("%s.%v", path, key)
}

func (s *schema) fail(path, format string, args ...any) {
	s.issues = append(s.issues, types.ConfigIssue{Severity: "error", Path: path, Message: fmt.Sprintf(format, args...)})
}

func kindName(v any) string {
	switch v.(type) {
	case nil:
		return "nothing"
	case string:
		return "text"
	case bool:
		return "true/false"
	case int, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", v)
}

func (s *schema) object(path string, v any, allowed ...string) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		s.fail(path, "Expected an object, got %s", kindName(v))
		return nil
	}
	unknown := []string{}
	for k := range m {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		s.fail(path, "Unknown key %q", k)
	}
	return m
}

func (s *schema) text(path string, v any) string {
	str, ok := v.(string)
	if !ok {
		s.fail(path, "Expected text, got %s", kindName(v))
		return ""
	}
	str = strings.TrimSpace(str)
	if str == "" {
		s.fail(path, "Can't be empty")
	}
	return str
}

func (s *schema) required(path string, m map[string]any, key string) (any, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		s.fail(join(path, key), "Required")
		return nil, false
	}
	return v, true
}

func (s *schema) reqText(path string, m map[string]any, key string) string {
	if v, ok := s.required(path, m, key); ok {
		return s.text(join(path, key), v)
	}
	return ""
}

func (s *schema) optText(path string, m map[string]any, key string) string {
	if v, ok := m[key]; ok && v != nil {
		return s.text(join(path, key), v)
	}
	return ""
}

func (s *schema) id(path string, m map[string]any) string {
	id := s.reqText(path, m, "id")
	if id != "" && !idPattern.MatchString(id) {
		s.fail(join(path, "id"), "Use lowercase letters, digits and hyphens, e.g. create-payment-intent")
	}
	return id
}

func (s *schema) list(path string, v any) []any {
	if v == nil {
		return nil
	}
	l, ok := v.([]any)
	if !ok {
		s.fail(path, "Expected a list, got %s", kindName(v))
	}
	return l
}

func (s *schema) texts(path string, v any) []string {
	out := []string{}
	for i, item := range s.list(path, v) {
		out = append(out, s.text(join(path, i), item))
	}
	return out
}

func (s *schema) boolean(path string, v any, fallback bool) bool {
	if v == nil {
		return fallback
	}
	b, ok := v.(bool)
	if !ok {
		s.fail(path, "Expected true or false")
	}
	return b
}

func (s *schema) integer(path string, v any, fallback, min, max int) int {
	if v == nil {
		return fallback
	}
	var n float64
	switch t := v.(type) {
	case int:
		n = float64(t)
	case float64:
		n = t
	default:
		s.fail(path, "Expected a whole number")
		return fallback
	}
	if n != math.Trunc(n) {
		s.fail(path, "Expected a whole number")
		return fallback
	}
	if int(n) < min || int(n) > max {
		s.fail(path, "Must be between %d and %d", min, max)
	}
	return int(n)
}

var ruleKeys = map[string][]string{
	"command_ran":        {"pattern"},
	"command_succeeded":  {"pattern"},
	"no_blocking_prompt": {},
	"mcp_tool_called":    {"tool", "withoutError"},
	"http_call":          {"method", "path", "status"},
	"page_read":          {"url"},
	"skill_used":         {"skill"},
	"file_exists":        {"path"},
	"output_matches":     {"pattern"},
}

var RuleTypes = []string{"command_ran", "command_succeeded", "no_blocking_prompt", "mcp_tool_called", "http_call", "page_read", "skill_used", "file_exists", "output_matches"}

func (s *schema) rule(path string, v any) types.RuleCheck {
	m, ok := v.(map[string]any)
	if !ok {
		s.fail(path, "Expected an object, got %s", kindName(v))
		return types.RuleCheck{}
	}
	t, _ := m["type"].(string)
	keys, known := ruleKeys[t]
	if !known {
		s.fail(join(path, "type"), "Use one of %s", strings.Join(RuleTypes, ", "))
		return types.RuleCheck{}
	}
	s.object(path, v, append([]string{"type"}, keys...)...)
	r := types.RuleCheck{Type: t}
	switch t {
	case "command_ran", "command_succeeded", "output_matches":
		r.Pattern = s.reqText(path, m, "pattern")
	case "mcp_tool_called":
		r.Tool = s.reqText(path, m, "tool")
		if w, ok := m["withoutError"]; ok && w != nil {
			r.WithoutError = types.BoolPtr(s.boolean(join(path, "withoutError"), w, false))
		}
	case "http_call":
		r.Method = s.optText(path, m, "method")
		r.Path = s.reqText(path, m, "path")
		if st, ok := m["status"]; ok && st != nil {
			r.Status = types.IntPtr(s.integer(join(path, "status"), st, 0, 100, 599))
		}
	case "page_read":
		r.URL = s.reqText(path, m, "url")
	case "skill_used":
		r.Skill = s.optText(path, m, "skill")
	case "file_exists":
		r.Path = s.reqText(path, m, "path")
	}
	return r
}

var evalBaseKeys = []string{"id", "name", "kind", "prompt", "criteria", "rules", "setup"}

func (s *schema) eval(path string, v any) (types.CustomEval, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		s.fail(path, "Expected an object, got %s", kindName(v))
		return types.CustomEval{}, false
	}
	kind, _ := m["kind"].(string)
	if !slices.Contains(types.EvalKinds, types.EvalKind(kind)) {
		names := []string{}
		for _, k := range types.EvalKinds {
			names = append(names, string(k))
		}
		s.fail(join(path, "kind"), "Use one of %s", strings.Join(names, ", "))
		return types.CustomEval{}, false
	}
	allowed := append([]string{}, evalBaseKeys...)
	if kind != "custom" {
		allowed = append(allowed, kind)
	}
	s.object(path, v, allowed...)
	e := types.CustomEval{Kind: types.EvalKind(kind), ID: s.id(path, m), Name: s.reqText(path, m, "name"), Prompt: s.reqText(path, m, "prompt")}
	e.Criteria = s.texts(join(path, "criteria"), m["criteria"])
	if setup := s.texts(join(path, "setup"), m["setup"]); len(setup) > 0 {
		e.Setup = setup
	}
	e.Rules = []types.RuleCheck{}
	for i, r := range s.list(join(path, "rules"), m["rules"]) {
		e.Rules = append(e.Rules, s.rule(join(join(path, "rules"), i), r))
	}
	if kind == "custom" {
		return e, true
	}
	raw, present := s.required(path, m, kind)
	if !present {
		return e, true
	}
	at := join(path, kind)
	switch e.Kind {
	case types.KindCLI:
		in := s.object(at, raw, "install", "binaryDir", "tarball", "bin")
		e.CLI = &types.CLIInputs{Install: s.optText(at, in, "install"), BinaryDir: s.optText(at, in, "binaryDir"), Tarball: s.optText(at, in, "tarball"), Bin: s.optText(at, in, "bin")}
	case types.KindAPI:
		in := s.object(at, raw, "openapi", "baseUrl", "keyEnv")
		e.API = &types.APIInputs{OpenAPI: s.reqText(at, in, "openapi"), BaseURL: s.reqText(at, in, "baseUrl"), KeyEnv: s.optText(at, in, "keyEnv")}
	case types.KindSDK:
		in := s.object(at, raw, "ecosystem", "package", "path")
		eco := s.reqText(at, in, "ecosystem")
		if eco != "" && eco != "npm" && eco != "pypi" {
			s.fail(join(at, "ecosystem"), "Use npm or pypi")
		}
		e.SDK = &types.SDKInputs{Ecosystem: eco, Package: s.optText(at, in, "package"), Path: s.optText(at, in, "path")}
	case types.KindMCP:
		in := s.object(at, raw, "name", "command", "url", "tokenEnv", "env")
		e.MCP = &types.MCPInputs{Name: s.reqText(at, in, "name"), Command: s.optText(at, in, "command"), URL: s.optText(at, in, "url"), TokenEnv: s.optText(at, in, "tokenEnv"), Env: s.texts(join(at, "env"), in["env"])}
	case types.KindSkill:
		in := s.object(at, raw, "path")
		e.Skill = &types.SkillInputs{Path: s.reqText(at, in, "path")}
	case types.KindDocs:
		in := s.object(at, raw, "files", "url")
		e.Docs = &types.DocsInputs{Files: s.texts(join(at, "files"), in["files"]), URL: s.optText(at, in, "url")}
	}
	return e, true
}

var topKeys = []string{"$schema", "version", "brand", "competitors", "agents", "samples", "parallel", "secrets", "failOn", "prompts", "preference", "evals"}

// fromValue reads a decoded YAML document into a Config, applying defaults. Any issue means the file can't be used.
func fromValue(v any) (*types.Config, []types.ConfigIssue) {
	if v == nil {
		v = map[string]any{}
	}
	s := &schema{}
	m := s.object("", v, topKeys...)
	if m == nil {
		return nil, s.issues
	}
	c := &types.Config{Version: 1}
	if ver, ok := m["version"]; ok && ver != nil {
		if n, ok := ver.(int); !ok || n != 1 {
			s.fail("version", "Only version 1 is supported")
		}
	}
	if raw, ok := s.required("", m, "brand"); ok {
		b := s.object("brand", raw, "name", "domain", "aliases")
		if b != nil {
			c.Brand = types.Brand{Name: s.reqText("brand", b, "name"), Domain: s.reqText("brand", b, "domain"), Aliases: s.texts("brand.aliases", b["aliases"])}
		}
	}
	c.Competitors = []types.Competitor{}
	for i, raw := range s.list("competitors", m["competitors"]) {
		at := join("competitors", i)
		if name, ok := raw.(string); ok {
			c.Competitors = append(c.Competitors, types.Competitor{Name: s.text(at, name), Aliases: []string{}})
			continue
		}
		o := s.object(at, raw, "name", "domain", "aliases")
		if o != nil {
			c.Competitors = append(c.Competitors, types.Competitor{Name: s.reqText(at, o, "name"), Domain: s.optText(at, o, "domain"), Aliases: s.texts(join(at, "aliases"), o["aliases"])})
		}
	}
	c.Agents = []types.AgentID{}
	for i, raw := range s.list("agents", m["agents"]) {
		at := join("agents", i)
		id := s.text(at, raw)
		if _, ok := agents.ParseID(id); !ok && id != "" {
			s.fail(at, "Use an agent ID like claude-code:claude-sonnet-5-5 (harness: claude-code, codex, opencode or pi)")
		}
		c.Agents = append(c.Agents, types.AgentID(id))
	}
	c.Samples = s.integer("samples", m["samples"], 3, 1, 20)
	c.Parallel = s.integer("parallel", m["parallel"], 2, 1, 16)
	c.Secrets = s.texts("secrets", m["secrets"])
	c.FailOn = s.texts("failOn", m["failOn"])
	c.Prompts = []types.DiscoveryPrompt{}
	for i, raw := range s.list("prompts", m["prompts"]) {
		at := join("prompts", i)
		o := s.object(at, raw, "id", "text", "topic", "branded")
		if o != nil {
			c.Prompts = append(c.Prompts, types.DiscoveryPrompt{ID: s.id(at, o), Text: s.reqText(at, o, "text"), Topic: s.reqText(at, o, "topic"), Branded: s.boolean(join(at, "branded"), o["branded"], false)})
		}
	}
	c.Preference = []types.PreferenceEval{}
	for i, raw := range s.list("preference", m["preference"]) {
		at := join("preference", i)
		o := s.object(at, raw, "id", "prompt", "competitor")
		if o != nil {
			c.Preference = append(c.Preference, types.PreferenceEval{ID: s.id(at, o), Prompt: s.reqText(at, o, "prompt"), Competitor: s.reqText(at, o, "competitor")})
		}
	}
	c.Evals = []types.CustomEval{}
	for i, raw := range s.list("evals", m["evals"]) {
		if e, ok := s.eval(join("evals", i), raw); ok {
			c.Evals = append(c.Evals, e)
		}
	}
	if len(s.issues) > 0 {
		return nil, s.issues
	}
	return c, nil
}
