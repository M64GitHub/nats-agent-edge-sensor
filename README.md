# nats-agent-edge-sensor

An LLM agent in the **cloud** that reads a temperature sensor on a **chip on
your desk** — by calling a tool that bridges two completely separate NATS
systems.

It's a small, runnable demonstration of the
[Synadia Agent Protocol for NATS](https://github.com/synadia-ai/synadia-agent-sdk-docs):
give an agent a tool, point that tool at a NATS microservice, and that
microservice can live anywhere — even on a different NATS domain the agent
can't reach directly.

## The idea

The agent process holds only an LLM and **one** NATS connection — to the
cloud (NGS). It has no internet, no sensor, no idea where the data comes from.
When the model needs the chip temperature it calls a tool, and the tool makes
a single NATS request. A Go microservice answers that request — and to do so,
it reaches *down* to a **local** NATS server where an ESP32 publishes its
reading.

```
   ┌──────────────────────────┐
   │  agent.ts (LLM + tool)   │   connection: synadia-cloud (NGS)
   │  Ollama · llama3.1:8b    │
   └────────────┬─────────────┘
                │  read_chip_temp tool →  nc.request("sensors.chip_temp")
                ▼
        ☁  synadia-cloud  (NGS)  ☁
                ▲
                │  serves sensors.chip_temp
   ┌────────────┴─────────────┐
   │  cmd/bridge  (Go)        │   ← TWO connections: cloud + local
   │  the NATS microservice   │
   └────────────┬─────────────┘
                │  nc.request("ionode-01.hal.chip_temp")
                ▼
        🖥  localhost:4222  (edge)  🖥
                ▲
                │  answers ionode-01.hal.chip_temp  →  "67.0"
   ┌────────────┴───────────────┐
   │  ESP32  (or cmd/mock-esp32)│
   │  on-chip temperature       │
   └────────────────────────────┘
```

The agent never knows the sensor lives on a different NATS domain. It just
calls a subject. **That separation is the whole point** — your existing edge
infrastructure becomes an agent capability without the agent embedding any of
it.

## What's in here

| Path              | What it is                                                                    |
| ----------------- | ----------------------------------------------------------------------------- |
| `agent/`          | The tool-calling agent (TypeScript, uses the published SDK from npm).         |
| `cmd/bridge/`     | The Go microservice — serves `sensors.chip_temp` on the cloud, reads the ESP32 on localhost. |
| `cmd/mock-esp32/` | A stand-in sensor so the whole thing runs with **no hardware**.               |

## Prerequisites

- [Ollama](https://ollama.com) with a tool-capable model: `ollama pull llama3.1:8b`
- Node 20+ (the agent) and Go 1.21+ (the bridge / mock)
- The [`nats` CLI](https://github.com/nats-io/natscli) to drive and inspect
- An NGS account and a `nats` context for it. This repo assumes a context
  named **`synadia-cloud`**, but any context pointing at your account works —
  set `NATS_CONTEXT` to its name.
- _(optional)_ a real ESP32 publishing its chip temperature on
  `ionode-01.hal.chip_temp` on your local NATS server

## Run it (with the mock sensor)

Four small processes. Use four terminals.

```sh
# 1 — local NATS server for the "edge" domain (where the ESP32 / mock lives)
nats-server

# 2 — the sensor: mock ESP32, heated to 67°C
go run ./cmd/mock-esp32                 # MOCK_TEMP=67 to start hot,
                                        # MOCK_RISE_C_PER_S=2 to ramp live

# 3 — the bridge: cloud endpoint ←→ local ESP32
NATS_CONTEXT=synadia-cloud go run ./cmd/bridge

# 4 — the agent (first time: install deps)
cd agent && npm install
NATS_CONTEXT=synadia-cloud npm start
```

Now drive the agent over the cloud — the limit lives in the **prompt**, so you
can change it on the fly:

```sh
nats --context synadia-cloud req agents.prompt.tools.$USER.main \
  "The safe limit for this chip is 60°C. Is the ESP32 chip temperature within safe limits right now? Answer in one sentence." \
  --replies=0 --reply-timeout=45s --timeout=90s
```

You'll see the agent stream back a reasoned verdict:

```
{"type":"status","data":"ack"}
The ESP32 chip temperature (67.0°C) is not within the safe limit of 60°C.
(empty terminator)
```

And while everything's up, `nats --context synadia-cloud micro ls` shows the
agent and the bridge registered side by side on the cloud:

```
│ Name          │ Description                                            │
│ agents        │ LLM agent with a read_chip_temp tool …                 │
│ sensor-bridge │ Bridges a cloud agent to an ESP32 chip-temp sensor …   │
```

### With a real ESP32

Skip step 2. Power up the ESP32 so it answers `ionode-01.hal.chip_temp` on
your local NATS server, then heat the chip (a fingertip is often enough) and
watch the agent's verdict flip. Everything else is identical.

## Configuration

| Component | Variable            | Default                  | Meaning                                             |
| --------- | ------------------- | ------------------------ | --------------------------------------------------- |
| agent     | `NATS_CONTEXT`      | `synadia-cloud`          | cloud context to connect with                       |
| agent     | `NATS_URL`          | —                        | raw cloud URL (overrides `NATS_CONTEXT`)            |
| agent     | `OLLAMA_MODEL`      | `llama3.1:8b`            | any tool-capable Ollama model                       |
| agent     | `OLLAMA_URL`        | `http://localhost:11434` | where Ollama listens                                |
| bridge    | `NATS_CONTEXT`      | `synadia-cloud`          | cloud context (or use `NATS_URL` + `NATS_CREDS`)   |
| bridge    | `NATS_LOCAL_URL`    | `nats://127.0.0.1:4222`  | the local server the ESP32 is on                    |
| mock      | `NATS_LOCAL_URL`    | `nats://127.0.0.1:4222`  | the local server to answer on                       |
| mock      | `MOCK_TEMP`         | `45.0`                   | base temperature in °C                              |
| mock      | `MOCK_RISE_C_PER_S` | `0`                      | °C added per second — ramp the chip past the limit  |

## Notes

- **The ESP32's internal temperature sensor reads high and is noisy** — often
  ~50 °C at idle. Pick a threshold to match (this demo uses 60 °C). Because the
  threshold is in your prompt, you can tune it live without touching code.
- **The agent and the bridge share one NGS account**, so `sensors.chip_temp`
  is reachable from both. They're two separate connections to the same cloud.
- **`synadia-cloud` is just a context name.** Use whatever context points at
  your account (e.g. `ngs-premium`) by setting `NATS_CONTEXT` on both the agent
  and the bridge.
- The agent is a trimmed-down sibling of the upstream
  [`03-tools.ts`](https://github.com/synadia-ai/synadia-agents/blob/main/agent-sdk/typescript/examples/03-tools.ts)
  example — here the faked in-process sensor is replaced by a real microservice
  on a different NATS domain.

## License

Apache-2.0
