---
title: web_search status
date: 2026-10-13
status: active
tags: [status]
---

# Status

> Where the project stands today.
> Design lives in [ARCHITECTURE.md](ARCHITECTURE.md); unresolved work in [OPEN_ITEMS.md](OPEN_ITEMS.md).

## Toolchain

| What | Version | Notes |
| --- | --- | --- |
| `go` directive | 1.27.0 (go.mod) | The source of truth, not the installed toolchain. |
| Installed Go | go1.27.5 darwin/arm64 | Matches the directive. |
| golangci-lint | 2.16.0 | Built with go1.27.4; invoked through `task lint:ci`. |
| go-task | 3.54.0 | `/opt/homebrew/bin/task`. |
| markdownlint-cli2 | 0.23.3 (markdownlint 0.41.1) | Invoked through `task lint:md`. |

The directive is a floor, not a preference.
`encoding/json/v2` and `encoding/json/jsontext` are GA in Go 1.27, and Go 1.27's
`stdversion` vet check — on by default under `go test` — fails the build when json/v2
symbols are used from a module whose directive is older.
That is why the module moved from 1.26.0 to 1.27.0 on 2026-10-13, and why
`GOEXPERIMENT=jsonv2` is gone from the Taskfile and the `run_*.sh` wrappers.

## Health

- `task check` — green on 2026-12-17: `fmt:check`, `vet`, `lint:ci` (0 issues), `test:short`;
  `go test -race ./...` green on 2026-10-21.
- `task lint:md` — green on 2026-11-03.
- Tests live beside the code as `*_test.go` and run without network access:
  `api_test.go`, `auth_test.go`, `config_test.go`, `decisions_test.go`, `deepseek_probe_test.go`,
  `logging_test.go`, `main_test.go`, `mcp_cli_test.go`, `mcp_server_test.go`,
  `models_test.go`, `oauth_e2e_test.go`, plus the vendored suite under `internal/oauth/`.
- Production was rebuilt on 2026-12-17 (restart 12:33Z) with the `decisions` tool listed, so at
  `594fd9d` or later; `serverVersion` is still `0.4.0`, so the startup log cannot name the build.
  It ran `11f354d` from 2026-10-21. OAuth is on: the `answer.service`
  systemd unit executes `bin/answer mcp -port 8086 -transport http` from the repo checkout
  at `/home/debian/Go/src/Answer`, behind nginx at `karma.rrj.pl/answer/mcp` with the
  three blocks from `deploy/nginx-answer.conf` (the shared GET-denying alternation no
  longer includes `answer`). `ANSWER_MCP_OAUTH=true` also switched the JWT guard on —
  before this deploy the endpoint carried a secret but ran unauthenticated.
  Verified live on 2026-10-21 at `7bc8225`: the full register → login → token → MCP →
  refresh flow, both discovery documents, `/health`, `/capabilities`, and bogus-token
  rejection; re-verified at `4b0dd95` after the GeminiMCP decouple: 401 challenge with
  `resource_metadata`, both discovery documents, `/health`, `/capabilities` (`oauth: true`),
  and a static-token round trip on the new `answer-mcp` pair — initialize 200,
  `notifications/initialized` 202, `tools/list` 200, session DELETE 200 — while a token on
  the old `gemini-mcp` pair is now refused with 401.
  Provider and keys come from the unit's `Environment=` block, not from `.env` (see the
  precedence note in [ARCHITECTURE.md](ARCHITECTURE.md)).
  Deployment is manual: push, then on the VPS `git pull`, `task deps`,
  `task build`, restart the unit; nothing in this repository automates it.
  A unit-file change goes up _before_ the restart, or startup fails validation on a
  variable the new binary no longer reads.
  The claude.ai connector is connected: added with URL `https://karma.rrj.pl/answer/mcp`
  and empty client ID/secret (dynamic registration), browser login completed by the owner
  on 2026-10-21. The production `tools/list` at `11f354d` also confirms the corrected
  annotations. Nothing is outstanding on the OAuth port; the plan is retired to
  `docs/retired/PLAN.md`.
- Releases: v0.4.0 (2026-10-21) is the latest tag and matches `serverVersion` (config.go:27). It covers
  everything since v0.3.5 — multi-provider support, the Go 1.27 and json/v2 move, mcp-go v1.3.0, the
  OAuth 2.1 connector auth, and the GeminiMCP decouple. Both `CHANGELOG.md` and `Release Notes.md` carry
  the section; the GitHub release body is the long-form one. The 2026-12-17 rebuild put the bump
  on the box; production now reports `0.4.0`.

## Recent changes

### 2026-12-17 — `decisions` over IPv4 on karma (`624ad8e`)

- On karma every `decisions` call failed with a bare `HTTP 400`. Google's body was
  `{"error":{"code":"invalid_request","message":"User location is not supported for the API use."}}`.
