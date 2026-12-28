<div align="center">

# BionicForge

**Native ARM64 Bionic Coding Agent, Local LLM Orchestrator & Offline Android APK Builder**

[![GitHub Release](https://img.shields.io/github/v/release/LeonidYasin/bionicforge?style=flat-square&color=1d5bd6)](https://github.com/LeonidYasin/bionicforge/releases/latest)
[![License: MIT](https://img.shields.io/github/license/LeonidYasin/bionicforge?style=flat-square)](LICENSE)
[![Platform: Android 8.0+ ARM64](https://img.shields.io/badge/Android-8.0%2B%20(arm64--v8a)-3DDC84?style=flat-square&logo=android&logoColor=white)](https://github.com/LeonidYasin/bionicforge/releases)
[![Go 1.26 + Kotlin](https://img.shields.io/badge/Engine-Go%201.26%20%2B%20Kotlin-00ADD8?style=flat-square&logo=go&logoColor=white)](engine/README.md)
[![CI](https://img.shields.io/github/actions/workflow/status/LeonidYasin/bionicforge/ci.yml?style=flat-square&label=CI)](https://github.com/LeonidYasin/bionicforge/actions/workflows/ci.yml)

[🌐 Website & Docs](https://leonidyasin.github.io/bionicforge/) · [📦 Download APK](https://github.com/LeonidYasin/bionicforge/releases/latest) · [🇷🇺 Русская документация](README.ru.md) · [⚙ Engine Internals](engine/README.md)

</div>

---

**BionicForge** (`com.bionicforge.agent`) is an open-source, self-hosted **AI coding & device automation harness** compiled natively as a Go shared library (`libbionicforge.so`, `arm64-v8a`) inside a lightweight Android WebView + Foreground Service app. Designed specifically for **small-to-medium local quantized models** (`Inkling-2-Mini`, `Qwen 3 / 3.5 / 4`, `Gemma 4`, `llama.cpp`, `PolyStrata`, `Ollama`, or OpenAI-compatible Cloud APIs), it eliminates prompt bloat, stops repetition loops, executes tools safely across **Phone + LAN PC (SSH/SFTP)**, and even compiles & signs Android APKs directly on your phone without Termux or a desktop IDE.

<p align="center">
  <img src="screenshots/main-ui.png" alt="BionicForge ARM64 Android Harness Dark UI" width="320">
</p>

## Why BionicForge?

Most mobile AI clients only stream text chat. Developer agent harnesses usually rely on desktop Node/Python runtimes, massive 15K-token system prompts that choke quantized local models, and no OS/PC bridge.

| Capability | Typical Chat App | BionicForge (`v1.2.15`) |
|---|---|---|
| **Runtime Architecture** | Cloud web wrapper | Native ARM64 Go core (`libbionicforge.so`) + Kotlin Foreground Service |
| **Token Efficiency** | Bloated multi-KB tool prompts | `<600`-token prompt, `150`-line / `10 KB` bounded reads, `72%` auto-compaction |
| **Reliability Guards** | Model loops endlessly | **Dual-Thread Control**: deterministic **Watchdog** + **LLM Supervisor** + **Repetition Breaker** |
| **Phone ↔ PC Execution** | Local-only or manual copy | Built-in **Ed25519 SSH** (`pc_ssh`), **SFTP SHA-256 sync** (`pc_sync`), **detached background tasks** (`bg_start`/`bg_logs`) |
| **Android On-Device Builds** | Impossible without Termux | Bundled **Offline Phone SDK** (`aapt`, `ecj.jar`, `d8.jar`, `apksigner.jar`, `android-35`) via `dalvikvm64` |
| **OS Automation & Install** | No APK install or ADB | **Shizuku (`uid=2000`)** (`pm install`, `logcat`, `am start`) + one-tap `FileProvider` APK installer button |
| **Stop / Crash Persistence** | Drops streamed text on abort | Flushes user prompts, partial streams, tool steps, and `turnToken` state immediately to disk |

## Architecture

```mermaid
flowchart LR
    UI["WebView Chat UI\n(HTML5 / Dialog / Popover)"] <-->|"HTTP + SSE\n127.0.0.1:8790"| Core["Go Bionic Engine\n(libbionicforge.so)"]
    Core -->|"Auto-Route LAN\n128K + Vision"| PC["PC LLM Server\nllama.cpp / PolyStrata :8080"]
    Core -->|"Fallback On-Device"| Phone["EdgeBridge AI\n127.0.0.1:8080"]
    Core -->|"Optional Escalation"| Cloud["OpenAI-Compatible Cloud API"]
    Core <-->|"Ed25519 SSH & SFTP"| PCHost["Remote Windows/Linux PC\n(Gradle, TTS, Video, Builds)"]
    Core <-->|"Loopback HTTP Bridge"| Shizuku["Shizuku UserService (uid=2000)\n+ FileProvider APK Installer"]
    Core <-->|"JSON-RPC MCP"| MCP["TubePilot (:8778) / Titanium (:8775)\n+ Custom MCP Servers"]
```

## Key Features

- **Smart Hybrid Model Auto-Routing (`PC ↔ Phone ↔ Cloud`)**: Routes coding and heavy `128K` context tasks to your LAN PC (`192.168.0.50:8080/v1`), auto-upgrades to Vision models when images are attached, and falls back to on-device `EdgeBridge AI` (`127.0.0.1:8080/v1`) when away from home.
- **Dual-Thread Execution & Supervision**:
  - **Watchdog:** Blocks wasteful `sleep` / `Start-Sleep` loops and validates JSON arguments before execution.
  - **LLM Supervisor (`[Supervisor Thread]`):** Reviews recent trajectory on anomalies or every 5 steps to course-correct stuck workflows (configurable model & toggle in Settings).
  - **Parallel Subagents (`delegate_task`):** Runs independent research/audit subagents concurrently.
  - **Human-Readable Timeline:** Every tool step displays an understandable natural-language explanation (`why` + semantic translator) and archives older steps cleanly.
- **31 Built-in Coding, Repo & Automation Tools**: `repo_map`, `find_files`, `grep_search`, `read_file`, `edit_file`, `write_file`, `run_shell`, `pc_ssh`, `pc_sync`, `bg_start`/`bg_logs`/`bg_kill`, `schedule_task`, `git_tool`, `web_search`, `web_fetch`, `read_skill` (auto-reads workspace `AGENTS.md` & `SKILL.md`), `browser_mcp`, `memory_search`/`memory_save` (BM25 + Cyrillic/Latin trigrams + `/v1/embeddings`), `download_file`, `extract_archive`, `inspect_image`, `android_init_project`, `android_build_apk`, `android_install_apk`, `android_shizuku`, `ask_user`, `plan_steps`, `delegate_task`.
- **Crash & Stop-Safe Sessions**: Persists user messages immediately, preserves partial reasoning/content on SSE cancellation, and isolates active turns with `turnToken` when starting a new chat or switching sessions.

## Quick Start

1. Download **`bionicforge-v1.2.15-debug.apk`** from [**Releases**](https://github.com/LeonidYasin/bionicforge/releases/latest) and install it on an ARM64 Android 8.0+ phone.
2. Open **Nodes → Routing & SSH Settings**:
   - Point **PC Base URL** to your LAN LLM server (e.g., `http://192.168.0.50:8080/v1`), or **Phone Base URL** to `EdgeBridge AI` (`http://127.0.0.1:8080/v1`).
   - Optionally generate/copy your **Ed25519 SSH public key** to your PC's `authorized_keys` for remote builds.
   - Optionally grant **Shizuku (`uid=2000`)** for silent APK installs and ADB inspection (without Shizuku, the inline `📦 Install APK` button opens the Android system installer via `FileProvider`).

## Build from Source

### On-Device ARM64 Android (Termux / AGY)

```bash
# 1. Test and build native ARM64 Bionic Go core (libbionicforge.so)
cd engine
GOOS=android GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1 CC=aarch64-linux-android-clang \
  go test -mod=vendor -count=1 ./...
bash build_android.sh

# 2. Run JVM unit tests & assemble APK
cd ..
./gradlew testDebugUnitTest assembleDebug \
  -Dkotlin.compiler.execution.strategy=in-process \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

### Standard Linux / Desktop CI

```bash
cd engine && go test -mod=vendor -count=1 ./...
cd .. && ./gradlew testDebugUnitTest
```

> Note: Full APK packaging requires placing `android.jar`, `ecj.jar`, `d8.jar`, `apksigner.jar` in `app/src/main/assets/sdk/` and building `app/src/main/jniLibs/arm64-v8a/libbionicforge.so` with the Android NDK.

## License

MIT License — see [LICENSE](LICENSE). Built by [@LeonidYasin](https://github.com/LeonidYasin).
