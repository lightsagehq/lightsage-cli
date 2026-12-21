package commands

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/draft"
	"github.com/lightsagehq/lightsage-cli/internal/local/store"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var inputLabel = map[types.EvalKind]string{
	types.KindCLI:   "CLI install",
	types.KindAPI:   "OpenAPI spec and base URL",
	types.KindSDK:   "SDK package",
	types.KindMCP:   "MCP server",
	types.KindSkill: "Skill folder",
	types.KindDocs:  "docs",
}

var (
	nonID      = regexp.MustCompile(`[^a-z0-9]+`)
	edgeDashes = regexp.MustCompile(`^-+|-+$`)
)

func EvalIDFrom(name string) string {
	id := edgeDashes.ReplaceAllString(nonID.ReplaceAllString(strings.ToLower(name), "-"), "")
	if len(id) > 60 {
		cut := id[:60]
		if id[60] != '-' {
			if i := strings.LastIndex(cut, "-"); i > 0 {
				cut = cut[:i]
			}
		}
		id = strings.TrimRight(cut, "-")
	}
	if id == "" {
		return "eval"
	}
	return id
}

func uniqueID(base string, taken map[string]bool) string {
	if !taken[base] {
		return base
	}
	for n := 2; ; n++ {
		if id := fmt.Sprintf("%s-%d", base, n); !taken[id] {
			return id
		}
	}
}

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func cloneNode(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = cloneNode(child)
	}
	return &c
}

func parseConfigDoc(text, configName string) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, usageError("%s can't be read", configName)
	}
	return &doc, doc.Content[0], nil
}

func appendTo(root *yaml.Node, key string, entry *yaml.Node) {
	list := mappingValue(root, key)
	if list == nil || list.Kind != yaml.SequenceNode {
		fresh := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if list != nil {
			*list = *fresh
		} else {
			list = fresh
			root.Content = append(root.Content, scalar(key), list)
		}
	}
	list.Style = 0
	list.Content = append(list.Content, entry)
}

func encodeDoc(doc *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func mapping(pairs ...any) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(pairs); i += 2 {
		var v *yaml.Node
		switch x := pairs[i+1].(type) {
		case *yaml.Node:
			v = x
		case string:
			v = scalar(x)
		}
		m.Content = append(m.Content, scalar(pairs[i].(string)), v)
	}
	return m
}

func sequence(items []string) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, i := range items {
		seq.Content = append(seq.Content, scalar(i))
	}
	return seq
}

// AddEval appends an eval to the config text, keeping its comments. Inputs come from the last eval of the same kind.
func AddEval(text string, cfg *types.Config, kind types.EvalKind, id, name, prompt string, criteria, setup []string, configName string) (string, *yaml.Node, error) {
	doc, root, err := parseConfigDoc(text, configName)
	if err != nil {
		return "", nil, err
	}
	entry := mapping("id", id, "name", name, "kind", string(kind), "prompt", prompt)
	if len(criteria) > 0 {
		entry.Content = append(entry.Content, scalar("criteria"), sequence(criteria))
	}
	if len(setup) > 0 {
		entry.Content = append(entry.Content, scalar("setup"), sequence(setup))
	}
	if kind != types.KindCustom {
		evals := mappingValue(root, "evals")
		source := -1
		for i, e := range cfg.Evals {
			if e.Kind == kind {
				source = i
			}
		}
		if source < 0 || evals == nil || source >= len(evals.Content) {
			return "", nil, usageError("There's no %s eval in %s to take the %s from. Add the first %s eval by hand (see lightsage instructions evals), or use --kind custom", kind, configName, inputLabel[kind], kind)
		}
		inputs := mappingValue(evals.Content[source], string(kind))
		if inputs == nil {
			return "", nil, usageError("The %s eval %q has no %s inputs to copy", kind, cfg.Evals[source].ID, kind)
		}
		entry.Content = append(entry.Content, scalar(string(kind)), cloneNode(inputs))
	}
	appendTo(root, "evals", entry)
	out, err := encodeDoc(doc)
	return out, entry, err
}

