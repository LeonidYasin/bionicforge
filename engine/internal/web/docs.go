package web

import (
	"fmt"
	"strings"
)

func DefaultReadme() string {
	return strings.TrimSpace(`
# BionicForge — Native ARM64 Bionic Coding & Agent Harness

BionicForge — автономное Android-приложение (com.bionicforge.agent) с нативным Go Bionic ядром (libbionicforge.so), оптимизированное под локальные модели (Gemma 4, Qwen 3/3.5, Inkling 128K, Nemotron) без раздутых промптов и циклов.

## Основные возможности

1. **Автономная сборка Android APK прямо на смартфоне (Offline Phone SDK v1.1.0)**:
   - Внутри APK уже упакованы нативные ARM64 aapt, zipalign, а также ecj.jar (Eclipse JDT Java 1.8), d8.jar (DEX), apksigner.jar (v2/v3-подпись) и android-35/android.jar для запуска через системный ART (dalvikvm64) без Termux, OpenJDK и ПК.
   - Инструменты android_init_project и android_build_apk создают каркас Java Android-проекта и собирают/подписывают рабочий .apk в один вызов.
   - Для сложных Kotlin/Gradle/C++ проектов агент автоматически использует сборку на ПК через pc_ssh; для самообновления BionicForge следует регламенту bionicforge-self-ops (единый keystore и обязательный инкремент versionCode). Промпты (.bionicforge/prompt.md, Настройки), скиллы и Web UI (web_override/) обновляются без пересборки APK.
2. **Экономный агентный цикл и динамический бюджет шагов**:
   - Системный промпт <600 токенов, лимитированное чтение файлов (150 строк / 10 КБ), точечный edit_file, защита от зацикливания (Loop Guard), автокомпактизация на ~72% окна активной модели.
   - Динамический бюджет шагов растёт при реальном прогрессе, а не обрывается жёстко на 16 шагах.
3. **Умный автороутинг моделей и Vision**:
   - Автопереключение: ПК по LAN (192.168.0.50:8080/v1, 128K контекст и GPU Vision) → локальный смартфон (EdgeBridge AI 127.0.0.1:8080/v1) → опциональный Cloud API.
   - inspect_image и автоматический выбор Vision-модели при прикреплении изображения.
4. **Постоянная память, скачивание и диагностика**:
   - Гибридный поиск (BM25 + триграммы кириллицы/латиницы + эмбеддинги /v1/embeddings).
   - download_file и extract_archive (.zip, .tar.gz, .tgz), встроенный SSH-клиент (pc_ssh), управление браузерами (browser_mcp).
   - Встроенная диагностика /api/diag/logs, /api/diag/snapshot, /api/diag/screen.png.
6. **Полный доступ к Android (Shizuku uid=2000), фоновые задачи и субагенты (v1.2.0+)**:
   - Shizuku SDK прямо в приложении: android_install_apk (pm install -r или системный диалог FileProvider при отключённом Shizuku), а также кнопка быстрой установки APK прямо в чате.
   - Для больших репозиториев: repo_map (карта файлов и символов), find_files, git_tool (на телефоне и ПК), web_search, read_skill (подхват AGENTS.md и SKILL.md) и адаптивные лимиты контекста под 128K ПК-модели.
   - Фоновые задачи на ПК и телефоне: pc_sync (SFTP обмен файлами с SHA-256), bg_start/bg_logs/bg_kill (построчный сброс логов в реальном времени и защита от зависания на stdin), schedule_task, параллельный запуск delegate_task и plan_steps (чек-лист этапов в чате).
   - Поддержка произвольных пользовательских MCP-серверов (custom_mcp) в Настройках.
7. **Двухнитевой контроль (Watchdog + Супервизор) и понятная лента шагов (v1.2.3)**:
   - Каждый шаг инструмента в чате сопровождается понятным русским описанием (why + семантический переводчик параметров).
   - Детерминированный Watchdog блокирует пустые sleep-циклы и битые JSON-аргументы до выполнения, а фоновая нить LLM-супервизора периодически проверяет трассу и корректирует застрявшие шаги.

## Системные пути на Android

- Исходный код движка: /storage/emulated/0/AntigravityWorkspace/bionicforge/engine
- Нативная библиотека и утилиты в APK: lib/arm64-v8a/lib{bionicforge,aapt_bin,zipalign_bin,png16,c++_shared}.so
- SDK-инструменты: assets/sdk/ → ${filesDir}/bionicforge/sdk/{ecj.jar,d8.jar,apksigner.jar,android.jar}
- Конфигурация, ключи и сессии: ${filesDir}/bionicforge/ (config.json, ssh_id_ed25519, android_debug.pk8, knowledge.json, sessions/) + авто-резервная копия чатов в /storage/emulated/0/Documents/BionicForgeBackup/sessions/.
`)
}

func DefaultHelpHTML(packageID, version, buildVariant string) string {
	return fmt.Sprintf(`
<h3>Как начать работу</h3>
<ul>
  <li><strong>Автороутинг (Auto):</strong> если ПК в локальной сети доступен (<code>192.168.0.50:8080/v1</code>), BionicForge использует мощную GPU/CPU-модель на ПК. При уходе из дома автоматически переключается на <strong>EdgeBridge AI</strong> на самом телефоне (<code>127.0.0.1:8080/v1</code>).</li>
  <li><strong>Сборка Android APK на телефоне:</strong> просто попросите агента создать приложение (например, «Создай и собери APK калькулятор в /storage/emulated/0/Download/calc_app»). Индикатор <strong>SDK</strong> в шапке подтверждает готовность встроенного компилятора (<code>aapt + ecj + d8 + apksigner</code>).</li>
  <li><strong>Скачивание и архивы:</strong> агент умеет скачивать файлы по URL (<code>download_file</code>) и распаковывать <code>.zip</code> / <code>.tar.gz</code> (<code>extract_archive</code>).</li>
  <li><strong>Подключение ПК по SSH:</strong> откройте «Настройки роутинга и SSH», скопируйте Ed25519-ключ и добавьте его в <code>authorized_keys</code> пользователя <code>l</code> на ПК (для Kotlin/Gradle и тяжёлых сборок).</li>
  <li><strong>Работа с фото (Vision):</strong> прикрепите скриншот через скрепку — движок перенаправит запрос на Vision-модель или вызовет <code>inspect_image</code>.</li>
  <li><strong>Память проекта (RAG):</strong> добавляйте важные команды вручную или через <code>memory_save</code>.</li>
  <li><strong>Shizuku и установка APK:</strong> нажмите на статус в шапке → «Разрешить Shizuku», чтобы агент мог сам устанавливать собранные APK (<code>android_install_apk</code>), читать <code>logcat</code> и запускать приложения.</li>
  <li><strong>Большие репо и долгие сборки на ПК:</strong> агент использует <code>repo_map</code>, субагентов (<code>delegate_task</code>), <code>git_tool</code>, SFTP-синхронизацию (<code>pc_sync</code>) и фоновые задачи (<code>bg_start</code>) для длинных аудио/видео-рендеров на ПК.</li>
</ul>
<p style="color:var(--fg-muted);font-size:0.8rem">Сборка: %s v%s (%s)</p>
`, packageID, version, buildVariant)
}
