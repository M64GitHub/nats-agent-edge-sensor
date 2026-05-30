# CLAUDE.md

Orientation for Claude Code working in **nats-agent-edge-sensor**. The
user-facing docs and the architecture diagram live in `README.md` — read it
first; this file is the working guide for making changes.

## What this is

A small, runnable demo of the
[Synadia Agent Protocol for NATS](https://github.com/synadia-ai/synadia-agent-sdk-docs),
built for a conference talk. An LLM agent in the **cloud** answers questions
about a temperature sensor on a **chip on the local network**, by calling a
tool that crosses two separate NATS systems. The punchline: the agent reaches
hardware on a NATS domain it isn't even connected to.

## Mental model — two NATS domains

```
agent (cloud / NGS)  --read_chip_temp tool-->  sensors.chip_temp     [cloud]
                                                       │
                                                 cmd/bridge   ← the ONLY thing
                                                       │         with two connections
                                                       ▼
                                          ionode-01.hal.chip_temp    [local 127.0.0.1]
                                                       │
                                                 ESP32 / cmd/mock-esp32
```

- **agent** (`agent/agent.ts`) connects only to the cloud. Its `read_chip_temp`
  tool does one `nc.request("sensors.chip_temp")`. It has no idea a second
  domain exists.
- **bridge** (`cmd/bridge/main.go`) is the only process with two connections:
  it serves `sensors.chip_temp` on the cloud and, per request, reads
  `ionode-01.hal.chip_temp` on localhost.
- **sensor** is a real ESP32 on the local server, or `cmd/mock-esp32` for
  hardware-free runs.

## Layout

| Path              | What / how to run                                                                   |
| ----------------- | ----------------------------------------------------------------------------------- |
| `agent/`          | TS tool-calling agent. **Published SDK from npm** (`@synadia-ai/agent-service` + `@synadia-ai/agents` `^0.5.2`) — no `file:` links. `npm start` (tsx) or `bun agent.ts`. |
| `cmd/bridge/`     | Go microservice (nats.go + `micro`). The two-domain bridge.                          |
| `cmd/mock-esp32/` | Go stand-in sensor. `MOCK_TEMP`, `MOCK_RISE_C_PER_S`.                                |

## Running / testing

Four terminals (full version in `README.md`):

```sh
nats-server                                                       # 1. local "edge" NATS
go run ./cmd/mock-esp32                                           # 2. sensor (or real ESP32)
NATS_CONTEXT=synadia-cloud go run ./cmd/bridge                    # 3. bridge
cd agent && npm install && NATS_CONTEXT=synadia-cloud npm start   # 4. agent
```

Drive the agent:

```sh
nats --context synadia-cloud req agents.prompt.tools.$USER.main \
  "The safe limit is 60°C. Is the chip within limits?" \
  --replies=0 --reply-timeout=45s --timeout=90s
```

Read the sensor directly, no LLM — handy for isolating a hop:

```sh
nats req --raw ionode-01.hal.chip_temp ""                  # straight to the chip (local)
nats --context synadia-cloud req --raw sensors.chip_temp "" # through the bridge (cloud)
```

To verify a change end-to-end, run the whole chain with the mock and confirm
the agent's verdict matches the temperature against the prompt's limit (e.g.
`MOCK_TEMP=67` with a 60°C limit → "not within limits").

## Gotchas — read before changing anything

- **Cloud context.** Agent and bridge both default to context `synadia-cloud`,
  which may not exist on a given machine. Use any context pointing at your NGS
  account: `NATS_CONTEXT=ngs-premium`. **Agent and bridge must share one NGS
  account** so `sensors.chip_temp` is mutually reachable.
- **The two domains are the demo.** Do not "simplify" by giving the agent a
  localhost connection or collapsing the bridge — the cross-domain hop is the
  whole point.
- **Subjects are duplicated constants, by design.** `sensors.chip_temp` (cloud)
  appears in `agent/agent.ts` and `cmd/bridge/main.go`; `ionode-01.hal.chip_temp`
  (local) appears in `cmd/bridge/main.go` and `cmd/mock-esp32/main.go`. Change
  both sides together.
- **ESP32 internal temp reads high and noisy** (~50°C idle). The "too hot"
  threshold lives in the **prompt**, not the code, so it's tunable live.
- **Ollama model:** `llama3.1:8b` (tool-capable, clean output). `gemma*` can't
  tool-call; `qwen3` works but emits `<think>` clutter. Override `OLLAMA_MODEL`.
- **Tool-calling is two `/api/chat` round-trips:** a non-streamed decision turn,
  then a streamed answer turn. Don't collapse them — the decision turn needs a
  clean `tool_calls` array.

## Conventions

- Before committing: `gofmt -l cmd/` prints nothing, `go build ./...` passes,
  and `cd agent && npx tsc --noEmit` is clean.
- Apache-2.0. Keep the env-var table in `README.md` in sync with what the code
  actually reads.
- The agent is a trimmed sibling of the upstream `03-tools.ts` example in
  `synadia-ai/synadia-agents` — port relevant fixes between them when it makes
  sense.

## On macOS

```sh
brew install go node ollama nats-server
brew tap nats-io/nats-tools && brew install nats-io/nats-tools/nats
ollama pull llama3.1:8b
```

The `nats` CLI stores contexts in `~/.config/nats/context/` on macOS too, so
the bridge's context-file reading works unchanged. `$USER` in the drive command
resolves to your Mac username (the agent registers as
`agents.prompt.tools.<USER>.main`).

## Status (2026-05-30)

- Verified end-to-end on Linux against the `ngs-premium` context + the mock
  sensor: the agent correctly reasons about temperature vs. the prompt's limit,
  and `nats micro ls` shows both `agents` and `sensor-bridge` on the cloud.
- **Not yet** exercised with the real ESP32, nor with a context literally named
  `synadia-cloud` (that context still needs creating, or just keep using
  `ngs-premium`).
