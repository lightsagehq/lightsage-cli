package agents

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var nativeGPTVersion = regexp.MustCompile(`^gpt-(\d+)\.(\d+)(-|$)`)

// ModelID turns a Codex model slug (`gpt-6.1-terra`) into a model ID (`gpt-6-1-terra`).
func ModelID(native string) string {
	return nativeGPTVersion.ReplaceAllString(native, "gpt-$1-$2$3")
}

type catalogModel struct {
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
	Priority   int    `json:"priority"`
}

func readCatalog(text string) ([]catalogModel, bool) {
	var c struct {
		Models []catalogModel `json:"models"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(text)), &c) != nil || len(c.Models) == 0 {
		return nil, false
	}
	return c.Models, true
}

func catalogSlugs(models []catalogModel) []string {
	slugs := []string{}
	for _, m := range models {
		slugs = append(slugs, m.Slug)
	}
	sort.Strings(slugs)
	return slugs
}

// PlanModels reads two `codex debug models` outputs, the account's catalog and the one bundled with Codex,
// into the model IDs the account can run, the one Codex picks by default first. Hidden models count
// only when Lightsage knows them, so internal ones stay out. It returns nil when the account's catalog
// can't be read or is the bundled one, which Codex prints when it couldn't ask OpenAI.
func PlanModels(fetched, bundled string) []string {
	account, ok := readCatalog(fetched)
	if !ok {
		return nil
	}
	if shipped, ok := readCatalog(bundled); ok && slices.Equal(catalogSlugs(account), catalogSlugs(shipped)) {
		return nil
	}
	sort.SliceStable(account, func(i, j int) bool {
		li, lj := account[i].Visibility == "list", account[j].Visibility == "list"
		if li != lj {
			return li
		}
		return account[i].Priority < account[j].Priority
	})
	out := []string{}
	for _, m := range account {
		id := ModelID(m.Slug)
		if (m.Visibility == "list" || slices.Contains(gptModels, id)) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ChatGPTAccount names the ChatGPT account and plan behind a Codex auth.json, hashed; "" without a
// ChatGPT login. A new plan gets a new name, so a cached model list doesn't outlive an upgrade.
func ChatGPTAccount(codexAuth string) string {
	tokens, _ := parseObject(codexAuth)["tokens"].(map[string]any)
	account, _ := tokens["account_id"].(string)
	return accountKey(account, chatGPTPlan(tokens["id_token"]))
}

func accountKey(account, plan string) string {
	if account == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(account + ":" + plan))
	return hex.EncodeToString(sum[:8])
}

// PlanLookup is for an OpenCode or Pi ChatGPT login of its own (an OAuth entry with access and accountId):
// the account's name, as ChatGPTAccount gives it, and a Codex auth.json with only the access token, so
// Codex can say which models the plan offers. With no refresh token, the lookup can't rotate the login
// the agent keeps. Both are "" when the entry isn't such a login.
func PlanLookup(entry map[string]any) (account, codexAuth string) {
	access, _ := entry["access"].(string)
	id, _ := entry["accountId"].(string)
	if entry["type"] != "oauth" || access == "" || id == "" {
		return "", ""
	}
	auth := map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "last_refresh": time.Now().UTC().Format(time.RFC3339Nano),
		"tokens": map[string]any{"id_token": access, "access_token": access, "refresh_token": "", "account_id": id}}
	return accountKey(id, chatGPTPlan(access)), mustJSON(auth)
}

func chatGPTPlan(idToken any) string {
	s, _ := idToken.(string)
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			Plan string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
	}
	_ = json.Unmarshal(raw, &claims)
	return claims.Auth.Plan
}

// planAllows says why a ChatGPT login can't run an OpenAI model its plan leaves out; nil when it can,
// when the model isn't OpenAI's, or when the plan's models aren't known.
func planAllows(model string, creds *types.AgentCredentials) error {
	if creds == nil || creds.PlanModels == nil || ModelVendor(model) != "openai" || strings.Contains(model, "/") {
		return nil
	}
	if slices.Contains(creds.PlanModels, model) {
		return nil
	}
	shown := creds.PlanModels
	if len(shown) > 6 {
		shown = shown[:6]
	}
	return fmt.Errorf("%s isn't on the ChatGPT plan of this login; it can run %s", model, strings.Join(shown, ", "))
}
