---
title: web_search open items
date: 2026-10-13
status: active
tags: [open-items]
---

# Open items

> Everything still unresolved: verified defects, debt, and decisions waiting on a human.
> Current state lives in [STATUS.md](STATUS.md).
> Resolved items move to docs/retired/ or are deleted; this file lists only what is open.

## Decisions waiting on a human

- **Is the `gopls-lsp` plugin intentionally off?** `.claude/settings.json` disables
  `gopls-lsp@claude-plugins-official` while the scaffold enables it for Go projects, and
  this project ships an `LSP.md` describing the gopls workflow. Flip it back on, or record
  why it is off. Owner: project owner.
- **`run_release.sh` is stale — delete or repair?** It references `chew-z/GeminiMCP`,
  builds a `mcp-gemini` binary, and hardcodes `v0.1.0`; its own header comment admits it
  was copy-pasted and says fixing it is out of scope. `task release` supersedes it.
  Owner: project owner.
- **Which changelog is canonical?** `CHANGELOG.md` and `Release Notes.md` restate the same
  release history in two shapes — terse flat bullets versus long-form nested ones — and both
  had to be written for v0.4.0. The GitHub release body is the `Release Notes.md` section,
  which is the only reason that file still exists.
  Pick one file to maintain, or describe the release process in a rule.
  Owner: project owner.
- **Two proposed rules are waiting on a yes or no.** Both were drafted but deliberately not
  written — rules are only added on approval — so say the word and they land.
  - `release.md`, scoped to `CHANGELOG.md`, `Release Notes.md`, and `config.go`: the version
    lives in `serverVersion` (config.go:27) and in the changelog heading, both of which have
    to move together; six GitHub releases exist (v0.1.0 … v0.4.0, annotated tag plus notes, no
    binary asset) with no documented procedure, and the one script that claims to do it is stale.
  - `commits.md`, scoped to `**`: Conventional Commits, which every commit in the log
    already follows (`feat(transport): …`, `chore: …`). Recovered from `AGENTS.old.md`.

- **Deploy and verify `624ad8e` on karma.** The IPv4 fix for `decisions` is verified locally only.
  Pull, build, restart, then one `decisions` call through the connector should answer.
  Owner: project owner.
- **A stale `GEMINI_API_KEY` is exported in `~/.zshenv`** (line 139). Google rejects it
  (`API_KEY_INVALID`), and because an exported variable beats `.env`, any local run from that shell
  uses it. Remove it or replace it with the `.env` key; it lives on GoldenAir.
  Owner: project owner.

## Debt

- **2026-10-21 — OAuth state is in-memory** (`oauth.NewStore(nil)`, transport.go:116):
  a restart drops registered clients and refresh tokens, so connectors need a fresh
  browser login once their access token expires, and an issued access token stays valid
  until its `exp` no matter what — keep `ANSWER_MCP_ACCESS_TTL` short. The same trade-off
  is accepted in Pushover and Alerts; see OPERATIONS.md troubleshooting.