- Cause: Gemini geolocates the caller by source address, and karma (OVH Warsaw) reaches
  `generativelanguage.googleapis.com` over IPv6 by default. Tested through karma with the same key:
  IPv4 200, IPv6 400. The same key works from the Warsaw dev box.
  Vertex AI with a gcloud token also answered over IPv4, but it refuses API keys outright, so it was not needed.
- Fix: the decisions client dials `tcp4` through a cloned transport (`ipv4Transport`, decisions.go);
  `gpt_websearch` is unchanged.
- The bare 400 came from `decisionHTTPError` reporting only listed codes. It now reports and logs
  (`Warn "decisions upstream error"`) the upstream `code`, `status` and `reasons` when they are
  identifier-shaped, and never the `message`. `TestDecisionDiagnostics` was changed accordingly:
  free text and non-JSON bodies are still withheld.
- Verified locally: `task check` green; a full `tools/call` through `NewMCPServer` answered over IPv4.
  Not yet deployed to karma.

### 2026-12-17 — Gemini `decisions` tool, dependency refresh

- New optional MCP tool `decisions` (decisions.go), registered only when `GEMINI_API_KEY` is set.
  It validates arguments against `decisions.schema.json` and calls `gemini-decision-2` through
  the go-genai SDK's `interactions.Decisions.Create`, returning Google's full JSON response.
  Annotated read-only, non-destructive, idempotent, open-world.
- `task deps:update`: mcp-go v1.3.0 → v1.10.0, jwt v5.3.1 → v5.4.0, x/term v0.47.0 → v0.49.0;
  genai v1.84.0 added (latest). No code change was needed for mcp-go 1.10.
  genai is the one new direct dependency: it replaces a hand-rolled POST with Google's typed
  client, and only `interactions` is linked; the binary grows by about 3.6 MB.
- `go fix ./...` modernized `auth.go` (a selector key for the embedded `RegisteredClaims`,
  `slices.Contains`). Its `internal/oauth` rewrites (`strings.Cut`, range-over-int, `wg.Go`)
  were reverted because that package is vendored from Pushover.
- Verified live against Google with a valid key. The key resolution is a trap:
  `godotenv/autoload` does not override an exported variable, so a stale `GEMINI_API_KEY`
  in the shell beats `.env` and Google answers `400 API_KEY_INVALID`.
- `task check` green; golangci-lint 2.16.0.

### 2026-11-03 — DeepSeek API documentation refresh

- Read DeepSeek's release notes and its Search, Fetch, and vision documentation and recorded
  the durable facts in [ARCHITECTURE.md](ARCHITECTURE.md): `deepseek-flash` is a rolling alias
  now resolving to DeepSeek-V4.1-Flash-1017 (2026-10-17), with API shape and pricing unchanged.
- The standalone Search and Fetch APIs (`POST https://api.deepseek.com/v1/tools/search`,
  `POST https://api.deepseek.com/v1/tools/fetch`, opened 2026-10-17) are documented as
  available but not adopted — this project keeps using the Responses API's server-side
  `web_search` tool. No code changed.

### 2026-10-21 — v0.4.0 released

- `serverVersion` moved `0.3.5` → `0.4.0` (config.go:27), the first release since 2025-12-08.
- Both changelogs gained the v0.4.0 section — `CHANGELOG.md` in its terse flat style,
  `Release Notes.md` in the long-form nested style that GitHub release bodies are cut from —
  with a 💥 Breaking Changes section for the auth-secret rename, the new static token pair, the
  required `exp` claim, and the slimmed claims.
- Tagged `v0.4.0` (annotated, matching the existing tags) and published as a GitHub release with
  no binary asset, as before.
- Scratch helpers under `tmp/` from the deployment verification were removed; `mcp -generate-token`
  and `mcp -hash-password` cover the same ground from the shipped binary.

### 2026-10-21 — tool annotations set explicitly

- `gpt_websearch` now carries `title`, `readOnlyHint`, `destructiveHint`, `idempotentHint`,
  and `openWorldHint` (mcp_server.go:126-130), matching PolCritique. Without them mcp-go
  emits the MCP spec defaults, so the live `tools/list` had been advertising a read-only web
  search as `readOnlyHint: false, destructiveHint: true` — which makes clients gate it behind
  approval prompts. Spotted in the production `tools/list` response during the decouple
  verification. Asserted in `TestGptWebsearch_ToolsList_SchemaShape`.
- Shipped as `11f354d` and live on karma: the production `tools/list` returns
  `readOnlyHint: true, destructiveHint: false, idempotentHint: true, openWorldHint: true`.

### 2026-10-21 — decoupled from GeminiMCP

- `ANSWER_AUTH_SECRET_KEY` replaces `GEMINI_AUTH_SECRET_KEY` in `main.go`, `config.go`,
  `mcp_cli.go`, the staged unit, and the docs; the production secret was rotated at the same
  time (`openssl rand -hex 32`), so the rename and the rotation land together.
- The static JWT pair is now `answer-mcp` / `answer-mcp-user` (auth.go:17) instead of the
  borrowed `gemini-mcp` / `gemini-mcp-user`. Nothing here needs GeminiMCP's issuer any more,
  and a token minted for that service no longer opens this one.
