---
name: bionicforge-self-ops
description: >-
  Canonical self-upgrade, Phone-to-PC source synchronization, shared keystore signing,
  strict versionCode/versionName increment, and safe APK deployment runbook for BionicForge.
  ALWAYS read before modifying, building, signing, or updating BionicForge (com.bionicforge.agent).
---

# BionicForge Self-Upgrade & Phone ↔ PC Sync Runbook

Follow every step strictly so you NEVER overwrite a newer APK with an older version, NEVER break signing compatibility, and NEVER lose chat sessions.

## 1. Never Use Old Archives (`*.tar.gz`)

- Canonical local source repo on Phone: `/storage/emulated/0/AntigravityWorkspace/bionicforge`
- Canonical GitHub repo: `https://github.com/LeonidYasin/bionicforge`
- **NEVER unpack old `bionicforge-src.tar.gz` archives.**
- Sync PC workspace `C:\projects\bionicforge` from GitHub or Phone:
  1. Check commits on both sides (`git log -n 1 --oneline` via `run_shell` and `pc_ssh`).
  2. If PC lacks `C:\projects\bionicforge\.git`, clone `https://github.com/LeonidYasin/bionicforge` into `C:\projects\bionicforge`, OR update via `git pull --ff-only`.
  3. Push/sync any uncommitted local changes cleanly via `pc_sync` (`direction: "to_pc"`), and ensure gitignored runtime assets exist on PC once:
     - `app/src/main/assets/sdk/{android.jar,apksigner.jar,d8.jar,ecj.jar,sdk_version.txt}`
     - `app/src/main/jniLibs/arm64-v8a/{libaapt_bin.so,libzipalign_bin.so,libc++_shared.so,libpng16.so}`
     - `C:\projects\.keys\bionicforge-debug.keystore`

## 2. Mandatory Version Check & Increment (`NO DOWNGRADE`)

Before every APK build:
1. Check currently installed version on Phone:
   - Call `android_shizuku` with `dumpsys package com.bionicforge.agent | grep -E 'versionCode|versionName'` (or `curl -s http://127.0.0.1:8790/api/about`).
2. Read `app/build.gradle.kts` (`versionCode`, `versionName`) and `engine/internal/config/config.go` (`AppVersion`, `VersionCode`).
3. Compute `nextCode = max(installedVersionCode, repoVersionCode) + 1` and bump patch version `nextName = "1.2.<patch+1>"`.
4. Edit **both** files synchronously (`app/build.gradle.kts` and `engine/internal/config/config.go`), plus `README.md`, `README.ru.md`, `docs/index.html`.
   - Note: Never keep `versionCode` smaller than or equal to the installed APK, or Android blocks installation.

## 3. Shared Debug Keystore (Zero Signature Mismatch)

- **`app/build.gradle.kts` is already configured** to sign `debug` APKs using the shared keystore:
  - Phone: `/storage/emulated/0/AntigravityWorkspace/.secrets/bionicforge-debug.keystore`
  - PC: `C:\projects\.keys\bionicforge-debug.keystore`
- **NEVER sign `com.bionicforge.agent` with `$HOME/bionicforge/android_debug.pk8`** (that key belongs only to the Phone SDK for standalone user apps, NOT BionicForge itself!).
- **NEVER let Gradle generate a separate random keystore** when building on PC: verify `Test-Path C:\projects\.keys\bionicforge-debug.keystore` is `True` before `./gradlew assembleDebug`.
- If signing manually, pass `--ks C:\projects\.keys\bionicforge-debug.keystore --ks-key-alias androiddebugkey --ks-pass pass:android --key-pass pass:android`.

## 4. Mandatory Build & Test Sequence

1. **If `engine/` (`Go`, `web/`, `config`) was modified**, run tests and rebuild ARM64 `libbionicforge.so` FIRST:
   - On PC (PowerShell inside `C:\projects\bionicforge`):
     ```powershell
     $ndk = "$env:ANDROID_HOME\ndk\27.0.12077973\toolchains\llvm\prebuilt\windows-x86_64\bin"
     Set-Location C:\projects\bionicforge\engine
     go test -mod=vendor -count=1 ./...
     $env:GOOS="android"; $env:GOARCH="arm64"; $env:GOARM64="v8.0"; $env:CGO_ENABLED="1"
     $env:CC="$ndk\aarch64-linux-android26-clang.cmd"
     go build -mod=vendor -trimpath -ldflags="-s -w" -o ..\app\src\main\jniLibs\arm64-v8a\libbionicforge.so .\cmd\bionicforge
     ```
   - Do **not** invent `JAVA_HOME`; only verify if needed (`$env:JAVA_HOME` is usually already valid on PC, or check `Get-ChildItem "C:\Program Files\Eclipse Adoptium","C:\Program Files\Java"`).
