# PolyStrata PC Server Checklist for BionicForge (Inkling-2-Mini)

This checklist covers PC-side configuration (`D:\ai\pc_llm_router.py` and `D:\ai\PolyStrata\terminal\strata-inkling-iq3_s.json`) paired with BionicForge v1.2.14+.

## 1. KV Prefix Cache & Warm Start
- **Keep `msgs[0]` (`system` prompt) byte-for-byte stable:** BionicForge v1.2.14 injects RAG knowledge (`Контекст из памяти:`) into the active `user` message instead of `msgs[0]`, and keeps tool schemas deterministic so PolyStrata reuses the cached conversation prefix instead of re-prefilling 70K–90K tokens.
- **Warm start (`strata-inkling-iq3_s.json`):** set `"warm_start": true` if you want PolyStrata to pre-read the exact BionicForge system prompt at boot. Make sure any `extra_system_prompt` / `.bionicforge/prompt.md` changes match what was warmed.
- **Park multiple conversations in RAM/SSD:** launch `strata-poly.exe` with:
  ```text
  --conversation-cache-mib 2048 --conversation-cache-disk-dir D:\ai\PolyStrata-data\conv_cache
  ```
  so `inspect_image` or subagent turns park the main agent conversation instead of evicting its KV cache.

## 2. Fast GPU Vision (RTX 3060 12 GB)
- In `D:\ai\pc_llm_router.py` (`MODELS["inkling-2-mini-iq3_s"]`) and `D:\ai\PolyStrata\terminal\strata-inkling-iq3_s.json`, keep:
  - `"vision": "gpu"` (and `"gpu": true`, `"elastic": false`, `"max_tokens": 1024`)
  - `--vram-reserve-mib 1000`
- Keeping `"elastic": false` avoids unloading `strata-vision.exe` every 120s and eliminates the ~54s expert-cache shrink cycle.

## 3. LAN Binding & API Key
- Expose the router on LAN (`0.0.0.0:8080`) or run PolyStrata directly with:
  ```bat
  START-HERE.bat --setup --host 0.0.0.0 --api-key <secret>
  ```
- Enter the same key in BionicForge **Settings → Nodes → PC Key**.
- Ensure Windows Defender Firewall has no `Block` rule on `C:\Python313\python.exe` and allows TCP `8080` on your LAN profile.

## 4. Monitoring & Benchmarks
- **Router request telemetry:** `http://<PC>:8080/v1/diag/requests` shows recent `reasoning_effort`, `prompt_tokens`, `cached_tokens` (KV reuse), `completion_tokens`, `elapsed_ms`, and `cache_hit`.
- **PolyStrata Monitor / Requests:** `http://127.0.0.1:8081/` on PC shows raw requests and catches malformed tool JSON before watchdog retries.
- **Agent benchmark:** run `D:\ai\PolyStrata\tools\BENCH.bat` on PC for agent-style prefill/decode throughput checks.
