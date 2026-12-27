# BionicForge Engine (`bionicforge/engine`)

Native ARM64 Bionic Go runtime (`libbionicforge.so` / `bionicforge` CLI) that powers the BionicForge coding & browser-orchestration harness.

## Packages

- `cmd/bionicforge`: CLI entry point (`serve`, `ask`, `version`).
- `internal/config`: App metadata (`AppName`, `AppVersion`, `VersionCode`, `PackageID`), persistent JSON config, and Ed25519 SSH key generation/loading.
- `internal/memory`: Session JSON store and hybrid RAG knowledge store (BM25 + Cyrillic/Latin char-trigram + optional `/v1/embeddings` cosine similarity).
- `internal/router`: Live probe & auto-routing between PC LAN (`192.168.0.50:8080/v1`), on-device EdgeBridge AI (`127.0.0.1:8080/v1`), optional Cloud OpenAI API, and TubePilot/Titanium MCP servers; SSE streaming + `<think>` separation.
- `internal/tools`: 31 bounded tools including `repo_map`, `find_files`, `grep_search`, `read_file`, `edit_file`, `write_file`, `run_shell`, `pc_ssh`, `pc_sync`, `bg_start`, `bg_logs`, `bg_kill`, `schedule_task`, `git_tool`, `web_search`, `web_fetch`, `read_skill`, `browser_mcp` (builtin + `custom_mcp`), `memory_search`, `memory_save`, `download_file`, `extract_archive`, `inspect_image`, `android_init_project`, `android_build_apk`, `android_install_apk`, `android_shizuku`, `ask_user`, `plan_steps`, `delegate_task`, plus live `StdinPipe` prompt detection and adaptive context caps (`64K–128K`).
- `internal/agent`: Compact system prompt (auto-loads workspace `AGENTS.md` + skills list), 72% auto-compaction, Loop Guard, deterministic Watchdog + LLM Supervisor thread (`supervisor.go`), parallel `delegate_task` execution, and destructive command confirmation pause.
- `internal/server`: HTTP API + SSE streaming server (`/api/chat/stream`, `/api/prompt/respond`, `/api/shizuku/status`, `/api/shizuku/request`, `/api/apk/install`, `/api/status`, `/api/config`, `/api/ssh/keygen`, `/api/sessions/*`, `/api/knowledge`, `/api/about`, `/api/docs`, `/api/diag/*`, `/health`).
- `internal/diag`: thread-safe ring buffer logger (Go/Agent/Tools/WebView/Kotlin), live UI state tracker, and on-demand/cached `PixelCopy` PNG screen snapshot store.
- `internal/web`: Embedded modern HTML/CSS/JS UI using native `<dialog>` modals and horizontal scroll-snap navigation drawer.

## Build & Test on ARM64 Android

```bash
cd /storage/emulated/0/AntigravityWorkspace/bionicforge/engine
GOOS=android GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1 CC=aarch64-linux-android-clang go test -mod=vendor ./...
bash build_android.sh
```
