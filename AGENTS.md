# BionicForge Repository Guidelines (`bionicforge/`)

- Always inspect the `bionicforge-self-ops` skill (`read_skill("bionicforge-self-ops")`) before modifying, versioning, building, signing, or installing BionicForge (`com.bionicforge.agent`) itself.
- Keep `versionCode` and `versionName` synchronized in `app/build.gradle.kts` and `engine/internal/config/config.go`, strictly incrementing `max(installed_versionCode, repo_versionCode) + 1`.
- Never unpack old `bionicforge-src.tar.gz` backups; sync cleanly from GitHub (`LeonidYasin/bionicforge`) or `/storage/emulated/0/AntigravityWorkspace/bionicforge`.
- Never sign `com.bionicforge.agent` with Phone SDK's `android_debug.pk8`; always use the shared `bionicforge-debug.keystore`.
- Self-diagnostics work WITHOUT Shizuku via `http://127.0.0.1:8790` (`/api/diag/snapshot`, `/api/diag/logs`, `/api/diag/screen.png` + `inspect_image`, `/api/sessions`, `/api/about`).
- Prompts, skills (`SKILL.md`), `.bionicforge/prompt.md`, and `$HOME/bionicforge/web_override/` update live without rebuilding the APK.
