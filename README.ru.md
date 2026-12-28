# BionicForge (`com.bionicforge.agent`)

Автономный **Bionic ARM64 Go + WebView Android-агент и оркестратор** для локальных моделей на смартфоне и ПК по LAN.

[🇬🇧 English README](README.md) · [🌐 Сайт и гайд](https://leonidyasin.github.io/bionicforge/) · [📦 Релизы APK](https://github.com/LeonidYasin/bionicforge/releases)

## Что решает

- **Компактный агентный цикл без раздувания и циклов**: системный промпт `<550` токенов, ограниченное чтение файлов (`150` строк / `10 КБ`), точечное редактирование (`edit_file`), авто-компактизация на `72%` активного контекстного окна и **Loop Guard** + **Repetition Breaker** (`repeat_penalty=1.12`).
- **Двухнитевой контроль (Watchdog + LLM-супервизор, v1.2.3+)**: понятное описание каждого шага на русском (`why` + семантический переводчик параметров), мгновенная блокировка циклов ожидания `sleep` и некорректных JSON-вызовов, фоновая корректирующая нить супервизора и надёжное пошаговое сохранение сессий при нажатии **⏹ Стоп** (`v1.2.4–v1.2.5`).
- **Умный автороутинг (ПК ↔ Телефон ↔ Облако)**:
  - Дома по Wi-Fi: направляет задачи на ПК (`192.168.0.50:8080/v1`, модели 128K + GPU Vision) и автоматически выбирает Vision-модель при прикреплении изображения.
  - Вне дома / при выключенном ПК: прозрачно переключается на локальный **EdgeBridge AI** (`127.0.0.1:8080/v1`).
  - Опционально: произвольный OpenAI-совместимый Cloud endpoint.
- **Гибридная долговременная память (RAG)**: BM25 + символьные триграммы (кириллица + латиница) + косинусное сходство по `/v1/embeddings` для сохранения уроков (`memory_save`) и поиска (`memory_search`), плюс сохранение сессий на диске.
- **Прямой SSH на ПК и управление браузерами (MCP)**:
  - Встроенный нативный Go Ed25519 SSH-клиент (`pc_ssh`) со встроенной генерацией и экспортом публичного ключа.
  - Прямой JSON-RPC клиент (`browser_mcp`) для **TubePilot TV (`127.0.0.1:8778/mcp`)** и **Titanium Browser (`127.0.0.1:8775/mcp`)**, плюс `custom_mcp`.
- **Полный стек разработки на ПК и телефоне**: `repo_map`, `find_files`, `git_tool`, `web_search`, автозагрузка `AGENTS.md` и `SKILL.md` (`read_skill`), параллельные субагенты (`delegate_task`), живой чек-лист (`plan_steps`), передача файлов ПК ↔ Телефон (`pc_sync`), фоновые процессы с потоковым логом (`bg_start`/`bg_logs`/`bg_kill`), расписание (`schedule_task`), встроенный оффлайн Java APK SDK (`android_init_project` + `android_build_apk`), **Shizuku (`uid=2000`) + кнопка `📦 Установить APK` через `FileProvider`**.

## Сборка на ARM64 Android

```bash
# 1. Тест и сборка нативного Bionic Go-модуля
cd bionicforge/engine
GOOS=android GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=1 CC=aarch64-linux-android-clang go test -mod=vendor ./...
bash build_android.sh

# 2. Юнит-тесты JVM и сборка APK
cd ..
mkdir -p "$PREFIX/tmp"
_JAVA_OPTIONS="-Duser.home=$HOME -Djava.io.tmpdir=$PREFIX/tmp -Dorg.sqlite.tmpdir=$PREFIX/tmp" \
GRADLE_USER_HOME="$HOME/.gradle" \
JAVA_HOME="$PREFIX/lib/jvm/java-17-openjdk" \
bash ./gradlew testDebugUnitTest assembleDebug \
  -Dkotlin.compiler.execution.strategy=in-process \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

Готовый APK: `app/build/outputs/apk/debug/bionicforge-v1.2.15-debug.apk`.
