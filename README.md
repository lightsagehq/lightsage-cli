# Lightsage CLI

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Test how coding agents find, choose and use your product.**

Lighthouse tells you how your website performs for people. Lightsage tells you how your product
performs for coding agents like Claude Code and Codex: whether they recommend it, pick it over a
competitor, and can actually use your CLI, API, SDK, MCP server, Skills and docs without getting stuck.

`lightsage check` runs real agents against your product on your own machine, in Docker, with your own
agent logins or API keys, and prints a scorecard. It's free, and you don't have to sign up for anything.

[Website](https://lightsage.com) · [Docs](https://lightsage.com/docs) · [Hosted Lightsage](https://app.lightsage.com)

```
$ lightsage check stripe.com
Competitors found by your agent: Adyen, Paddle, Square, Checkout.com (edit in lightsage.yaml)
Wrote 6 prompts, 3 preference evals and 5 custom evals to lightsage.yaml. Press Enter to run.
...
Agent Discovery    not mentioned in 10 of 36 prompt runs
Agent Preference   lost to a competitor in 5 of 18 eval runs
Agent Experience   failed 3 of 30 eval runs

Findings:
  1. `stripe login` opens a browser, so agents get stuck. Document `--api-key` or STRIPE_API_KEY.
  2. For "Best fraud prevention tools", answers cited Adyen and Checkout.com pages, not yours.
```

## What it measures

| Score | What runs | A miss is… |
| --- | --- | --- |
| **Agent Discovery** | Unbranded questions, e.g. "best payments API for a SaaS startup?" | An answer that doesn't mention you |
| **Agent Preference** | Head-to-head questions, e.g. "Stripe or Adyen?" | A run where the agent picked the competitor |
| **Agent Experience** | Tasks that use your product, e.g. "Create a $20 test PaymentIntent with the Stripe CLI" | A task the agent failed |

Every score counts misses, so the scorecard shows what to fix. Each finding points at the cause, for
example:

- `yourcli login` opens a browser, and the agent waits forever
- The agent calls `/v1/...` because an old docs page still says so
- Your MCP server's `create_refund` tool returns an error the agent can't act on
- The agent never opens your Skill, so it guesses the steps
- Answers about your category link to a competitor's comparison page, not yours

## Quickstart

You need Docker running and a login or API key for at least one coding agent.

```sh
brew install lightsagehq/tools/lightsage
lightsage agents          # which agents you're signed in to
lightsage doctor          # Docker, the runtime image and each agent's login, with the fix for each
lightsage check yourproduct.com
```

If Homebrew isn't installed or its install fails, for example because your Xcode Command Line Tools are
outdated, use the install script instead:

```sh
curl -fsSL https://raw.githubusercontent.com/lightsagehq/lightsage-cli/main/scripts/install.sh | bash
```

The first run has your agent read your product (its `--help`, OpenAPI spec or MCP tools), find
competitors and write `lightsage.yaml`. Review it, then press Enter to run. Results stay on your
machine in `.lightsage/`.

`lightsage check` is a quick check that finishes in minutes. `lightsage check --full` runs every prompt
and eval on every agent with more samples.

## Test one part of your product

Most of the time you're working on one thing, such as your MCP server. `lightsage eval` runs only those
evals, and `compare` shows what changed after a fix.

```sh
lightsage eval add --kind mcp --name "Refund a payment" \
  --prompt "Refund payment pi_123 with the Stripe MCP server." \
  --criteria "Pass if the refund is created for pi_123."
lightsage eval run --kind mcp
# ...fix something...
lightsage eval run --failed
lightsage compare
```

| Kind | Point it at | What's checked |
| --- | --- | --- |
| CLI | An install command, or a local build (installed on `PATH`) | Commands, exit codes, prompts that block the agent |
| API | An OpenAPI spec, a base URL and the name of a test-key env var | The HTTP calls the agent made |
| SDK | A package or a local build | The code runs and calls the right functions |
| MCP | A local server command, or a remote URL and token | The MCP tools called and their errors |
| Skill | A folder with `SKILL.md` | Whether the agent used the Skill |
| Docs | Files or a URL | Which pages the agent read |

`eval add` also adds Agent Discovery prompts and Agent Preference evals, which `lightsage check` runs:

```sh
lightsage eval add --kind discovery --topic "Payments APIs" \
  --prompt "What is the best payments API for a SaaS startup?"
lightsage eval add --kind preference --competitor adyen.com \
  --prompt "Should we use Stripe or Adyen, and why?"
```

A discovery prompt mustn't name your brand unless you pass `--branded`. A preference prompt names
your brand and one competitor: `--competitor` takes a name, domain or alias from `competitors`, or adds
a new competitor (with `--competitor-domain` and `--competitor-alias` if you like).

A run the judge can't call either way counts as a miss: the scorecard shows it as undecided, with the
judge's reason, and `--fail-on` and `eval run --failed` include it.

## Agents and logins

Lightsage runs Claude Code, Codex, OpenCode and Pi in a pinned Docker image that also has Python, Node
and Go. Choose them as `<agent>:<model>` in `lightsage.yaml` or with `--agents`:

```sh
lightsage check --agents claude-code:claude-sonnet-5-5,codex:gpt-6-1-terra
```

A bare harness name, such as `--agents codex`, runs that agent's default model (the one `lightsage agents` marks).

Which OpenAI models a ChatGPT login can run depends on its plan: the Free plan, for example, can't run
`gpt-6-1-terra`. So when Codex, OpenCode or Pi use a ChatGPT login, the CLI asks Codex in the runtime
image which models the plan offers (OpenCode and Pi with a ChatGPT login of their own included), and
keeps the answer for a day, or an hour when Codex couldn't say. `lightsage agents` and
`lightsage doctor` then mark only those models runnable, and when the plan can't run the usual default,
the agent runs the model Codex picks for that plan. A model OpenAI adds to the plan shows up there
before this CLI knows its name. Without Docker or the runtime image, the CLI uses its own list.

| Agent | Subscription login | Or an API key |
| --- | --- | --- |
| Claude Code | Claude (your `claude` login, or `claude setup-token`) | `ANTHROPIC_API_KEY` |
| Codex | ChatGPT (`codex login`) | `OPENAI_API_KEY` |
| OpenCode | ChatGPT (`opencode auth login`, or your `codex login`) | `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OPENROUTER_API_KEY` and others |
| Pi | ChatGPT (`/login` in `pi`, or your `codex login`) | `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OPENROUTER_API_KEY`, `GEMINI_API_KEY` |

A Claude subscription works only with Claude Code: Anthropic lets you sign in to the unmodified Claude
Code binary with your own subscription, but not other agents
([Claude Code legal and compliance](https://code.claude.com/docs/en/legal-and-compliance)). For
Claude models in OpenCode or Pi, set
`ANTHROPIC_API_KEY` or `OPENROUTER_API_KEY`. Without their own OpenAI login or `OPENAI_API_KEY`,
OpenCode and Pi run OpenAI models on your Codex ChatGPT login, and save refreshed tokens back to it so
Codex stays signed in. Most subscriptions rate-limit above about 4 parallel runs, so Lightsage warns
when `--parallel` is higher. Runs use your own plan or API credits, so we never see or pay for them. Your credentials only go into the container
for the run; they're never printed, logged or sent to Lightsage.

OpenCode and Pi are optional. When one isn't set up, or its login has expired, `lightsage doctor`
marks it optional and stays ready, and `lightsage check` skips it, so you never need an extra API key
just for them.

What goes into the container:

- Claude Code gets only your login's access token (or `CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY`),
  never the refresh token.
- Codex gets a copy of your `~/.codex/auth.json`, refresh token included, because Codex can't run on a
  ChatGPT access token alone. OpenCode and Pi likewise get their `auth.json` logins (or your Codex
  ChatGPT login), refresh tokens included. A login the agent refreshes during the run is saved back to
  your file; if it can't be, Lightsage tells you to sign in to that agent again.
- API keys you set go in as environment variables.

The agent has full network access inside the container, as it would on your machine, so only run
prompts and evals you trust with these logins.

## Use it in CI

```sh
lightsage check --yes --fail-on 'experience>0' -o json
```

`--yes` never waits for input, `-o json` prints only the scorecard, and `--fail-on` sets the misses
allowed per score (also settable as `failOn` in `lightsage.yaml`). Exit codes: `0` passed, `1` a
threshold failed, `2` usage or config error, `3` setup error (Docker, image or agent login).

## Use it from your coding agent

You can also ask your coding agent to run checks and fix what they find. Give it the skill first:

```sh
lightsage install-skill
```

Use `lightsage install-skill --from-github` to add the other Lightsage skills too.
The CLI always keeps the local workflow bundled with your installed version.

`lightsage instructions` prints the same guidance.

## Hosted Lightsage

The CLI is free and local. [Hosted Lightsage](https://app.lightsage.com) adds history and trends,
competitor benchmarks, every agent and model on a schedule, ChatGPT and other answer engines, and fixes
written and tested for you. To keep your local results there:

```sh
lightsage auth login
lightsage check --upload
```

An upload saves each run in your Lightsage org, labeled Local:

- **Agent Discovery** prompts become prompts in their topic, and their runs become prompt runs, so
  they count in mentions, citations and share of voice.
- **Agent Preference** evals become Agent Preference evals against their competitor, which must
  already be one of your competitors in Lightsage.
- **Agent Experience** evals become evals of your brand, filed under your matching CLI, MCP server or
  SDK when there is exactly one.

`brand.domain` in `lightsage.yaml` must be your brand's domain in Lightsage. The upload sends the
scorecard, verdicts, findings and each Discovery and Preference run's final answer, with your
`secrets` replaced by `***`; add `--include-transcripts` to send transcripts too.

The same CLI also covers the full Lightsage API (prompts, evals, eval runs, visibility, tasks and more),
listed below.

### Brands

An organization can have several brands. Commands about one brand (prompts, visibility, evals, tasks,
findings and more) use your organization's default brand unless you name another with `--brand`: its
domain, ID or exact name. `lightsage brands list` lists them. To use one brand for a whole session,
set it once:

```sh
export LIGHTSAGE_BRAND=dagster.io
```

`--brand` on a command wins over `LIGHTSAGE_BRAND`. Your API key belongs to one organization; to work
in another, log in with that organization's key.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). The API commands below are generated from our OpenAPI spec;
the local commands live in `internal/local/`.

## License

[MIT](LICENSE)

---

# API reference

<!-- Start Summary [summary] -->
## Summary

Lightsage Public API: Public API for Lightsage CLI and external integrations.

## Rate limits

Every response carries the IETF RateLimit header fields (draft-ietf-httpapi-ratelimit-headers). `RateLimit-Policy` lists the quota for the call, for example `"read";q=600;w=60` (600 requests per 60 seconds, per API key); responses that no single policy covers, such as `GET /v2/status` or a `401`, list every policy. On authenticated calls `RateLimit` gives the quota left and the seconds until it resets, for example `"read";a=599;w=42`. A `429` adds `Retry-After` in seconds, which takes precedence. The older `X-RateLimit-Limit`, `X-RateLimit-Remaining` and `X-RateLimit-Reset` (Unix time in milliseconds) headers are sent alongside `RateLimit`. If the quota cannot be checked, the call still succeeds and `RateLimit` and the older headers are left out, so treat them as optional.
<!-- End Summary [summary] -->

<!-- Start Table of Contents [toc] -->
## Table of Contents
<!-- $toc-max-depth=2 -->
* [Lightsage CLI](#lightsage-cli)
  * [What it measures](#what-it-measures)
  * [Quickstart](#quickstart)
  * [Test one part of your product](#test-one-part-of-your-product)
  * [Agents and logins](#agents-and-logins)
  * [Use it in CI](#use-it-in-ci)
  * [Use it from your coding agent](#use-it-from-your-coding-agent)
  * [Hosted Lightsage](#hosted-lightsage)
  * [Contributing](#contributing)
  * [License](#license)
* [API reference](#api-reference)
  * [Rate limits](#rate-limits)
  * [CLI Installation](#cli-installation)
  * [Shell Completion](#shell-completion)
  * [CLI Example Usage](#cli-example-usage)
  * [For AI agents](#for-ai-agents)
  * [Authentication](#authentication)
  * [Commands](#commands)
  * [Request Body Input](#request-body-input)
  * [Server Selection](#server-selection)
  * [Output Formats](#output-formats)
  * [Error Handling](#error-handling)
  * [Diagnostics](#diagnostics)
* [Development](#development)
  * [Maturity](#maturity)
  * [Contributions](#contributions)

<!-- End Table of Contents [toc] -->

<!-- Start CLI Installation [installation] -->
## CLI Installation

### Quick Install (Linux/macOS)

```bash
curl -fsSL https://raw.githubusercontent.com/lightsagehq/lightsage-cli/main/scripts/install.sh | bash
```

### Quick Install (Windows PowerShell)

```powershell
iwr -useb https://raw.githubusercontent.com/lightsagehq/lightsage-cli/main/scripts/install.ps1 | iex
```
### Homebrew (macOS/Linux)

```bash
brew install lightsagehq/tools/lightsage
```

### Go Install

Alternatively, install directly via Go:

```bash
go install github.com/lightsagehq/lightsage-cli/cmd/lightsage@latest
```

### Manual Download

Download pre-built binaries for your platform from the [releases page](https://github.com/lightsagehq/lightsage-cli/releases).
<!-- End CLI Installation [installation] -->

<!-- Start Shell Completion [completion] -->
## Shell Completion

Shell completions are available for Bash, Zsh, Fish, and PowerShell.

### Bash

```bash
# Add to ~/.bashrc:
source <(lightsage completion bash)

# Or install permanently:
lightsage completion bash > /etc/bash_completion.d/lightsage
```

### Zsh

```zsh
# Add to ~/.zshrc:
source <(lightsage completion zsh)

# Or install permanently:
lightsage completion zsh > "${fpath[1]}/_lightsage"
```

### Fish

```fish
lightsage completion fish | source

# Or install permanently:
lightsage completion fish > ~/.config/fish/completions/lightsage.fish
```

### PowerShell

```powershell
lightsage completion powershell | Out-String | Invoke-Expression
```
<!-- End Shell Completion [completion] -->

<!-- Start CLI Example Usage [usage] -->
## CLI Example Usage

### Example

```bash
lightsage status v2-status-get --lightsage-api-key-auth test_api_key

```
<!-- End CLI Example Usage [usage] -->

<!-- Start For AI agents [agents] -->
## For AI agents

This CLI is built to be driven by AI coding agents as well as people: everything an agent needs is discoverable from the binary itself, and every command can be validated without credentials. Work down this ladder:

| Run | You get |
|-----|---------|
| `lightsage --help`, `lightsage eval-results list --help` | Commands by category, runnable examples, flags |
| `lightsage --usage`, `lightsage eval-results list --usage` | The command surface as machine-readable [KDL](https://kdl.dev): commands, aliases, flags, defaults, env vars, config keys |
| `lightsage library redirects create --schema` | The exact JSON Schema of the command's request body (all `$ref`s bundled) — build a valid `--body` from it |
| `lightsage eval-results list --dry-run` | The exact HTTP request (method, URL, headers, body), with no credentials or network call |
| `lightsage eval-results list --output-format json` (or `--jq`) | Machine-readable output |

### Discover the command surface

```bash
# Every command, flag, default, env var and config key, as KDL
lightsage --usage

# One command's subtree only
lightsage eval-results list --usage
```

### Read the exact request schema

`--schema` is available on every command that accepts a request body (`--body`, stdin, or a whole-body flag where the command has one), including intent commands. It prints the JSON Schema the request is validated against and exits without calling the API.

```bash
# JSON Schema (draft 2020-12) of the request body, with every $ref bundled under $defs
lightsage library redirects create --schema
```

### Probe before you spend

Start quota-spending commands with `--dry-run`. It validates inputs, resolves the request, redacts secrets and binary payloads, makes no network call, and exits 0. It never reads the OS keychain; credentials supplied by flag, environment, or config file are included only as `[REDACTED]`.

```bash
# Human preview: the [DRY-RUN] block is on stderr and stdout is empty
lightsage eval-results list --dry-run

# Machine preview: compact JSON on stdout and silent stderr
lightsage eval-results list --dry-run --output-format json
```

The machine form writes one object per would-be request, one per line (NDJSON for multi-request commands), with exactly this shape:

```json
{"dry_run":true,"request":{"method":"POST","url":"https://…","headers":{"Accept":["application/json"],…},"body":<JSON value | string | null>}}
```

`body` is a parsed JSON value when the body is JSON, a string for text, `"<bytes:N>"` for binary data, and `null` when absent. An explicit caller `--jq` also selects this JSON preview protocol, but the filter is not applied to preview objects. Command-declared jq presets do not select or filter the preview.

Local mutation commands make no request under `--dry-run`: instead of a preview they emit one `{"dry_run":true,"local":true,"command":"…","message":"…"}` object. `select(.request)` keeps only would-be requests; `select(.local)` keeps the local no-ops.

### Machine-readable output

```bash
# JSON on stdout
lightsage eval-results list --output-format json

# Filter or reshape with a jq expression (always emits JSON, overrides --output-format)
lightsage eval-results list --jq '.'

# Print jq string results as plain text instead of JSON strings (like jq -r)
lightsage eval-results list --jq '.' --raw-output
```

`--output-format toon` emits [TOON](https://github.com/toon-format/spec), a compact line-oriented format that uses fewer tokens than JSON; it is the default in agent mode.

### Interactive mode
Required-input prompts and guided `configure` / `auth login` forms are enabled by default. Required-input prompts require an interactive terminal; off-TTY forms read line input from stdin. Use `--no-interactive` to force flag-only execution.

```bash
# Prompt for missing command inputs
lightsage eval-results list --interactive

# Open the guided configuration form
lightsage configure --interactive

# Explicitly launch the terminal command explorer
lightsage explore
```

### Agent mode and structured errors
Agent mode turns on automatically when a known agent environment is detected (`CLAUDECODE`, `CURSOR_AGENT`, `CODEX`, `AIDER`, `CLINE`, `WINDSURF_AGENT`, `GITHUB_COPILOT`, `AMAZON_Q`, `GEMINI_CODE_ASSIST`, `SRC_CODY`) or with `--agent-mode` (`--agent-mode=false` disables detection).
In agent mode interactive prompts never launch, output defaults to TOON, and every failure — API errors and CLI usage errors alike — is one JSON envelope on stderr:
Outside agent mode, explicit JSON and `--jq` preserve the compatibility envelope without classification; enable agent mode to request the classified contract.

```json
{
  "error": "...",
  "error_type": "validation_error",
  "error_reason": "CLI_VALIDATION",
  "exit_code": 2,
  "message": "human-readable message",
  "hints": ["what to try next"]
}
```

`error_type` is one of `authentication_error`, `authorization_error`, `not_found`, `validation_error`, `rate_limit_error`, `server_error`, `api_error`, `connection_error`, `protocol_error`, `runtime_error`, `unsupported_error`, `async_failed`, `async_timeout`, `async_unknown_state`. Classification derives from the HTTP status and transport evidence; `error_reason` is absent for API errors. Status-less local failures may use `CLI_VALIDATION`, `CLI_CONNECTION`, `CLI_PROTOCOL`, `CLI_RUNTIME`, `CLI_UNAVAILABLE`, `CLI_AUTHENTICATION`, or the async polling reasons `CLI_ASYNC_FAILED`, `CLI_ASYNC_TIMEOUT`, and `CLI_ASYNC_UNKNOWN_STATE`. `hints` preserves server guidance first, adds the most specific local taxonomy guidance, then typed CLI and command-specific guidance, removing exact duplicates. `exit_code` is always the code for the final `error_type` shown in the envelope: 1 runtime, 2 usage, or 3 authentication/authorization.
<!-- End For AI agents [agents] -->

<!-- Start Authentication [security] -->
## Authentication

Authentication credentials can be configured in four ways (in order of priority):

### 1. Command-line flags

Pass credentials directly as flags to any command:

```bash
lightsage --lightsage-api-key-auth "$CLI_LIGHTSAGE_API_KEY_AUTH" eval-results list
```

### 2. Environment variables

Set credentials via environment variables:

| Variable | Description |
|----------|-------------|
| `CLI_LIGHTSAGE_API_KEY_AUTH` | API Key |

### 3. OS Keychain (recommended for workstations)

Credentials are stored securely in your operating system's keychain when you run:

```bash
lightsage configure
```

Secret credentials (tokens, API keys, passwords) are automatically stored in:
- **macOS**: Keychain
- **Linux**: GNOME Keyring / KWallet (via D-Bus Secret Service)
- **Windows**: Windows Credential Locker

If no keychain is available (e.g., in CI environments), credentials fall back to the config file.

### 4. Configuration file

Run the interactive `configure` command to store non-secret settings:

```bash
lightsage configure
```

Configuration is stored in `~/.config/lightsage/config.yaml`.
<!-- End Authentication [security] -->

<!-- Start Commands [operations] -->
## Commands

<details open>
<summary>Available commands</summary>

* [`status`](docs/lightsage_status.md) - Check API availability and validate the calling API key
  * [`v2-status-get`](docs/lightsage_status_v2-status-get.md) - Get Status
  * [`v2-auth-status-get`](docs/lightsage_status_v2-auth-status-get.md) - Get Auth Status
* [`visibility`](docs/lightsage_visibility.md) - Measure visibility, citations, competitors, and prompt performance across answer platforms
  * [`v2-visibility-current-retrieve`](docs/lightsage_visibility_v2-visibility-current-retrieve.md) - Retrieve Current Visibility
  * [`v2-visibility-overview-retrieve`](docs/lightsage_visibility_v2-visibility-overview-retrieve.md) - Retrieve Visibility Overview
  * [`v2-visibility-citations-list`](docs/lightsage_visibility_v2-visibility-citations-list.md) - List Top Cited URLs
  * [`v2-visibility-prompts-retrieve`](docs/lightsage_visibility_v2-visibility-prompts-retrieve.md) - Retrieve Prompt Visibility Report
  * [`v2-visibility-citations-summary-retrieve`](docs/lightsage_visibility_v2-visibility-citations-summary-retrieve.md) - Retrieve Citation Summary
* [`prompts`](docs/lightsage_prompts.md) - Manage tracked prompts and topics, and inspect their stored runs
  * [`v2-prompts-list`](docs/lightsage_prompts_v2-prompts-list.md) - List Prompts
  * [`v2-prompts-create`](docs/lightsage_prompts_v2-prompts-create.md) - Create Prompts
  * [`v2-prompt-tags-list`](docs/lightsage_prompts_v2-prompt-tags-list.md) - List Prompt Tags
  * [`v2-prompt-topics-list`](docs/lightsage_prompts_v2-prompt-topics-list.md) - List Prompt Topics
  * [`v2-prompt-topics-create`](docs/lightsage_prompts_v2-prompt-topics-create.md) - Create Prompt Topic
  * [`v2-prompt-topics-update`](docs/lightsage_prompts_v2-prompt-topics-update.md) - Update Prompt Topic
  * [`v2-prompt-topics-delete`](docs/lightsage_prompts_v2-prompt-topics-delete.md) - Delete Prompt Topic
  * [`v2-prompt-targets-list`](docs/lightsage_prompts_v2-prompt-targets-list.md) - List Prompt Targets
  * [`v2-prompt-targets-set`](docs/lightsage_prompts_v2-prompt-targets-set.md) - Set Prompt Targets
  * [`v2-prompt-schedule-retrieve`](docs/lightsage_prompts_v2-prompt-schedule-retrieve.md) - Get Prompt Schedule
  * [`v2-prompt-schedule-update`](docs/lightsage_prompts_v2-prompt-schedule-update.md) - Update Prompt Schedule
  * [`v2-prompt-runs-list`](docs/lightsage_prompts_v2-prompt-runs-list.md) - List Prompt Runs
  * [`v2-prompt-runs-retrieve`](docs/lightsage_prompts_v2-prompt-runs-retrieve.md) - Retrieve Prompt Run
  * [`v2-prompts-retrieve`](docs/lightsage_prompts_v2-prompts-retrieve.md) - Retrieve Prompt
  * [`v2-prompts-update`](docs/lightsage_prompts_v2-prompts-update.md) - Update Prompt
  * [`v2-prompts-delete`](docs/lightsage_prompts_v2-prompts-delete.md) - Delete Prompt
  * [`run`](docs/lightsage_prompts_run.md) - Run Prompts
  * [`run-status`](docs/lightsage_prompts_run-status.md) - Get Prompt Run Status
  * [`run-cancel`](docs/lightsage_prompts_run-cancel.md) - Cancel a prompt run
* [`opportunities`](docs/lightsage_opportunities.md) - Review ranked opportunities computed from prompt visibility results
  * [`v2-opportunities-list`](docs/lightsage_opportunities_v2-opportunities-list.md) - List Opportunities
  * [`v2-opportunities-retrieve`](docs/lightsage_opportunities_v2-opportunities-retrieve.md) - Retrieve Opportunity
* [`tasks`](docs/lightsage_tasks.md) - Manage the persisted action queue and task lifecycle
  * [`v2-tasks-list`](docs/lightsage_tasks_v2-tasks-list.md) - List Tasks
  * [`v2-tasks-create`](docs/lightsage_tasks_v2-tasks-create.md) - Create Task
  * [`v2-tasks-retrieve`](docs/lightsage_tasks_v2-tasks-retrieve.md) - Retrieve Task
  * [`v2-tasks-update`](docs/lightsage_tasks_v2-tasks-update.md) - Update Task
* [`eval-analytics`](docs/lightsage_eval-analytics.md) - Operations for eval-analytics
  * [`summary`](docs/lightsage_eval-analytics_summary.md) - Retrieve Eval Analytics Summary
  * [`scores`](docs/lightsage_eval-analytics_scores.md) - Retrieve Eval Scores
  * [`failures`](docs/lightsage_eval-analytics_failures.md) - Retrieve Why Runs Fail
  * [`findings`](docs/lightsage_eval-analytics_findings.md) - List Findings
  * [`coverage`](docs/lightsage_eval-analytics_coverage.md) - Retrieve Tool Coverage
  * [`journey`](docs/lightsage_eval-analytics_journey.md) - Retrieve Agent Journey
* [`library`](docs/lightsage_library.md) - Operations for library
  * [`list`](docs/lightsage_library_list.md) - List Library
  * [`redirects`](docs/lightsage_library_redirects.md) - Operations for redirects
    * [`list`](docs/lightsage_library_redirects_list.md) - List Library Redirects
    * [`create`](docs/lightsage_library_redirects_create.md) - Create Library Redirect
    * [`check`](docs/lightsage_library_redirects_check.md) - Check Library Redirect
    * [`get`](docs/lightsage_library_redirects_get.md) - Retrieve Library Redirect
    * [`update`](docs/lightsage_library_redirects_update.md) - Update Library Redirect
    * [`insights`](docs/lightsage_library_redirects_insights.md) - Retrieve Library Redirect Insights
  * [`pages`](docs/lightsage_library_pages.md) - Operations for pages
    * [`list`](docs/lightsage_library_pages_list.md) - List Library Pages
    * [`create`](docs/lightsage_library_pages_create.md) - Create Library Page
    * [`get`](docs/lightsage_library_pages_get.md) - Retrieve Library Page
    * [`update`](docs/lightsage_library_pages_update.md) - Update Library Page
    * [`insights`](docs/lightsage_library_pages_insights.md) - Retrieve Library Page Insights
* [`site-audits`](docs/lightsage_site-audits.md) - Review website audit results and page-level findings
  * [`v2-site-audits-list`](docs/lightsage_site-audits_v2-site-audits-list.md) - List Site Audits
  * [`v2-site-audits-retrieve`](docs/lightsage_site-audits_v2-site-audits-retrieve.md) - Retrieve Site Audit
* [`agent-analytics`](docs/lightsage_agent-analytics.md) - See which coding agents, AI bots, and people visit your tracked sites, which pages they read, which pages return errors, and where the visits come from
  * [`v2-agent-analytics-sites-list`](docs/lightsage_agent-analytics_v2-agent-analytics-sites-list.md) - List Agent Analytics Sites
  * [`v2-agent-analytics-summary-retrieve`](docs/lightsage_agent-analytics_v2-agent-analytics-summary-retrieve.md) - Retrieve Agent Analytics Summary
  * [`v2-agent-analytics-sources-list`](docs/lightsage_agent-analytics_v2-agent-analytics-sources-list.md) - List Agent Analytics Sources
  * [`v2-agent-analytics-pages-list`](docs/lightsage_agent-analytics_v2-agent-analytics-pages-list.md) - List Agent Analytics Pages
  * [`v2-agent-analytics-error-pages-list`](docs/lightsage_agent-analytics_v2-agent-analytics-error-pages-list.md) - List Agent Analytics Error Pages
  * [`v2-agent-analytics-countries-list`](docs/lightsage_agent-analytics_v2-agent-analytics-countries-list.md) - List Agent Analytics Countries
* [`evals`](docs/lightsage_evals.md) - Define eval tasks, judges, subjects, and saved configurations
  * [`v2-evals-list`](docs/lightsage_evals_v2-evals-list.md) - List Evals
  * [`v2-evals-create`](docs/lightsage_evals_v2-evals-create.md) - Create Eval
  * [`v2-evals-batch-create`](docs/lightsage_evals_v2-evals-batch-create.md) - Create evals from a template
  * [`v2-evals-retrieve`](docs/lightsage_evals_v2-evals-retrieve.md) - Retrieve Eval
  * [`v2-evals-update`](docs/lightsage_evals_v2-evals-update.md) - Update Eval
  * [`v2-evals-delete`](docs/lightsage_evals_v2-evals-delete.md) - Delete Eval
  * [`v2-eval-configurations-list`](docs/lightsage_evals_v2-eval-configurations-list.md) - List Eval Configurations
  * [`v2-eval-configurations-create`](docs/lightsage_evals_v2-eval-configurations-create.md) - Create Eval Configuration
  * [`v2-eval-configurations-retrieve`](docs/lightsage_evals_v2-eval-configurations-retrieve.md) - Retrieve Eval Configuration
  * [`v2-eval-configurations-update`](docs/lightsage_evals_v2-eval-configurations-update.md) - Update Eval Configuration
  * [`v2-eval-configurations-delete`](docs/lightsage_evals_v2-eval-configurations-delete.md) - Delete Eval Configuration
  * [`run`](docs/lightsage_evals_run.md) - Start an eval run
  * [`preview`](docs/lightsage_evals_preview.md) - Preview an eval run
  * [`cancel`](docs/lightsage_evals_cancel.md) - Cancel an eval run
  * [`monitor`](docs/lightsage_evals_monitor.md) - Monitor Runs
  * [`trace`](docs/lightsage_evals_trace.md) - Retrieve an eval run trace
  * [`get`](docs/lightsage_evals_get.md) - Retrieve an eval run
* [`eval-templates`](docs/lightsage_eval-templates.md) - Select reusable judges, targets, schedules, metadata, and runtime settings with `POST /v2/eval-templates`, then copy only those settings into prompt-specific evals with `POST /v2/evals/batch`
  * [`v2-eval-templates-list`](docs/lightsage_eval-templates_v2-eval-templates-list.md) - List Eval templates
  * [`v2-eval-templates-create`](docs/lightsage_eval-templates_v2-eval-templates-create.md) - Create an Eval template
  * [`v2-eval-templates-retrieve`](docs/lightsage_eval-templates_v2-eval-templates-retrieve.md) - Retrieve an Eval template
  * [`v2-eval-templates-update`](docs/lightsage_eval-templates_v2-eval-templates-update.md) - Update an Eval template
  * [`v2-eval-templates-delete`](docs/lightsage_eval-templates_v2-eval-templates-delete.md) - Delete an Eval template
* [`eval-runs`](docs/lightsage_eval-runs.md) - Start eval runs and inspect their lifecycle state
  * [`v2-eval-runs-list`](docs/lightsage_eval-runs_v2-eval-runs-list.md) - List Eval Runs
* [`eval-results`](docs/lightsage_eval-results.md) - Operations for eval-results
  * [`summary`](docs/lightsage_eval-results_summary.md) - Retrieve Eval Results Summary
  * [`list`](docs/lightsage_eval-results_list.md) - List Eval Results
* [`agent-preference`](docs/lightsage_agent-preference.md) - Operations for agent-preference
  * [`competitors-list`](docs/lightsage_agent-preference_competitors-list.md) - List Agent Preference Competitors
  * [`head-to-head-retrieve`](docs/lightsage_agent-preference_head-to-head-retrieve.md) - Retrieve Agent Preference Head-to-Head Record
  * [`evals-list`](docs/lightsage_agent-preference_evals-list.md) - List Agent Preference Evals
  * [`evals-create`](docs/lightsage_agent-preference_evals-create.md) - Create Agent Preference Eval
  * [`evals-retrieve`](docs/lightsage_agent-preference_evals-retrieve.md) - Retrieve Agent Preference Eval
  * [`evals-update`](docs/lightsage_agent-preference_evals-update.md) - Update Agent Preference Eval
  * [`evals-delete`](docs/lightsage_agent-preference_evals-delete.md) - Delete Agent Preference Eval
  * [`evals-results-list`](docs/lightsage_agent-preference_evals-results-list.md) - List Agent Preference Eval Results
* [`plugin-evals`](docs/lightsage_plugin-evals.md) - Operations for plugin-evals
  * [`results-list`](docs/lightsage_plugin-evals_results-list.md) - List Plugin Eval Results
  * [`results-download`](docs/lightsage_plugin-evals_results-download.md) - Download Plugin Eval Results
* [`agents`](docs/lightsage_agents.md) - List runnable coding-agent harness and model combinations
  * [`v2-agents-list`](docs/lightsage_agents_v2-agents-list.md) - List Agents
  * [`v2-countries-list`](docs/lightsage_agents_v2-countries-list.md) - List Eval Run Countries
* [`repositories`](docs/lightsage_repositories.md) - Manage reusable Git repository workspaces
  * [`v2-repositories-list`](docs/lightsage_repositories_v2-repositories-list.md) - List Repositories
  * [`v2-repositories-create`](docs/lightsage_repositories_v2-repositories-create.md) - Create Repository
  * [`v2-repositories-retrieve`](docs/lightsage_repositories_v2-repositories-retrieve.md) - Retrieve Repository
  * [`v2-repositories-update`](docs/lightsage_repositories_v2-repositories-update.md) - Update Repository
  * [`v2-repositories-delete`](docs/lightsage_repositories_v2-repositories-delete.md) - Delete Repository
* [`environments`](docs/lightsage_environments.md) - List reusable runtime environments without exposing secret values
  * [`v2-environments-list`](docs/lightsage_environments_v2-environments-list.md) - List Environments
* [`MCP-servers`](docs/lightsage_MCP-servers.md) - List reusable MCP server integrations without exposing credentials
  * [`v2-mcp-servers-list`](docs/lightsage_MCP-servers_v2-mcp-servers-list.md) - List MCP Servers
* [`clis`](docs/lightsage_clis.md) - List reusable command-line interfaces without exposing setup commands
  * [`v2-clis-list`](docs/lightsage_clis_v2-clis-list.md) - List CLIs
* [`skills`](docs/lightsage_skills.md) - List reusable skills available to workflows and evals
  * [`v2-skills-list`](docs/lightsage_skills_v2-skills-list.md) - List Skills
* [`surfaces`](docs/lightsage_surfaces.md) - Operations for surfaces
  * [`list`](docs/lightsage_surfaces_list.md) - List Surfaces
  * [`entries`](docs/lightsage_surfaces_entries.md) - List Surface Entries

</details>
<!-- End Commands [operations] -->

<!-- Start Request Body Input [stdinpiping] -->
## Request Body Input

Commands that accept a request body take it three ways, with a clear priority chain. The examples use `lightsage library redirects create`; every body-bearing command works the same way and prints its exact request schema with `--schema`.

### Individual flags (highest priority)

Each top-level body field is a flag:

```bash
lightsage library redirects create --from-url 'https://parched-gloom.biz/' --to-url 'https://shiny-someplace.info'
```

### `--body` flag

Provide the entire request body as a JSON string:

```bash
lightsage library redirects create --body '{"from_url":"https://parched-gloom.biz/","to_url":"https://shiny-someplace.info"}'
```

Individual flags override `--body` values:

```bash
# Sends {"from_url":"https://parched-gloom.biz/ (updated)","to_url":"https://shiny-someplace.info"}
lightsage library redirects create --body '{"from_url":"https://parched-gloom.biz/","to_url":"https://shiny-someplace.info"}' --from-url 'https://parched-gloom.biz/ (updated)'
```

### Stdin piping (lowest priority)

Pipe JSON into any command that accepts a request body:

```bash
echo '{"from_url":"https://parched-gloom.biz/","to_url":"https://shiny-someplace.info"}' | lightsage library redirects create
```

Individual flags override stdin values:

```bash
# Sends {"from_url":"https://parched-gloom.biz/ (updated)","to_url":"https://shiny-someplace.info"}
echo '{"from_url":"https://parched-gloom.biz/","to_url":"https://shiny-someplace.info"}' | lightsage library redirects create --from-url 'https://parched-gloom.biz/ (updated)'
```

This is useful for chaining commands, reading from files, or scripting:

```bash
# Read body from a file
lightsage library redirects create < request.json

# Pipe from another command
curl -s https://example.com/request.json | lightsage library redirects create
```

### Priority

When multiple input methods are used, the priority is:

| Priority | Source | Description |
|----------|--------|-------------|
| 1 (highest) | Individual flags | `--from-url ...` always wins |
| 2 | `--body` flag | Whole-body JSON via flag |
| 3 (lowest) | Stdin | Piped JSON input |
<!-- End Request Body Input [stdinpiping] -->

<!-- Start Server Selection [server] -->
## Server Selection

### Override Server URL

Use `--server-url` to override the server URL entirely, bypassing any named or indexed server selection:

```bash
lightsage --server-url https://custom-api.example.com eval-results list
```

**Precedence**: `--server-url` > `--server` > default
<!-- End Server Selection [server] -->

<!-- Start Output Formats [output-formats] -->
## Output Formats

Every command supports a `--output-format` flag that controls how the response is rendered to stdout.

### Available formats

| Format | Flag | Description |
|--------|------|-------------|
| Pretty | `--output-format pretty` (default) | Aligned key-value pairs with color, nested indentation. Human-readable at a glance. |
| JSON | `--output-format json` | JSON output. Passthrough when the response is already JSON (preserves original field order and numeric precision). Falls back to typed marshaling otherwise. |
| YAML | `--output-format yaml` | YAML output via standard marshaling. |
| Table | `--output-format table` | Tabular output for array responses. |
| TOON | `--output-format toon` | [Token-Oriented Object Notation](https://github.com/toon-format/spec) — a compact, line-oriented format that typically uses 30–60% fewer tokens than JSON. Well-suited for piping responses into LLM prompts. |

```bash
# Default pretty output
lightsage eval-results list

# Machine-readable JSON
lightsage eval-results list --output-format json

# TOON for LLM-friendly compact output
lightsage eval-results list --output-format toon

# Pipe JSON to jq without using --output-format
lightsage eval-results list --output-format json | jq '.'
```

### jq filtering

Use `--jq` to filter or transform the response inline using a [jq](https://jqlang.org) expression. This always outputs JSON and overrides `--output-format`:

```bash
# Extract a single field
lightsage eval-results list --jq '.'

# Reshape with any jq program; --raw-output prints string results as plain text (like jq -r)
lightsage eval-results list --jq '.' --raw-output
```

### Color control

Use `--color` to control terminal colors:

| Value | Behavior |
|-------|----------|
| `auto` (default) | Color when stdout is a TTY, plain text otherwise |
| `always` | Always colorize |
| `never` | Never colorize |

The `NO_COLOR` and `FORCE_COLOR` environment variables are also respected.

### Streaming and pagination

When using `--all` (pagination) or streaming operations, output is written incrementally as items arrive:

| Format | Streaming behavior |
|--------|-------------------|
| `json` | One compact JSON object per line ([NDJSON](https://github.com/ndjson/ndjson-spec)) |
| `yaml` | YAML documents separated by `---` |
| `toon` | One TOON-encoded object per block, separated by blank lines |
| `pretty` (default) | Pretty-printed items separated by blank lines |
<!-- End Output Formats [output-formats] -->

<!-- Start Error Handling [errors] -->
## Error Handling

The CLI uses standard exit codes to indicate success or failure:

| Exit Code | Meaning |
|-----------|---------|
| `0` | Success |
| `1` | Runtime/API failure |
| `2` | Usage or input failure |
| `3` | Authentication or authorization failure |

On success, the response data is printed to **stdout** as JSON. On failure, error details are printed to **stderr**.

```bash
# Capture output and handle errors
lightsage eval-results list --output-format json > output.json 2> error.log
if [ $? -ne 0 ]; then
  echo "Error occurred, see error.log"
fi
```
This CLI uses unclassified error rendering outside agent mode: pretty and TOON print the API error text as received, while `--output-format json` and `--jq` emit the unclassified envelope (including the configure `_hint` for HTTP 401/403) plus `exit_code`. Agent mode always emits the classified JSON envelope with `exit_code`, `error_type`, optional `error_reason`, `message`, `hints`, and optional `status_code` — see [For AI agents](#for-ai-agents).
<!-- End Error Handling [errors] -->

<!-- Start Diagnostics [diagnostics] -->
## Diagnostics

The CLI includes two diagnostic flags available on all commands:

### Dry Run

Preview what would be sent without making any network calls:

```bash
lightsage eval-results list --dry-run
```

In human output modes, stdout is empty and the `[DRY-RUN]` block goes to stderr. It includes:
- HTTP method and URL
- Request headers (sensitive values redacted)
- Request body preview (sensitive fields redacted)

With `--output-format json`, or with a caller-explicit `--jq`, stderr is silent and stdout is NDJSON: one compact preview object per would-be request. The jq filter is not applied, and command-declared jq presets do not select the JSON protocol.

```json
{"dry_run":true,"request":{"method":"POST","url":"https://…","headers":{"Accept":["application/json"],…},"body":<JSON value | string | null>}}
```

JSON bodies remain structured; text bodies are strings; binary bodies are `"<bytes:N>"`; absent bodies are `null`. Headers retain all values as arrays, with credentials replaced by `[REDACTED]`. Dry-run never reads the OS keychain, but credentials supplied by flag, environment, or config file still appear redacted. The command exits successfully without contacting the API.

Local mutation commands emit one `{"dry_run":true,"local":true,"command":"…","message":"…"}` object in place of a preview; filter with `select(.request)` or `select(.local)`.

### Debug

Log request and response diagnostics while running normally:

```bash
lightsage eval-results list --debug
```

Debug output goes to stderr and includes:
- Request method, URL, headers, and body preview
- Response status, headers, and body preview
- Transport errors (if any)

The command still executes normally and produces its regular output on stdout.

### Flag Precedence

If both `--dry-run` and `--debug` are set, `--dry-run` takes precedence and no network calls are made.

### Security

Sensitive information is automatically redacted in diagnostic output:
- **Headers**: `Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`, and other security headers show `[REDACTED]`
- **Body**: JSON fields named `password`, `secret`, `token`, `api_key`, `client_secret`, etc. show `[REDACTED]`
- **Binary data**: binary media and canonical base64 strings are replaced with `<bytes:N>`
- **URL query**: credential-like query parameters are replaced with `[REDACTED]`

Diagnostic output should still be treated as potentially sensitive operational data.
<!-- End Diagnostics [diagnostics] -->

<!-- Placeholder for Future Speakeasy SDK Sections -->

# Development

## Maturity

This CLI is in beta, and there may be breaking changes between versions without a major version update. Therefore, we recommend pinning usage
to a specific package version. This way, you can install the same version each time without breaking changes unless you are intentionally
looking for the latest version.

## Contributions

While we value open-source contributions to this CLI, this library is generated programmatically. Any manual changes added to internal files will be overwritten on the next generation. 
We look forward to hearing your feedback. Feel free to open a PR or an issue with a proof of concept and we'll do our best to include it in a future release. 

### CLI Created by [Speakeasy](https://www.speakeasy.com/?utm_source=github-com/lightsagehq/cli&utm_campaign=cli)