// AddPrompt appends an Agent Discovery prompt to the config text, keeping its comments.
func AddPrompt(text string, p types.DiscoveryPrompt, configName string) (string, *yaml.Node, error) {
	doc, root, err := parseConfigDoc(text, configName)
	if err != nil {
		return "", nil, err
	}
	entry := mapping("id", p.ID, "topic", p.Topic, "text", p.Text)
	if p.Branded {
		entry.Content = append(entry.Content, scalar("branded"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
	}
	appendTo(root, "prompts", entry)
	out, err := encodeDoc(doc)
	return out, entry, err
}

// AddPreference appends an Agent Preference eval to the config text, keeping its comments. A new
// competitor is added to competitors too.
func AddPreference(text string, p types.PreferenceEval, newCompetitor *types.Competitor, configName string) (string, *yaml.Node, error) {
	doc, root, err := parseConfigDoc(text, configName)
	if err != nil {
		return "", nil, err
	}
	if c := newCompetitor; c != nil {
		comp := mapping("name", c.Name)
		if c.Domain != "" {
			comp.Content = append(comp.Content, scalar("domain"), scalar(c.Domain))
		}
		if len(c.Aliases) > 0 {
			comp.Content = append(comp.Content, scalar("aliases"), sequence(c.Aliases))
		}
		appendTo(root, "competitors", comp)
	}
	entry := mapping("id", p.ID, "prompt", p.Prompt, "competitor", p.Competitor)
	appendTo(root, "preference", entry)
	out, err := encodeDoc(doc)
	return out, entry, err
}

func looksLikeDomain(v string) bool {
	return strings.Contains(v, ".") && !strings.ContainsAny(v, " \t")
}

func bareDomain(d string) string {
	d = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "https://"), "http://")
	d, _, _ = strings.Cut(strings.TrimPrefix(d, "www."), "/")
	return d
}

func sameDomain(a, b string) bool {
	return a != "" && b != "" && bareDomain(a) == bareDomain(b)
}

// findCompetitor matches a competitor by name, domain or alias.
func findCompetitor(cfg *types.Config, v string) *types.Competitor {
	for i, c := range cfg.Competitors {
		if strings.EqualFold(c.Name, v) || sameDomain(c.Domain, v) || slices.ContainsFunc(c.Aliases, func(a string) bool { return strings.EqualFold(a, v) }) {
			return &cfg.Competitors[i]
		}
	}
	return nil
}

type addFlags struct {
	kind, name, prompt, id, topic, competitor, competitorDomain string
	criteria, setup, competitorAliases                          []string
	branded                                                     bool
}

func addFlagsOf(cmd *cobra.Command) addFlags {
	f := addFlags{}
	f.kind, _ = cmd.Flags().GetString("kind")
	f.name, _ = cmd.Flags().GetString("name")
	f.prompt, _ = cmd.Flags().GetString("prompt")
	f.id, _ = cmd.Flags().GetString("id")
	f.topic, _ = cmd.Flags().GetString("topic")
	f.competitor, _ = cmd.Flags().GetString("competitor")
	f.competitorDomain, _ = cmd.Flags().GetString("competitor-domain")
	f.criteria, _ = cmd.Flags().GetStringArray("criteria")
	f.setup, _ = cmd.Flags().GetStringArray("setup")
	f.competitorAliases, _ = cmd.Flags().GetStringArray("competitor-alias")
	f.branded, _ = cmd.Flags().GetBool("branded")
	return f
}

func (f addFlags) only(kind string, flags ...string) error {
	set := map[string]bool{"--topic": f.topic != "", "--branded": f.branded, "--competitor": f.competitor != "", "--competitor-domain": f.competitorDomain != "", "--competitor-alias": len(f.competitorAliases) > 0, "--criteria": len(f.criteria) > 0, "--setup": len(f.setup) > 0}
	for _, name := range []string{"--topic", "--branded", "--competitor", "--competitor-domain", "--competitor-alias", "--criteria", "--setup"} {
		if set[name] && !slices.Contains(flags, name) {
			return usageError("%s doesn't apply to --kind %s", name, kind)
		}
	}
	return nil
}

func addKindList() string {
	return kindList() + ", " + string(types.Discovery) + " or " + string(types.Preference)
}

