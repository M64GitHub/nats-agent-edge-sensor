// agent.ts — a tool-calling LLM agent whose tool reaches a chip-temp sensor
// across two NATS systems.
//
// The agent connects to a CLOUD NATS (NGS / "synadia-cloud"). When the model
// needs the chip temperature it calls the `read_chip_temp` tool, which makes a
// single NATS request on the cloud to `sensors.chip_temp`. A separate Go
// microservice ("sensor-bridge") answers there — and to do so it reaches down
// to a LOCAL NATS (127.0.0.1) where an ESP32 publishes its reading.
//
//   agent (cloud) ──tool──▶ sensors.chip_temp ──▶ bridge ──▶ ESP32 (localhost)
//
// The agent has no idea the sensor lives on a different NATS domain; it just
// calls a subject. That separation is the whole point.
//
// Prereqs:
//   - Ollama with a tool-capable model:  ollama pull llama3.1:8b
//   - The sensor-bridge microservice running (see ../README.md)
//   - A cloud NATS context (default "synadia-cloud"); override with
//     NATS_CONTEXT, or set NATS_URL directly.

import { connect as natsConnect, type NatsConnection } from "@nats-io/transport-node";
import { loadContextOptions, parseNatsUrl } from "@synadia-ai/agents";
import { AgentService } from "@synadia-ai/agent-service";

const MODEL = process.env["OLLAMA_MODEL"] ?? "llama3.1:8b";
const OLLAMA_URL = process.env["OLLAMA_URL"] ?? "http://localhost:11434";

// Cloud subject the sensor-bridge serves. The tool calls this; the bridge
// turns it into a localhost read of the ESP32.
const SENSOR_SUBJECT = "sensors.chip_temp";

// ---------------------------------------------------------------------------
// The tool — a single no-argument function the model can call. Its whole body
// is one NATS request on the cloud; the bridge does everything beyond that.
// ---------------------------------------------------------------------------
const TOOLS = [
  {
    type: "function",
    function: {
      name: "read_chip_temp",
      description: "Read the current ESP32 chip temperature, in degrees Celsius.",
      parameters: { type: "object", properties: {} },
    },
  },
];

async function runTool(nc: NatsConnection, name: string): Promise<string> {
  if (name !== "read_chip_temp") return `error: unknown tool '${name}'`;
  const reply = await nc.request(SENSOR_SUBJECT, "", { timeout: 5000 });
  return `chip temperature is ${reply.string()}°C`;
}

// ---------------------------------------------------------------------------
// Ollama `/api/chat` helpers (two round-trips: tool decision, then answer).
// ---------------------------------------------------------------------------
interface ChatMessage {
  role: string;
  content: string;
  tool_calls?: { function: { name: string } }[];
}

// Non-streamed turn — used for the tool-decision round, for a clean
// `tool_calls` array.
async function chat(messages: ChatMessage[]): Promise<ChatMessage> {
  const res = await fetch(`${OLLAMA_URL}/api/chat`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ model: MODEL, messages, tools: TOOLS, stream: false }),
  });
  if (!res.ok) throw new Error(`Ollama chat failed: ${res.status} ${res.statusText}`);
  return ((await res.json()) as { message: ChatMessage }).message;
}

// Final turn — stream the model's answer token by token.
async function* chatStream(messages: ChatMessage[]): AsyncGenerator<string> {
  const res = await fetch(`${OLLAMA_URL}/api/chat`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ model: MODEL, messages, stream: true }),
  });
  if (!res.ok || res.body === null) {
    throw new Error(`Ollama chat failed: ${res.status} ${res.statusText}`);
  }
  const decoder = new TextDecoder();
  let buffer = "";
  for await (const bytes of res.body) {
    buffer += decoder.decode(bytes as Uint8Array, { stream: true });
    const lines = buffer.split("\n");
    buffer = lines.pop() ?? "";
    for (const line of lines) {
      if (line.trim() === "") continue;
      try {
        const token =
          (JSON.parse(line) as { message?: { content?: string } }).message?.content ?? "";
        if (token) yield token;
      } catch {
        /* skip the rare non-JSON line */
      }
    }
  }
}

async function main(): Promise<void> {
  // Connect to the CLOUD. NATS_URL wins; otherwise load a `nats` context
  // (default "synadia-cloud", override with NATS_CONTEXT).
  const opts = process.env["NATS_URL"]
    ? parseNatsUrl(process.env["NATS_URL"])
    : await loadContextOptions(process.env["NATS_CONTEXT"] ?? "synadia-cloud");
  const nc = await natsConnect(opts);

  const service = new AgentService({
    nc,
    agent: "tools",
    owner: process.env["USER"] ?? "anon",
    name: "main",
    description: "LLM agent with a read_chip_temp tool bridged to an ESP32 over NATS",
  });

  service.onPrompt(async (envelope, response) => {
    const messages: ChatMessage[] = [{ role: "user", content: envelope.prompt }];

    // Round 1 — does the model want the tool? (non-streamed, clean tool_calls)
    const decision = await chat(messages);
    messages.push(decision);

    for (const call of decision.tool_calls ?? []) {
      const result = await runTool(nc, call.function.name);
      messages.push({ role: "tool", content: result });
    }

    // No tool needed → round 1 was already the answer.
    if (!decision.tool_calls?.length) {
      await response.send(decision.content);
      return;
    }

    // Round 2 — the model has the reading; stream its final answer.
    for await (const token of chatStream(messages)) {
      await response.send(token);
    }
  });

  await service.start();
  console.log(`agent listening on ${service.subject.prompt}`);
  console.log(`tool subject '${SENSOR_SUBJECT}', model '${MODEL}' at ${OLLAMA_URL}`);
  console.log("press Ctrl+C to stop");

  const shutdown = async (): Promise<void> => {
    console.log("\nshutting down…");
    await service.stop();
    await nc.close();
    process.exit(0);
  };
  process.on("SIGINT", () => void shutdown());
  process.on("SIGTERM", () => void shutdown());
}

void main().catch((err: unknown) => {
  console.error("agent failed:", err);
  process.exit(1);
});
