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

1. **Экономный агентный цикл**: системный промпт <550 токенов, лимитированное чтение файлов (150 строк / 10 КБ), точечный edit_file, защита от зацикливания (Loop Guard), автокомпактизация на ~72% окна активной модели.
2. **Умный автороутинг моделей**:
   - Автопереключение: ПК по LAN (192.168.0.50:8080/v1, 128K контекст и GPU Vision) → локальный смартфон (EdgeBridge AI 127.0.0.1:8080/v1) → опциональный Cloud API.
   - Автоматический выбор Vision-модели при прикреплении изображения.
3. **Постоянная память и RAG**: гибридный поиск (BM25 + триграммы кириллицы/латиницы + опциональные эмбеддинги /v1/embeddings) для уроков проекта и фактов.
4. **Прямой SSH на ПК и управление браузерами (MCP)**:
   - Встроенный SSH-клиент Ed25519 (pc_ssh) с генерацией и копированием публичного ключа.
   - Прямой JSON-RPC клиент browser_mcp к TubePilot TV (:8778/mcp) и Titanium Browser (:8775/mcp).
5. **Безопасность**: подтверждение опасных shell-команд перед выполнением через нативный <dialog>.

## Системные пути на Android

- Исходный код движка: /storage/emulated/0/AntigravityWorkspace/bionicforge/engine
- Нативная библиотека в APK: lib/arm64-v8a/libbionicforge.so (extractNativeLibs=true)
- Конфигурация, ключи и сессии: App filesDir (config.json, ssh_id_ed25519, knowledge.json, sessions/)
`)
}

func DefaultHelpHTML(packageID, version, buildVariant string) string {
	return fmt.Sprintf(`
<h3>Как начать работу</h3>
<ul>
  <li><strong>Автороутинг (Auto):</strong> если ПК в локальной сети доступен (<code>192.168.0.50:8080/v1</code>), BionicForge использует мощную GPU/CPU-модель на ПК. При уходе из дома автоматически переключается на <strong>EdgeBridge AI</strong> на самом телефоне (<code>127.0.0.1:8080/v1</code>).</li>
  <li><strong>Сжатие контекста:</strong> кнопка с процентами в шапке показывает заполнение контекстного окна и позволяет принудительно сжать старые сообщения с сохранением итогового резюме.</li>
  <li><strong>Подключение ПК по SSH:</strong> откройте «Настройки роутинга и SSH», скопируйте сгенерированный Ed25519-ключ и добавьте его в <code>authorized_keys</code> пользователя <code>l</code> на ПК.</li>
  <li><strong>Работа с фото (Vision):</strong> прикрепите скриншот через скрепку — движок автоматически перенаправит запрос на Vision-модель (например, <code>Qwen3.5-9B</code>).</li>
  <li><strong>Память проекта (RAG):</strong> добавляйте важные команды и решения вручную или просите агента вызывать <code>memory_save</code> — релевантные записи будут подмешиваться в контекст автоматически.</li>
</ul>
<p style="color:var(--fg-muted);font-size:0.8rem">Сборка: %s v%s (%s)</p>
`, packageID, version, buildVariant)
}
