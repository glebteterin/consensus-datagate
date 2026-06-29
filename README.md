# consensus-datagate

A home for AI agents. Each agent is a separate command under `cmd/`, sharing the
`internal/` packages. Agents:

- **`pr-approver`** — auto-approves & merges GitHub PRs via an LLM + criteria.
- **`jira-bot`** — a Mattermost bot that queries Jira and manages tickets on request.

## pr-approver

A long-running, Dockerised polling service that auto-approves and merges GitHub
pull requests for a single org. Each open PR is evaluated by an OpenAI model
against a list of criteria you supply; the final approve/reject decision is then
computed deterministically in code.

### How it decides

You provide a JSON array of criteria. Each criterion has a `name`, a
`description`, an `approve` flag, and an optional `altToken` flag:

```json
[
  { "name": "docs-only",   "description": "Only documentation files change", "approve": true },
  { "name": "touches-ci",  "description": "Modifies CI/CD config",           "approve": false },
  { "name": "release-bot", "description": "Opened by the release bot",       "approve": true, "altToken": true }
]
```

For each open PR, the agent:

1. Sends the PR (title, body, changed files, truncated diff) and the criteria
   **names + descriptions** to the LLM. The `approve` flags are **never** sent —
   the model only classifies which criteria a PR matches.
2. Applies the **"any reject wins"** rule to the matched criteria:
   - any matched criterion with `approve: false` → **reject** (skip),
   - otherwise, at least one matched `approve: true` → **approve + merge**,
   - nothing matched → **skip**.
3. On approve: submits an approving review, then squash-merges once the PR is
   mergeable and all checks/statuses are green.

This keeps the approve/reject logic auditable and deterministic; the LLM only
performs classification.

### Alternative approval token (`altToken`)

Some rules should approve under a **different identity** — e.g. a PR opened by an
automated bot that branch protection won't let the primary token approve. Set
`"altToken": true` on such a criterion (it's a rule **attribute**, not part of
the description). When a matched approving criterion has `altToken: true`, the
approving review is submitted with `GITHUB_ALT_TOKEN` instead of `GITHUB_TOKEN`.

- Scope: the alternative token is used **only for the approving review**. The
  merge always uses the primary `GITHUB_TOKEN`.
- If any criterion sets `altToken: true` but `GITHUB_ALT_TOKEN` is not
  configured, the agent **fails fast at startup**.

### Idempotency & checks-pending behaviour

The agent recognises PRs it has already approved (by **either** the primary or
the alternative login) and will not re-evaluate them — it only retries the merge.
So if checks aren't green yet, the PR is approved immediately and merged on a
later poll once checks pass, without spending another LLM call.

### Configuration

All configuration is via environment variables — see [`.env.example`](.env.example).
Required: `GITHUB_TOKEN` (PAT with PR read/write on the org), `GITHUB_ORG`,
`OPENAI_API_KEY`. Notable optional flags: `GITHUB_ALT_TOKEN` (see above —
required only when a rule uses `altToken`), `DRY_RUN=true` (log decisions without
approving/merging — use this first), `REQUIRE_CHECKS`, `MERGE_METHOD`,
`POLL_INTERVAL`.

### Run

Local:

```sh
export $(grep -v '^#' .env | xargs)   # or set vars another way
go run ./cmd/pr-approver
```

Docker:

```sh
cp .env.example .env            # fill in tokens
cp criteria.example.json criteria.json   # edit to taste
docker compose up --build pr-approver
```

### Layout

```
cmd/pr-approver/      entrypoint (wiring + graceful shutdown)
internal/config/      env config loading + validation
internal/criteria/    criteria loading + the "any reject wins" decision rule
internal/github/      go-github wrapper (list PRs, diff, reviews, checks, approve, merge)
internal/llm/         OpenAI classifier (PR + criteria -> matched names)
internal/approver/    polling loop orchestration
```

## jira-bot

A long-running Mattermost bot that other agents (and humans) talk to in natural
language to query Jira and manage tickets — search, read, create, comment,
transition status, assign, and update fields. It connects to Mattermost over the
WebSocket API, and on each message it runs an OpenAI **tool-use loop** whose
tools are backed by the Jira Cloud REST API, then replies in-thread.

### How it works

1. The bot listens on the Mattermost WebSocket and reacts to DMs and/or
   @mentions (configurable via `RESPOND_TO`). It always ignores its own posts to
   prevent bot-to-bot loops.
2. The message (optionally with prior thread context) is sent to the model along
   with the Jira toolset. The model decides which tools to call; a deterministic
   dispatcher executes them against Jira and feeds results back, looping until
   the model produces a final answer (bounded by `MAX_TOOL_STEPS`).
3. The answer is posted back in the same thread.

### Tools the model can use

`search_issues` (JQL), `get_issue`, `create_issue`, `add_comment`,
`list_transitions`, `transition_issue`, `find_user`, `assign_issue`,
`update_issue`. Write tools are skipped with an explanatory message when
`DRY_RUN=true`.

### Configuration

See [`.env.jira-bot.example`](.env.jira-bot.example). Required: `MATTERMOST_URL`,
`MATTERMOST_TOKEN` (bot token), `JIRA_BASE_URL`, `JIRA_EMAIL`, `JIRA_API_TOKEN`
(Atlassian API token), `OPENAI_API_KEY`. Start with `DRY_RUN=true` to confirm
reads work before enabling writes.

### Run

```sh
cp .env.jira-bot.example .env.jira-bot   # fill in tokens
go run ./cmd/jira-bot                     # local (export the vars first)
# or
docker compose up --build jira-bot
```

### Layout (jira-bot-specific)

```
cmd/jira-bot/         entrypoint (wiring + graceful shutdown)
internal/config/      LoadJiraBot() config (jirabot.go)
internal/mattermost/  minimal WebSocket bot client (events, reply, thread)
internal/jira/        Jira Cloud v3 REST client
internal/llm/         reusable OpenAI tool-use loop (tools.go)
internal/jirabot/     tool schemas + dispatch + message orchestration
```

## Development

```sh
go build ./...
go vet ./...
go test ./...
```

New agents live alongside the existing ones under `cmd/`, reusing the shared
`internal/` packages. The Docker image is parameterised by an `AGENT` build arg
(see `Dockerfile` / `docker-compose.yml`).