func runEvalAdd(cmd *cobra.Command, _ []string, d Deps) error {
	g := globalsOf(cmd, d)
	f := addFlagsOf(cmd)
	section := "evals"
	switch {
	case f.kind == string(types.Discovery):
		section = "prompts"
		if err := f.only(f.kind, "--topic", "--branded"); err != nil {
			return err
		}
		if strings.TrimSpace(f.prompt) == "" || strings.TrimSpace(f.topic) == "" {
			return usageError("--prompt and --topic are required for --kind discovery")
		}
	case f.kind == string(types.Preference):
		section = "preference"
		if err := f.only(f.kind, "--competitor", "--competitor-domain", "--competitor-alias"); err != nil {
			return err
		}
		if strings.TrimSpace(f.prompt) == "" || strings.TrimSpace(f.competitor) == "" {
			return usageError("--prompt and --competitor are required for --kind preference")
		}
	case slices.Contains(types.EvalKinds, types.EvalKind(f.kind)):
		if err := f.only(f.kind, "--criteria", "--setup"); err != nil {
			return err
		}
		if strings.TrimSpace(f.name) == "" || strings.TrimSpace(f.prompt) == "" {
			return usageError("--name and --prompt are required")
		}
	default:
		return usageError("--kind: use one of %s", addKindList())
	}
	data, err := os.ReadFile(g.configPath())
	if errors.Is(err, os.ErrNotExist) {
		return usageError("No %s here. Run `lightsage draft` to write one", g.configName())
	}
	if err != nil {
		return err
	}
	baseDir := dirOf(g.configPath())
	current := config.Parse(string(data), config.ParseOptions{BaseDir: baseDir, AllowOutsidePaths: g.allowOutside})
	if current.Config == nil {
		return usageError("%s can't be read:\n%s", g.configName(), formatIssues(current.Issues))
	}
	cfg := current.Config
	taken := map[string]bool{}
	for _, p := range cfg.Prompts {
		taken[p.ID] = true
	}
	for _, p := range cfg.Preference {
		taken[p.ID] = true
	}
	for _, e := range cfg.Evals {
		taken[e.ID] = true
	}
	id := func(from string) string {
		if f.id != "" {
			return f.id
		}
		if f.name != "" {
			from = f.name
		}
		return uniqueID(EvalIDFrom(from), taken)
	}

	var updated, what string
	var entry *yaml.Node
	paths := []string{}
	switch section {
	case "prompts":
		p := types.DiscoveryPrompt{ID: id(f.prompt), Text: f.prompt, Topic: f.topic, Branded: f.branded}
		updated, entry, err = AddPrompt(string(data), p, g.configName())
		paths = append(paths, fmt.Sprintf("prompts.%d", len(cfg.Prompts)))
		what = fmt.Sprintf("discovery prompt %q", p.ID)
	case "preference":
		var added *types.Competitor
		competitor := findCompetitor(cfg, f.competitor)
		if competitor != nil && (f.competitorDomain != "" || len(f.competitorAliases) > 0) {
			return usageError("%s is already in competitors; --competitor-domain and --competitor-alias are only for a new competitor. Edit it in %s instead", competitor.Name, g.configName())
		}
		if competitor == nil {
			added = &types.Competitor{Name: f.competitor, Domain: f.competitorDomain, Aliases: f.competitorAliases}
			if looksLikeDomain(f.competitor) {
				if added.Domain == "" {
					added.Domain = bareDomain(f.competitor)
				}
				added.Name = draft.BrandFromDomain(f.competitor)
			}
			competitor = added
			paths = append(paths, fmt.Sprintf("competitors.%d", len(cfg.Competitors)))
		}
		p := types.PreferenceEval{ID: id("vs-" + competitor.Name), Prompt: f.prompt, Competitor: competitor.Name}
		updated, entry, err = AddPreference(string(data), p, added, g.configName())
		paths = append(paths, fmt.Sprintf("preference.%d", len(cfg.Preference)))
		what = fmt.Sprintf("preference eval %q against %s", p.ID, competitor.Name)
		if added != nil {
			what += " (added to competitors)"
		}
	default:
		evalID := id(f.name)
		updated, entry, err = AddEval(string(data), cfg, types.EvalKind(f.kind), evalID, f.name, f.prompt, f.criteria, f.setup, g.configName())
		paths = append(paths, fmt.Sprintf("evals.%d", len(cfg.Evals)))
		what = fmt.Sprintf("%s eval %q", f.kind, evalID)
	}
	if err != nil {
		return err
	}
	result := config.Parse(updated, config.ParseOptions{BaseDir: baseDir, AllowOutsidePaths: g.allowOutside})
	problems := []types.ConfigIssue{}
	for _, i := range result.Issues {
		if i.Severity == "error" && (i.Path == "" || slices.ContainsFunc(paths, func(p string) bool { return i.Path == p || strings.HasPrefix(i.Path, p+".") })) {
			problems = append(problems, i)
		}
	}
	if result.Config == nil || len(problems) > 0 {
		noun := map[string]string{"evals": "eval", "prompts": "prompt", "preference": "preference eval"}[section]
		return usageError("Didn't add the %s: it would have errors.\n%s", noun, formatIssues(problems))
	}
	if err := os.WriteFile(g.configPath(), []byte(updated), 0o644); err != nil {
		return err
	}
	var added any
	_ = entry.Decode(&added)
	next := "Run it with: lightsage check"
	if section == "evals" {
		next = "Run it with: lightsage eval run " + entry.Content[1].Value
	}
	return emit(cmd, map[string]any{"added": added, "path": g.configPath()}, fmt.Sprintf("Added %s to %s. %s", what, g.configName(), next))
}

