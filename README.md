# vibe-openai-bridge

A localhost-only HTTP bridge that exposes an OpenAI-compatible
`POST /v1/chat/completions` API (plus `GET /v1/models`) backed by Mistral's
`vibe-acp` subprocess speaking ACP v1 (newline-delimited JSON-RPC 2.0 over
stdio). One `vibe-acp` process holds multiple ACP sessions; the bridge maps
OpenAI conversation ids to ACP sessions.

Pure Go, standard library only. The host still needs `vibe-acp` installed and
authenticated (e.g. `MISTRAL_API_KEY` in the environment).

## Build & run

```sh
go build -o bridge ./cmd/bridge
BRIDGE_AUTH_TOKEN=... ./bridge
```

or directly: `go run ./cmd/bridge`

## Configuration (environment variables)

| Variable | Default | Purpose |
| --- | --- | --- |
| `BRIDGE_BIND_ADDR` | `127.0.0.1` | Bind address. Must be loopback; anything else is refused at startup. |
| `BRIDGE_PORT` | `8080` | Listen port. |
| `BRIDGE_AUTH_TOKEN` | — | Bearer token required on every route. |
| `BRIDGE_AUTH_TOKEN_FILE` | — | File to read the bearer token from (used if `BRIDGE_AUTH_TOKEN` is unset). At least one of the two is required. |
| `BRIDGE_ACP_COMMAND` | `vibe-acp` | ACP agent command spawned as a child process. |
| `BRIDGE_STATE_FILE` | `~/.vibe-acp-bridge/sessions.json` | Disk persistence for the conversation → ACP session map. |
| `BRIDGE_SESSION_CWD` | current directory | Working directory passed to `session/new`. |
| `BRIDGE_SESSION_TTL` | `30m` | Idle TTL for ACP sessions (evicted via `session/close`). `0` disables eviction. |
| `BRIDGE_MODEL_ID` | `vibe-acp` | Model id advertised by `GET /v1/models` and echoed in completions. |
| `BRIDGE_SESSION_MODE` | `accept-edits` | Session mode set via `session/set_config_option` after `session/new` (`accept-edits` or `auto-approve`). |
| `BRIDGE_PERMISSION_POLICY` | `allow` | Fixed answer to every `session/request_permission`: `allow` (`allow_once`) or `deny` (`reject_once`). |

## API

* `POST /v1/chat/completions` — OpenAI Chat Completions. `stream: true` returns
  SSE (`text/event-stream`) ending with `data: [DONE]`. Conversation continuity:
  pass `conversation_id` in the request body, else the `user` field is used, else
  a fresh UUID is generated per request. Only the latest user message is sent to
  the ACP session per turn; the ACP session holds the history. Unsupported
  sampling params (`temperature`, `top_p`, …) are silently dropped.
* `GET /v1/models` — static list advertising the bridge model id.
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
`mistral-vibe==2.9.4` + `mcp==1.30.0`. Run it locally the same way:

```sh
go build -o bridge ./cmd/bridge
MISTRAL_API_KEY=... python3 scripts/live_integration_test.py --binary ./bridge --port 18099 --token ci-live-token
```
