# BionicForge (`com.bionicforge.agent`)

Автономный **Bionic ARM64 Go + WebView Android-агент и оркестратор** для локальных моделей на смартфоне и ПК по LAN.

## Что решает

- **Компактный агентный цикл без раздувания и циклов**: системный промпт `<550` токенов, ограниченное чтение файлов (`150` строк / `10 КБ`), точечное редактирование (`edit_file`), авто-компактизация на `72%` активного контекстного окна и **Loop Guard** (прерывает повторяющиеся вызовы инструментов и осцилляции `A → B → A → B`).
- **Умный автороутинг (ПК ↔ Телефон ↔ Облако)**:
  - Дома по Wi-Fi: направляет задачи на ПК (`192.168.0.50:8080/v1`, модели 128K + GPU Vision) и автоматически выбирает Vision-модель при прикреплении изображения.
  - Вне дома / при выключенном ПК: прозрачно переключается на локальный **EdgeBridge AI** (`127.0.0.1:8080/v1`).
  - Опционально: произвольный OpenAI-совместимый Cloud endpoint.
- **Гибридная долговременная память (RAG)**: BM25 + символьные триграммы (кириллица + латиница) + косинусное сходство по `/v1/embeddings` для сохранения уроков (`memory_save`) и поиска (`memory_search`), плюс сохранение сессий на диске.
- **Прямой SSH на ПК и управление браузерами (MCP)**:
  - Встроенный нативный Go Ed25519 SSH-клиент (`pc_ssh`) со встроенной генерацией и экспортом публичного ключа.
  - Прямой JSON-RPC клиент (`browser_mcp`) для **TubePilot TV (`127.0.0.1:8778/mcp`)** и **Titanium Browser (`127.0.0.1:8775/mcp`)**.
- **Обязательное системное меню и интерактивные запросы**: встроенные разделы **О программе**, **README** и **Справка**, инструмент `ask_user` + живой перехват `StdinPipe` в `pc_ssh`/`run_shell` с кнопками `Yes` / `Yes ко всем` / `No` и подтверждением опасных команд через нативные `<dialog>`.

## Структура проекта

- [`engine/`](engine/README.md) — нативный Go 1.26 (`CGO_ENABLED=1`, NDK `aarch64-linux-android-clang`), собирается в `app/src/main/jniLibs/arm64-v8a/libbionicforge.so`.
- `app/` — Kotlin Android обёртка (`ForgeService` Foreground Service + `MainActivity` WebView, `applicationId = "com.bionicforge.agent"`, `extractNativeLibs="true"`).

## Сборка на ARM64 Android

```bash
# 1. Тест и сборка нативного Bionic Go-модуля
cd /storage/emulated/0/AntigravityWorkspace/bionicforge/engine
GOOS=android GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1 CC=aarch64-linux-android-clang go test -mod=vendor ./...
bash build_android.sh

# 2. Юнит-тесты JVM и сборка APK
cd /storage/emulated/0/AntigravityWorkspace/bionicforge
mkdir -p "$PREFIX/tmp"
_JAVA_OPTIONS="-Duser.home=$HOME -Djava.io.tmpdir=$PREFIX/tmp -Dorg.sqlite.tmpdir=$PREFIX/tmp" \
GRADLE_USER_HOME="$HOME/.gradle" \
JAVA_HOME="$PREFIX/lib/jvm/java-17-openjdk" \
bash ./gradlew testDebugUnitTest assembleDebug \
  -Dkotlin.compiler.execution.strategy=in-process \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

Готовый APK: `app/build/outputs/apk/debug/bionicforge-v1.1.1-debug.apk`.