- `Claims` lost `user_id` and `role` — the guard only ever read the username, and the role
  was unreachable (the OPEN_ITEMS defect this closes). `getUserInfo` / `identityOf` collapse
  into `actorFrom(ctx)` over an `actorKey{}` context value.
- Tests, `tmp/mktoken`, and the docs follow the new pair and variable.

### 2026-10-21 — OAuth 2.1 connector auth, mcp-go v1.3.0

- mcp-go upgraded v0.56.0 → v1.3.0 (matches Pushover; the stateless 2026-07-28 protocol
  core is supported but legacy initialize handshakes still negotiate, so clients are
  unaffected); both transports smoked live after the bump.
- `internal/oauth` vendored from Pushover (identical to the Alerts copy modulo naming):
  OAuth 2.1 authorization server with RFC 9728/8414 discovery, dynamic registration
  plus CIMD, PKCE S256, refresh families, PBKDF2 login, rate limiter, ceilinged store.
  Scope `answer`, realm `answer-mcp`.
- `auth.go` rebuilt on the sibling `authGuard` pattern: one HTTP-layer guard accepting the
  legacy static pair (`gemini-mcp`/`gemini-mcp-user`, GeminiMCP-compatible) beside the
  OAuth pair; 401 challenges carry `resource_metadata` so claude.ai connectors start the
  browser login. `exp` is now required on every bearer; a 4 MiB body cap was added.
- `ANSWER_MCP_*` env set, startup validation, and the `mcp -generate-token` /
  `mcp -hash-password` credential CLIs (x/term added).
- `/health` and `/capabilities` endpoints added (unauthenticated, Pushover parity).
- Full e2e test walks discovery → register → login → token → refresh → MCP call;
  mutation checks confirm the scope and challenge assertions bite.
- Deploy artifacts installed on karma and verified live the same day:
  `deploy/nginx-answer.conf` (three blocks, `answer` removed from the shared
  alternation and backend map) and the unit's `ANSWER_MCP_*` block;
  [OPERATIONS.md](OPERATIONS.md) carries the runbook. `MCPConfigParams` collapsed
  into `MCPConfig`; the README endpoint list was corrected.

### 2026-10-13 — model configuration refresh

- OpenAI collapsed to the single model `gpt-6-luna`, replacing the `gpt-5.4-nano` / `gpt-5.4-mini` / `gpt-5.4` ladder.
- `gpt-5.4-nano` is deprecated with an April 1, 2027 shutdown.
- The OpenAI Responses API web search tool type moved from `web_search_preview` to `web_search` to match the model's documented tool list;
  confirmed live the same day — a `gpt-6-luna` call with search on returned a cited answer, where the old name would have failed with a 400.
- The retired `deepseek-v4-flash` alias was replaced by the rolling alias `deepseek-flash` throughout the docs and the DeepSeek probe file.
- The `deepseek-v4-pro` probe was dropped.

### 2026-10-13 — re-initialized from the Go scaffold, modernized to Go 1.27

- `go.mod` directive 1.26.0 → 1.27.0; `GOEXPERIMENT=jsonv2` removed from `Taskfile.yml`
  and the three `run_*.sh` wrappers; the wrappers now delegate to `task`.
- `go fix` applied: `interface{}` → `any`, redundant per-iteration loop-variable copies
  dropped, `errors.AsType`, `slices.Contains`, and `bytes.SplitSeq` adopted.
- `Taskfile.yml` rebuilt on the house task set — `build`, `run`, `test`, `test:short`,
  `cover`, `fmt`, `fmt:check`, `vet`, `lint`, `lint:ci`, `lint:md`, `tidy`, `deps:update`,
  `check`, `clean`, `release` — with the binary at `bin/answer` and no `GOEXPERIMENT`.
- `.gitignore` reworked: `.claude/*` + `!.claude/rules/` and `.qoder/*` + `!.qoder/rules/`
  so the rules travel with the repo; `AGENTS.md`, `GOLANG.md`, and `*_test.go` un-ignored;
  `*.scaffold`, `.task/`, `coverage.out`, `LSP.md`, and `run_*.sh` added.
  Three test files that had been silently excluded by the `*_test.go` rule are now
  visible to git (see [OPEN_ITEMS.md](OPEN_ITEMS.md)).
- Gate config adopted and tracked: `.golangci.yml`, `.markdownlint.yaml`,
  `.markdownlint-cli2.jsonc`, `tools/markdownlint/`.
- 11 golangci-lint findings cleared across `api.go`, `main.go`, and three test files
  (errcheck, noctx, nolintlint, unparam, staticcheck).
- Role docs written (`docs/ARCHITECTURE.md`, `docs/STATUS.md`, `docs/OPEN_ITEMS.md`),
  `GOLANG.md` filled with this project's stack and conventions, and `POSTGRES.md` deleted —
  the project has no database.