2. **Run Android JVM unit tests and build APK:**
   - Never delete `.gradle` unnecessarily; run `& "C:\Program Files\Git\bin\bash.exe" -lc 'cd /c/projects/bionicforge && bash ./gradlew testDebugUnitTest assembleDebug --no-daemon'`.
   - On build errors, extract lines around `FAILURE:|What went wrong:|Caused by:` — never cut with `-Last` alone.
3. **Sync APK to Phone & Verify Signature:**
   - Output file is `app/build/outputs/apk/debug/bionicforge-v<nextName>-debug.apk`.
   - Copy to `/storage/emulated/0/Download/bionicforge-v<nextName>-debug.apk` via `pc_sync` (`from_pc`).

## 5. Safe Sync Back & Self-Install Rule

- Sync any modified source files back from PC to `/storage/emulated/0/AntigravityWorkspace/bionicforge` (`pc_sync from_pc` or `git commit` + `git pull`) so Phone & GitHub stay updated and never diverge.
- **CRITICAL self-install rule:** Installing an updated `com.bionicforge.agent` APK kills the running BionicForge app & Go engine mid-turn! Complete all edits, tests, source sync, and APK copy FIRST, present the Download path (which shows the inline `📦 Install` button in chat), and only run `android_install_apk` as the very last action if the user explicitly asked for silent auto-install via Shizuku.

## 6. Self-Diagnostics WITHOUT Shizuku (`http://127.0.0.1:8790`)

You do **NOT** need Shizuku (`uid=2000`), `screencap`, or `dumpsys` to inspect BionicForge's own UI, logs, screen, or chat sessions! Your own HTTP server is always reachable locally on `127.0.0.1:8790`:
- **Full runtime snapshot (`ui_state`, active session, logs, nodes, version):**
  `curl -s http://127.0.0.1:8790/api/diag/snapshot`
- **Ring-buffer logs (`go`, `agent`, `tools`, `webview`, `kotlin`):**
  `curl -s "http://127.0.0.1:8790/api/diag/logs?limit=150"`
- **Live app screenshot (`PixelCopy` — works without Shizuku):**
  `curl -s http://127.0.0.1:8790/api/diag/screen.png -o /storage/emulated/0/Documents/BionicForgeBackup/screen.png` -> then call `inspect_image` on that PNG path!
- **All chats & reasoning history:**
  `curl -s http://127.0.0.1:8790/api/sessions` and `/api/sessions/<id>`, or read files directly in `$HOME/bionicforge/sessions/*.json` and `/storage/emulated/0/Documents/BionicForgeBackup/sessions/*.json`.
- **Installed version & SDK status:**
  `curl -s http://127.0.0.1:8790/api/about`
- Shizuku is strictly optional (only for *other* apps' `logcat`/`dumpsys` or silent background `pm install`; self-install works cleanly via the inline `📦 Install APK` / `FileProvider` button).

## 7. Hot-Reload Without Rebuilding APK

You do **NOT** need to recompile or reinstall the APK for prompt/skill/UI changes:
- **Skills (`SKILL.md`) & `AGENTS.md`:** reloaded from disk on every turn automatically.
- **Hot Prompt Rules:** edit `<workspace>/.bionicforge/prompt.md` (or `bionicforge/.bionicforge/prompt.md`) or **Extra System Prompt** in Settings UI — applies on the very next turn with zero rebuild.
- **Hot WebView UI:** copy updated `index.html`, `app.js`, `style.css` into `$HOME/bionicforge/web_override/` and reload UI — Go immediately serves `web_override/` instead of embedded assets without touching the APK.
- **Full APK rebuild needed ONLY when:** changing Go engine code (`engine/internal/*.go`), Kotlin (`app/src/...`), `AndroidManifest.xml`, or bundled assets/native `.so` (Android `targetSdk 35` SELinux blocks executing native binaries from app-writable `filesDir`).