func formatIssues(issues []types.ConfigIssue) string {
	lines := []string{}
	for _, i := range issues {
		lines = append(lines, config.FormatIssue(i))
	}
	return strings.Join(lines, "\n")
}

type lastResult struct {
	SessionID string `json:"sessionId"`
	Misses    int    `json:"misses"`
	Total     int    `json:"total"`
}

func status(last *lastResult) string {
	switch {
	case last == nil:
		return "not run"
	case last.Misses == 0:
		return fmt.Sprintf("passed %d/%d", last.Total, last.Total)
	default:
		return fmt.Sprintf("failed %d/%d", last.Misses, last.Total)
	}
}

func table(rows [][]string) string {
	widths := make([]int, len(rows[0]))
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], len(c))
		}
	}
	lines := []string{}
	for _, r := range rows {
		cells := []string{}
		for i, c := range r {
			if i < len(r)-1 {
				c += strings.Repeat(" ", widths[i]-len(c))
			}
			cells = append(cells, c)
		}
		lines = append(lines, strings.Join(cells, "  "))
	}
	return strings.Join(lines, "\n")
}

type listed struct {
	kind types.RunKind
	ID   string         `json:"id"`
	Kind types.EvalKind `json:"kind"`
	Name string         `json:"name"`
	Last *lastResult    `json:"last"`
}

func listKinds() []string {
	out := []string{string(types.Experience)}
	for _, k := range types.EvalKinds {
		out = append(out, string(k))
	}
	return append(out, string(types.Discovery), string(types.Preference))
}

func listedItems(cfg *types.Config, kind string) []listed {
	out := []listed{}
	for _, e := range cfg.Evals {
		if kind == "" || kind == string(types.Experience) || string(e.Kind) == kind {
			out = append(out, listed{kind: types.Experience, ID: e.ID, Kind: e.Kind, Name: e.Name})
		}
	}
	if kind == "" || kind == string(types.Discovery) {
		for _, p := range cfg.Prompts {
			out = append(out, listed{kind: types.Discovery, ID: p.ID, Kind: types.EvalKind(types.Discovery), Name: p.Text})
		}
	}
	if kind == "" || kind == string(types.Preference) {
		for _, p := range cfg.Preference {
			out = append(out, listed{kind: types.Preference, ID: p.ID, Kind: types.EvalKind(types.Preference), Name: p.Prompt})
		}
	}
	return out
}

func runEvalList(cmd *cobra.Command, _ []string, d Deps) error {
	g := globalsOf(cmd, d)
	kind, _ := cmd.Flags().GetString("kind")
	if kind != "" && !slices.Contains(listKinds(), kind) {
		return usageError("--kind: use one of %s", join(listKinds()))
	}
	loaded, err := loadRunConfig(g)
	if err != nil {
		return err
	}
	items := listedItems(loaded.Config, kind)
	st := store.At(g.cwd)
	sessions, err := st.ListSessions()
	if err != nil {
		return err
	}
	key := func(k types.RunKind, id string) string { return string(k) + "\x00" + id }
	last := map[string]*lastResult{}
	for _, s := range sessions {
		if len(last) == len(items) {
			break
		}
		card, err := st.ReadScorecard(s.ID)
		if err != nil || card == nil {
			continue
		}
		for _, item := range card.Items {
			if k := key(item.Kind, item.ItemID); last[k] == nil {
				last[k] = &lastResult{SessionID: s.ID, Misses: item.Misses, Total: item.Total}
			}
		}
	}
	rows := [][]string{{"ID", "KIND", "NAME", "LAST RESULT"}}
	for i := range items {
		items[i].Last = last[key(items[i].kind, items[i].ID)]
		rows = append(rows, []string{items[i].ID, string(items[i].Kind), items[i].Name, status(items[i].Last)})
	}
	text := table(rows)
	if len(items) == 0 {
		prefix := ""
		if kind != "" {
			prefix = kind + " "
		}
		text = fmt.Sprintf("No %sevals in %s. Add one with lightsage eval add", prefix, g.configName())
	}
	return emit(cmd, items, text)
}

