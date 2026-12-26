# BionicForge Engine (`bionicforge/engine`)

Native ARM64 Bionic Go runtime (`libbionicforge.so` / `bionicforge` CLI) that powers the BionicForge coding & browser-orchestration harness.

## Packages

- `cmd/bionicforge`: CLI entry point (`serve`, `ask`, `version`).
- `internal/config`: App metadata (`AppName`, `AppVersion`, `VersionCode`, `PackageID`), persistent JSON config, and Ed25519 SSH key generation/loading.
- `internal/memory`: Session JSON store and hybrid RAG knowledge store (BM25 + Cyrillic/Latin char-trigram + optional `/v1/embeddings` cosine similarity).
- `internal/router`: Live probe & auto-routing between PC LAN (`192.168.0.50:8080/v1`), on-device EdgeBridge AI (`127.0.0.1:8080/v1`), optional Cloud OpenAI API, and TubePilot/Titanium MCP servers; SSE streaming + `<think>` separation.
- `internal/tools`: 17 bounded tools (`list_dir`, `grep_search`, `read_file`, `edit_file`, `write_file`, `run_shell`, `pc_ssh`, `browser_mcp`, `memory_search`, `memory_save`, `web_fetch`, `download_file`, `extract_archive`, `inspect_image`, `android_init_project`, `android_build_apk`, `ask_user`) plus live `StdinPipe` prompt detection (`Yes (y)` / `Yes ко всем` / `No (n)`).
- `internal/agent`: Compact system prompt, 72% auto-compaction, Loop Guard (breaks identical repeated tool calls & oscillation), and destructive command confirmation pause.
- `internal/server`: HTTP API + SSE streaming server (`/api/chat/stream`, `/api/prompt/respond`, `/api/status`, `/api/config`, `/api/ssh/keygen`, `/api/sessions/*`, `/api/knowledge`, `/api/about`, `/api/docs`, `/api/diag/logs`, `/api/diag/snapshot`, `/api/diag/screen.png`, `/health`).
- `internal/diag`: thread-safe ring buffer logger (Go/Agent/Tools/WebView/Kotlin), live UI state tracker, and on-demand/cached `PixelCopy` PNG screen snapshot store.
- `internal/web`: Embedded modern HTML/CSS/JS UI using native `<dialog>` modals and horizontal scroll-snap navigation drawer.

## Build & Test on ARM64 Android

```bash
cd /storage/emulated/0/AntigravityWorkspace/bionicforge/engine
GOOS=android GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1 CC=aarch64-linux-android-clang go test -mod=vendor ./...
bash build_android.sh
```
