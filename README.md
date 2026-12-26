<div align="center">

# 🔫 AI Revolver

**A smart proxy service designed specifically for free LLM providers.**

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go)](https://golang.org/)
[![Build Status](https://img.shields.io/github/actions/workflow/status/naranor/ai-revolver/build.yml)](https://github.com/naranor/ai-revolver/actions)
[![Docker](https://img.shields.io/badge/Docker-Ready-2496ED?logo=docker)](https://www.docker.com/)

*While it was created specifically for the OpenClaw agent, it can be seamlessly used with any other AI agents.*

<br>

[![Architecture diagram of naranor/ai-revolver](https://gitdiagram.com/naranor/ai-revolver/diagram.png)](https://gitdiagram.com/naranor/ai-revolver?utm_source=readme&utm_medium=picture)

</div>

```mermaid
%%{init: {"theme":"base","themeVariables":{"darkMode":true,"background":"#0a0b0c","primaryColor":"#141619","primaryTextColor":"#e1e4e8","primaryBorderColor":"#c6962d","lineColor":"#c6962d","textColor":"#e1e4e8","mainBkg":"#141619","nodeBorder":"#c6962d","clusterBkg":"#141619","clusterBorder":"#c6962d","titleColor":"#e1e4e8","edgeLabelBackground":"#141619","nodeTextColor":"#e1e4e8","tertiaryColor":"#1c1f23"}}}%%
flowchart TD

subgraph group_gateway["API Gateway"]
  node_api["HTTP API<br/>[main.go]"]
  node_mcp["MCP Endpoint<br/>[streamable.go]"]
end

subgraph group_routing["Model Routing"]
  node_proxy["Request Proxy<br/>[proxy.go]"]
  node_selection["Model Selection<br/>[selector.go]"]
  node_health["Model Health<br/>[failures.go]"]
  node_warmup["Model Warmup<br/>[warmup.go]"]
  node_capabilities["Provider Capabilities"]
end

subgraph group_operations["Operations"]
  node_config["Configuration<br/>[config.go]"]
  node_loadout["MCP Loadout Tools<br/>[mcp_loadout.go]"]
  node_tools["MCP Operations Tools<br/>[mcp_tools.go]"]
  node_logger["Async Logging<br/>[logger.go]"]
  node_logbuffer["Log Ring Buffer<br/>[ring_buffer.go]"]
end

subgraph group_dashboard["Web Dashboard"]
  node_app["Dashboard App<br/>[App.js]"]
  node_configui["Configuration UI<br/>[Config.js]"]
  node_statsui["Analytics UI<br/>[Stats.js]"]
  node_testui["Model Test UI<br/>[Test.js]"]
end

subgraph group_persistence["State and Analytics"]
  node_database[("SQLite Statistics<br/>[db.go]")]
end

node_agent(("AI Agent"))
node_upstream{{"LLM Providers"}}
node_operator(("Operator"))

node_agent -->|"sends requests"| node_api
node_api -->|"forwards completions"| node_proxy
node_agent -->|"calls tools"| node_mcp
node_proxy -.->|"selects candidates"| node_selection
node_proxy -.->|"tracks failures"| node_health
node_proxy -->|"forwards requests"| node_upstream
node_upstream -->|"returns responses"| node_proxy
node_warmup -.->|"probes models"| node_proxy
node_proxy -.->|"checks support"| node_capabilities
node_operator -->|"uses dashboard"| node_app
node_app -->|"routes to"| node_configui
node_app -->|"routes to"| node_statsui
node_app -->|"routes to"| node_testui
node_configui -->|"reads and updates"| node_api
node_statsui -->|"fetches analytics"| node_api
node_testui -.->|"probes models"| node_api
node_api -->|"queries statistics"| node_database
node_api -.->|"serves MCP endpoint"| node_mcp
node_mcp -.->|"dispatches tools"| node_loadout
node_mcp -.->|"dispatches tools"| node_tools
node_loadout -->|"reads configuration"| node_config
node_mcp -->|"reads logs"| node_logbuffer
node_mcp -.->|"reads statistics"| node_database
node_proxy -.->|"records usage"| node_database
node_logger -.->|"buffers entries"| node_logbuffer

classDef toneGold fill:#1c1f23,stroke:#c6962d,stroke-width:2px,color:#e1e4e8
classDef toneGoldRaised fill:#2a2418,stroke:#e5af41,stroke-width:2px,color:#e1e4e8
classDef tonePhosphor fill:#143028,stroke:#4ecb71,stroke-width:2px,color:#e1e4e8
classDef toneSurface fill:#141619,stroke:#7a828e,stroke-width:2px,color:#e1e4e8
classDef toneGunmetal fill:#0a0b0c,stroke:#c6962d,stroke-width:2px,color:#e1e4e8
class node_api,node_mcp toneGold
class node_proxy,node_selection,node_health,node_warmup,node_capabilities toneGoldRaised
class node_config,node_loadout,node_tools,node_logger,node_logbuffer tonePhosphor
class node_app,node_configui,node_statsui,node_testui toneSurface
class node_database,node_agent,node_upstream,node_operator toneGunmetal
style group_gateway fill:#141619,stroke:#c6962d,color:#e1e4e8
style group_routing fill:#1c1f23,stroke:#e5af41,color:#e1e4e8
style group_operations fill:#141619,stroke:#4ecb71,color:#e1e4e8
style group_dashboard fill:#1c1f23,stroke:#7a828e,color:#e1e4e8
style group_persistence fill:#141619,stroke:#c6962d,color:#e1e4e8
```

---

## ✨ The Killer Feature: Transparent Rate-Limit Failover

When a provider hits its rate limit, the proxy instantly and invisibly switches your agent to the next available provider. By pooling together multiple providers with free models, **AI Revolver creates the effect of a single, unlimited LLM for your workflows.**

## 🚀 Features

- ⚡ **Resilient Failover:** Automatic retry on backup providers when an attempt times out or fails (per-candidate timeout defaults to **300s**, up to **5** attempts).
- 🤖 **Multiple Providers:** Support for OpenRouter, Groq, OpenAI, Ollama, and more.
- 🧠 **Auto Mode:** Automatic model selection based on priority and availability.
- 🛡️ **Context-Aware:** Upstream requests are cancelled immediately when a client disconnects.
- 🔌 **Streamable HTTP (MCP):** Full support for MCP clients via the `/mcp` endpoint.
- 📊 **Built-in Analytics:** Statistics storage in SQLite with a sleek Web UI for monitoring.
- 🚀 **High Performance:** Async logging (zerolog) and DB writes with a worker pool.

## 📸 Web UI

Built-in React dashboard for monitoring, configuration, and live testing.

### Performance

Real-time telemetry: request counts, success rate, latency, and per-model health.

![Performance dashboard — global telemetry and model stats](docs/main-screen.png)

### Loadout

Manage providers, API keys, model payloads, priorities, and rate limits.

![Loadout — provider and model configuration](docs/setup-screen.png)

### Ballistics

Interactive chat playground with tool-use support and model probing.

![Ballistics — live model testing](docs/test-screen.png)

## 🛠️ Tech Stack

| Category | Technology | Description |
| :--- | :--- | :--- |
| **Backend** | Go 1.24+ | Core proxy logic and API |
| **Frontend** | React 18 | Web UI for configuration and monitoring |
| **Database** | SQLite | Fast, local storage for statistics |
| **Deployment**| Docker | Multi-stage build with Nginx and Supervisor |

## 🚦 Quick Start

### Option 1: Docker (Recommended)
The fastest way to get started.

```bash
# Clone the repository
git clone https://github.com/naranor/ai-revolver.git
cd ai-revolver

# Start the service
docker-compose up -d
```
The Web UI will be available at `http://localhost:8080`, and the API at `http://localhost:8080/api/v1`.

### Option 2: Manual Build
Prerequisites: Go 1.24+, Node.js 18+

```bash
# Build the project
./build.sh --no-test

# Run the proxy
cd build
./ai-revolver -port 8081 -latency-threshold 10000
```

## ⚙️ Configuration & Usage

The configuration is stored in `data/config.json`. You can edit it manually or via the Web UI.

<details>
<summary><strong>📝 Example Configuration (config.json)</strong></summary>

```json
{
  "providers": [
    {
      "name": "openai",
      "api_key": "your-api-key",
      "base_url": "https://api.openai.com/v1",
      "enabled": true,
      "models": [
        {
          "name": "gpt-4o-mini",
          "max_tokens": 256000,
          "thinking": false,
          "reasoning": true,
          "tools": true
        }
      ],
      "rate_limit": 30,
      "priority": 1
    }
  ],
  "auto_mode": {
    "enabled": true,
    "fallback_strategy": "round-robin"
  },
  "max_retries": 5,
  "connect_timeout_seconds": 5,
  "response_timeout_seconds": 300,
  "warmup_enabled": true,
  "warmup_interval": 180,
  "warmup_debounce": 60
}
```
</details>

<details>
<summary><strong>🔀 Model Selection Algorithm</strong></summary>

1. **Tiered selection** — candidates are ordered: **Active** → **Degraded** (high EWMA latency) → **BlockedTemp** (sorted by latency within each tier).
2. **Round-robin within tiers** — model[0] from all providers, then model[1], etc.
3. **Last successful model priority** — within the Active tier, the last successful model is tried first.
4. **Health checks** — model status is updated per provider:model pair:
   - EWMA latency > threshold (default **10000 ms**) → **Degraded** (lower priority, not blocked).
   - 5xx / network timeout → **BlockedTemp** after **1** failure (exponential backoff).
   - 429 / 400 / other errors → **BlockedTemp** for **5 minutes**.
   - 401 / 404 → **BlockedFatal** (permanently skipped).
5. **Rate limit check** — provider is skipped when `current_usage >= rate_limit`.
6. **Failover limit** — up to `max_retries` attempts per request (default **5**).
7. **Fallback** — if all models are blocked, selects the blocked model with the lowest EWMA latency.
</details>

<details>
<summary><strong>💻 CLI Options</strong></summary>

| Option | Default | Description |
|--------|---------|-------------|
| `-port` | 8081 | Port to listen on |
| `-latency-threshold` | 10000 | Latency threshold in ms to mark model as degraded (0 = disable) |
| `-block-duration` | 5 | Failure-tracker cleanup window in minutes (0 = disable cleanup) |
| `-max-idle-conns` | 100 | Maximum idle connections in pool |
| `-max-idle-conns-per-host` | 20 | Maximum idle connections per host (prevents blocking) |
| `-idle-conn-timeout` | 90s | Idle connection timeout |
| `-stream-buffer-size` | 2MB | Buffer size for streaming responses |
| `-config` | data/config.json | Path to config file |
| `-stats` | data/stats.db | Path to stats database |
| `-debug` | false | Enable debug logging |
| `-trace` | false | Enable trace logging for all payloads and responses |
</details>

## 🔌 API Endpoints

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/api/v1/chat/completions` | POST | Proxy request to model |
| `/mcp` | POST | **Streamable HTTP (MCP)** endpoint |
| `/api/v1/test` | POST | Test model (probe) |
| `/api/v1/stats` | GET | Request statistics |
| `/api/v1/config` | GET/PUT | Configuration management |
| `/health` | GET | Health check |

<details>
<summary><strong>🤖 MCP Integration Example</strong></summary>

```bash
# MCP exposes config/stats/ops tools; LLM traffic uses /api/v1/chat/completions
curl -X POST http://localhost:8081/mcp \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": 1,
    "method": "tools/call",
    "params": {
      "name": "read_stats",
      "arguments": {}
    }
  }'
```
</details>

## 🤝 Contributing

Contributions are what make the open source community such an amazing place to learn, inspire, and create. Any contributions you make are **greatly appreciated**.

Please check out our [Contributing Guidelines](CONTRIBUTING.md) for more details.

## 📜 License

Distributed under the MIT License. See [`LICENSE`](LICENSE) for more information.