func runEvalRun(cmd *cobra.Command, args []string, d Deps) error {
	g := globalsOf(cmd, d)
	f, err := runFlagsOf(cmd)
	if err != nil {
		return err
	}
	loaded, err := loadRunConfig(g)
	if err != nil {
		return err
	}
	cfg := loaded.Config
	known := map[string]bool{}
	names := []string{}
	for _, e := range cfg.Evals {
		known[e.ID] = true
		names = append(names, e.ID)
	}
	var ids []string
	if id := first(args); id != "" {
		if !known[id] {
			list := join(names)
			if list == "" {
				list = "none"
			}
			return usageError("No eval %q in %s. Evals: %s", id, g.configName(), list)
		}
		ids = []string{id}
	}
	if failed, _ := cmd.Flags().GetBool("failed"); failed {
		last, err := store.At(g.cwd).LastFailedEvalIDs()
		if err != nil {
			return err
		}
		chosen := []string{}
		for _, id := range last {
			if known[id] && (ids == nil || slices.Contains(ids, id)) {
				chosen = append(chosen, id)
			}
		}
		if len(chosen) == 0 {
			return emit(cmd, map[string]any{"ran": 0, "failed": []string{}}, "No evals failed last time, so there's nothing to rerun.")
		}
		ids = chosen
	}
	more, _ := cmd.Flags().GetStringArray("agent")
	f.agents = append(f.agents, more...)
	sel := selection{kinds: []types.RunKind{types.Experience}, ids: ids}
	if kind, _ := cmd.Flags().GetString("kind"); kind != "" {
		if !slices.Contains(types.EvalKinds, types.EvalKind(kind)) {
			return usageError("--kind: use one of %s", kindList())
		}
		sel.evalKinds = []types.EvalKind{types.EvalKind(kind)}
	}
	return executeRuns(cmd.Context(), cmd, execution{command: "eval run", loaded: loaded, sel: sel, flags: f, g: g}, d)
}

func newEvalCmd(d *Deps) *cobra.Command {
	group := &cobra.Command{Use: "eval", Short: "Add, run and list local Agent Experience evals in lightsage.yaml", Args: usageArgs(cobra.NoArgs)}

	add := &cobra.Command{Use: "add", Short: "Add an Agent Experience eval, a discovery prompt or a preference eval to lightsage.yaml", Args: usageArgs(cobra.NoArgs), RunE: runE(d, runEvalAdd)}
	add.Flags().String("kind", "", "eval kind: "+addKindList())
	add.Flags().String("name", "", "eval name (Agent Experience evals)")
	add.Flags().String("prompt", "", "what the agent is asked to do, or the question it's asked")
	add.Flags().StringArray("criteria", nil, "pass criterion (repeatable; Agent Experience evals)")
	add.Flags().StringArray("setup", nil, "shell command to run in the empty workspace before the agent, such as a create command (repeatable; Agent Experience evals)")
	add.Flags().String("id", "", "id (default: from the name, prompt or competitor)")
	add.Flags().String("topic", "", "topic of a discovery prompt")
	add.Flags().Bool("branded", false, "the discovery prompt names your brand on purpose")
	add.Flags().String("competitor", "", "competitor of a preference eval: a name or domain in competitors, or a new one to add")
	add.Flags().String("competitor-domain", "", "domain of a new competitor")
	add.Flags().StringArray("competitor-alias", nil, "other name of a new competitor (repeatable)")

	runCmd := &cobra.Command{Use: "run [id]", Short: "Run Agent Experience evals", Args: usageArgs(cobra.MaximumNArgs(1)), RunE: runE(d, runEvalRun)}
	addRunFlags(runCmd)
	runCmd.Flags().String("kind", "", "only evals of this kind")
	runCmd.Flags().Bool("failed", false, "only the evals that failed last time")
	runCmd.Flags().StringArray("agent", nil, "agent ID to run (repeatable)")

	list := &cobra.Command{Use: "list", Short: "List the evals, discovery prompts and preference evals in lightsage.yaml with their last result", Args: usageArgs(cobra.NoArgs), RunE: runE(d, runEvalList)}
	list.Flags().String("kind", "", "only this kind: "+join(listKinds()))

	for _, c := range []*cobra.Command{add, runCmd, list} {
		addGlobalFlags(c)
		group.AddCommand(c)
	}
	return group
}
