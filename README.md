# vibe-openai-bridge

An HTTP bridge that exposes an OpenAI-compatible
`POST /v1/chat/completions` API (plus `GET /v1/models`) backed by Mistral's
`vibe-acp` subprocess speaking ACP v1 (newline-delimited JSON-RPC 2.0 over
stdio). One `vibe-acp` process holds multiple ACP sessions; the bridge maps
OpenAI conversation ids to ACP sessions.

Pure Go, standard library only. Outside Docker, the host still needs `vibe-acp`
installed and authenticated (e.g. `MISTRAL_API_KEY` in the environment).

## Build & run

```sh
go build -o bridge ./cmd/bridge
BRIDGE_AUTH_TOKEN=... ./bridge
```

or directly: `go run ./cmd/bridge`

## Docker

The image bundles the bridge binary and the pinned `vibe-acp`
(`mistral-vibe==3.2.7` + `mcp==2.3.0`).

```sh
cp .env.example .env
docker compose build
docker compose run -it --rm bridge vibe
docker compose up -d
```

Set a strong `BRIDGE_AUTH_TOKEN` in `.env` before starting: the stack publishes
port 8080 on all interfaces, so the bearer token is the only protection. The
`vibe` run is a one-time onboarding that saves the Mistral API key to
`~/.vibe/.env` on the `vibe-home` volume; alternatively set `MISTRAL_API_KEY` in
`.env` (the onboarding file takes precedence when both are present).

- API: `http://localhost:8080`, also reachable from the LAN.
- `workspace` volume: the agent's `BRIDGE_SESSION_CWD`; files it creates persist there.
- Session state is ephemeral: ACP sessions live in the `vibe-acp` child process and do not survive container restarts.
- Prebuilt images: `ghcr.io/goncalojoaocorreia/vibe-openai-bridge` (`latest` and `vX.Y.Z` tags), published on every release merge to `main`. The package is private; run `docker login ghcr.io` with a GitHub PAT first.

## Configuration (environment variables)

| Variable | Default | Purpose |
| --- | --- | --- |
| `BRIDGE_BIND_ADDR` | `127.0.0.1` | Bind address. Must be `localhost` or an IP literal. |
| `BRIDGE_PORT` | `8080` | Listen port. |
| `BRIDGE_AUTH_TOKEN` | — | Bearer token required on every route. |
| `BRIDGE_AUTH_TOKEN_FILE` | — | File to read the bearer token from (used if `BRIDGE_AUTH_TOKEN` is unset). At least one of the two is required. |
| `BRIDGE_ACP_COMMAND` | `vibe-acp` | ACP agent command spawned as a child process. |
| `BRIDGE_STATE_FILE` | `~/.vibe-acp-bridge/sessions.json` | Disk persistence for the conversation → ACP session map. |
| `BRIDGE_SESSION_CWD` | current directory | Working directory passed to `session/new`. |
| `BRIDGE_SESSION_TTL` | `30m` | Idle TTL for ACP sessions (evicted via `session/close`). `0` disables eviction. |
| `BRIDGE_MODEL_ID` | `vibe-acp` | Fallback `model` label while the agent has not reported one. |
| `BRIDGE_SESSION_MODE` | `accept-edits` | Session mode set via `session/set_config_option` after `session/new` (`accept-edits` or `auto-approve`). |
| `BRIDGE_PERMISSION_POLICY` | `allow` | Fixed answer to every `session/request_permission`: `allow` (`allow_once`) or `deny` (`reject_once`). |

## API

* `POST /v1/chat/completions` — OpenAI Chat Completions. `stream: true` returns
  SSE (`text/event-stream`) ending with `data: [DONE]`. Conversation continuity:
  pass `conversation_id` in the request body, else the `user` field is used. When
  both are present the bridge runs in session mode: only the latest user message
  is sent to the ACP session per turn, and the ACP session holds the history.
  When neither `conversation_id` nor `user` is provided the bridge runs in
  stateless mode: the full message history (system instructions, prior
  user/assistant turns as a transcript, and the final user message) is forwarded
  to a fresh ephemeral ACP session that is closed after the response. Stateless
  sessions are not persisted to the state file. Unsupported sampling params
  (`temperature`, `top_p`, …) are silently dropped. `response_format` is rejected
  with `400` (`unsupported_response_format`) — clients that need JSON mode should
  request it via prompt instructions and validate the response themselves.
  `model` selects the `vibe-acp` model alias (see `GET /v1/models`) via ACP
  `session/set_config_option`; unknown aliases are rejected with `400`
  (`invalid_model`). When omitted, the session keeps its current model, and
  responses echo the model actually used.
* `GET /v1/models` — the model catalog reported by `vibe-acp` (model aliases
  as `id`, display names as `name`), fetched on first use and cached.
* `GET /healthz` — health check (also behind bearer auth).

All routes require `Authorization: Bearer <BRIDGE_AUTH_TOKEN>`.

## Tests

```sh
go test ./...
```

CI runs `go vet ./...` and `go test -race -count=1 ./...` on every pull request
(`.github/workflows/unit.yml`).

A manually triggered workflow (`.github/workflows/live-vibe-acp.yml`,
`workflow_dispatch`, not run on PRs) runs
`scripts/live_integration_test.py` against a real `vibe-acp` subprocess. It needs
the `MISTRAL_API_KEY` repository secret and installs the pinned working combo
`mistral-vibe==3.2.7` + `mcp==2.3.0`. Run it locally the same way:

```sh
go build -o bridge ./cmd/bridge
MISTRAL_API_KEY=... python3 scripts/live_integration_test.py --binary ./bridge --port 18099 --token ci-live-token
```
