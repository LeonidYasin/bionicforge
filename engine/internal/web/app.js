(() => {
  const state = {
    sessionId: localStorage.getItem('bf_session_id') || '',
    sessions: [],
    config: null,
    status: null,
    images: [],
    streaming: false,
    abortCtrl: null,
    turnToken: 0,
    approvedCmds: {},
    pendingUserText: '',
    pendingImages: []
  };

  const els = {
    drawer: document.getElementById('app-drawer'),
    drawerScroll: document.querySelector('#app-drawer .Drawer-scroll'),
    drawerBackdrop: document.querySelector('.Drawer-backdrop'),
    btnDrawer: document.getElementById('btn-drawer'),
    btnSysMenu: document.getElementById('btn-sysmenu'),
    btnNewSession: document.getElementById('btn-new-session'),
    btnCompact: document.getElementById('btn-compact'),
    ctxMeter: document.getElementById('ctx-meter'),
    modelSelect: document.getElementById('model-select'),
    subtitle: document.getElementById('status-subtitle'),
    statusDot: document.getElementById('status-dot'),
    nodesPopover: document.getElementById('nodes-popover'),
    drawerWsNote: document.getElementById('drawer-ws-note'),
    pillPC: document.getElementById('pill-pc'),
    pillSDK: document.getElementById('pill-sdk'),
    pillShizuku: document.getElementById('pill-shizuku'),
    btnShizukuPerm: document.getElementById('btn-shizuku-perm'),
    pillPhone: document.getElementById('pill-phone'),
    pillMCP: document.getElementById('pill-mcp'),
    pillWS: document.getElementById('pill-ws'),
    chatMain: document.getElementById('chat-main'),
    emptyState: document.getElementById('empty-state'),
    messages: document.getElementById('messages'),
    sessionList: document.getElementById('session-list'),
    chatForm: document.getElementById('chat-form'),
    promptInput: document.getElementById('prompt-input'),
    imageInput: document.getElementById('image-input'),
    attStrip: document.getElementById('attachment-strip'),
    btnScrollBottom: document.getElementById('btn-scroll-bottom'),
    turnStatus: document.getElementById('turn-status'),
    turnStatusText: document.getElementById('turn-status-text'),
    turnElapsed: document.getElementById('turn-elapsed'),
    btnSend: document.getElementById('btn-send'),
    btnStop: document.getElementById('btn-stop'),
    settingsForm: document.getElementById('settings-form'),
    settingsMsg: document.getElementById('settings-msg'),
    sshPubKey: document.getElementById('ssh-pubkey'),
    knowledgeList: document.getElementById('knowledge-list'),
    memoryAddForm: document.getElementById('memory-add-form')
  };

  // --- Dialog helpers (modern-web-guidance: closedBy fallback + returnValue reset) ---
  function wireDialog(dlg) {
    if (!dlg) return;
    dlg.addEventListener('close', () => {
      dlg.returnValue = '';
    });
    if (!('closedBy' in HTMLDialogElement.prototype) && dlg.getAttribute('closedby') === 'any') {
      let downOnBackdrop = false;
      dlg.addEventListener('pointerdown', (e) => {
        downOnBackdrop = e.target === dlg;
      });
      dlg.addEventListener('pointerup', (e) => {
        if (downOnBackdrop && e.target === dlg) dlg.close();
        downOnBackdrop = false;
      });
    }
  }
  document.querySelectorAll('dialog').forEach(wireDialog);

  function closeModal(id) {
    const dlg = document.getElementById(id);
    if (dlg && dlg.open) dlg.close();
  }

  function openModal(id) {
    closeDrawer();
    closeModal('dlg-sysmenu');
    if (els.nodesPopover) {
      if (typeof els.nodesPopover.hidePopover === 'function' && els.nodesPopover.matches(':popover-open')) {
        els.nodesPopover.hidePopover();
      } else {
        els.nodesPopover.classList.remove(':popover-open');
      }
    }
    const dlg = document.getElementById(id);
    if (!dlg) return;
    if (id === 'dlg-settings') loadSettingsIntoForm();
    if (id === 'dlg-memory') refreshKnowledge();
    if (id === 'dlg-diag') loadDiag();
    if (id === 'dlg-about') loadAbout();
    if (id === 'dlg-readme') loadDocs('readme');
    if (id === 'dlg-help') loadDocs('help');
    if (!dlg.open) dlg.showModal();
    pushUIState();
  }

  // --- Slide-out Drawer with scroll-snap + fallback ---
  function openDrawer() {
    if (!els.drawer.open) {
      els.drawer.showModal();
      requestAnimationFrame(() => {
        els.drawerScroll.scrollLeft = 0;
      });
    }
  }

  function closeDrawer() {
    if (els.drawer.open) els.drawer.close();
  }

  if (els.drawerBackdrop && 'IntersectionObserver' in window) {
    const io = new IntersectionObserver((entries) => {
      for (const ent of entries) {
        if (els.drawer.open && ent.intersectionRatio >= 0.92) {
          closeDrawer();
        }
      }
    }, { root: els.drawerScroll, threshold: [0.92] });
    io.observe(els.drawerBackdrop);
  }
  els.drawerBackdrop?.addEventListener('click', closeDrawer);

  els.btnDrawer?.addEventListener('click', openDrawer);
  els.btnSysMenu?.addEventListener('click', () => openModal('dlg-sysmenu'));

  document.addEventListener('click', (e) => {
    const openBtn = e.target.closest('[data-open]');
    if (openBtn) {
      openModal(openBtn.dataset.open);
      return;
    }
    const closeBtn = e.target.closest('[data-close-dialog]');
    if (closeBtn) {
      closeModal(closeBtn.dataset.closeDialog);
      return;
    }
    const copyMsgBtn = e.target.closest('.copy-msg-btn');
    if (copyMsgBtn) {
      const card = copyMsgBtn.closest('.msg');
      copyText(card?.dataset.rawText || card?.querySelector('.msg-body')?.innerText || '', copyMsgBtn);
      return;
    }
    const copyCodeBtn = e.target.closest('.copy-code-btn');
    if (copyCodeBtn) {
      const pre = copyCodeBtn.closest('.code-block')?.querySelector('pre code');
      copyText(pre?.textContent || '', copyCodeBtn);
    }
  });

  async function copyText(str, btn) {
    if (!str) return;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(str);
      } else {
        throw new Error('fallback');
      }
    } catch (_) {
      const ta = document.createElement('textarea');
      ta.value = str;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
    }
    if (btn) {
      const prev = btn.textContent;
      btn.textContent = '✓';
      setTimeout(() => {
        btn.textContent = prev;
      }, 1200);
    }
  }

  // --- API helpers ---
  async function api(path, opts = {}) {
    const res = await fetch(path, opts);
    if (!res.ok) {
      const txt = await res.text();
      throw new Error(txt || `HTTP ${res.status}`);
    }
    return res.json();
  }

  function escapeHTML(str) {
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;');
  }

  function formatInlineMD(escaped) {
    return escaped
      .replace(/`([^`\n]+)`/g, '<code>$1</code>')
      .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
      .replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>');
  }

  function renderMarkdownSegment(rawText) {
    const lines = escapeHTML(rawText).split(/\r?\n/);
    const out = [];
    let listTag = '';
    let para = [];

    const flushPara = () => {
      if (para.length) {
        out.push(`<p>${para.join('<br>')}</p>`);
        para = [];
      }
    };
    const flushList = () => {
      if (listTag) {
        out.push(`</${listTag}>`);
        listTag = '';
      }
    };

    for (const line of lines) {
      const trimmed = line.trim();
      if (!trimmed) {
        flushPara();
        flushList();
        continue;
      }
      const h3 = trimmed.match(/^###\s+(.+)$/);
      const h2 = trimmed.match(/^#{1,2}\s+(.+)$/);
      const ul = trimmed.match(/^[-*]\s+(.+)$/);
      const ol = trimmed.match(/^\d+\.\s+(.+)$/);

      if (h3) {
        flushPara();
        flushList();
        out.push(`<h4>${formatInlineMD(h3[1])}</h4>`);
      } else if (h2) {
        flushPara();
        flushList();
        out.push(`<h3>${formatInlineMD(h2[1])}</h3>`);
      } else if (ul) {
        flushPara();
        if (listTag !== 'ul') {
          flushList();
          listTag = 'ul';
          out.push('<ul>');
        }
        out.push(`<li>${formatInlineMD(ul[1])}</li>`);
      } else if (ol) {
        flushPara();
        if (listTag !== 'ol') {
          flushList();
          listTag = 'ol';
          out.push('<ol>');
        }
        out.push(`<li>${formatInlineMD(ol[1])}</li>`);
      } else {
        flushList();
        para.push(formatInlineMD(line));
      }
    }
    flushPara();
    flushList();
    return out.join('');
  }

  function sanitizeRepeats(raw) {
    return String(raw || '')
      .replace(/<\|(?:message_model|content_invoke_tool_json|end_of_turn|start_of_turn)\|>[\s\S]*/g, '')
      .replace(/(.{1,8}?)\1{14,}/g, (_, unit) => `${unit.repeat(4)}…[повтор сокращён]`);
  }

  function renderRichText(raw) {
    const parts = sanitizeRepeats(raw).split(/```([a-zA-Z0-9_-]*)\n?([\s\S]*?)```/g);
    let html = '';
    for (let i = 0; i < parts.length; i++) {
      if (i % 3 === 0) {
        html += renderMarkdownSegment(parts[i]);
      } else if (i % 3 === 2) {
        const lang = escapeHTML(parts[i - 1] || 'code');
        html += `<div class="code-block"><div class="code-head"><span>${lang}</span><button type="button" class="copy-code-btn">Копировать</button></div><pre role="region" aria-label="Код (${lang})" tabindex="0"><code>${escapeHTML(parts[i])}</code></pre></div>`;
      }
    }
    return html;
  }

  // --- Status & Models ---
  async function refreshStatus() {
    try {
      const st = await api('/api/status');
      state.status = st;
      state.config = st.config;
      const probe = st.probe || {};

      els.pillPC.textContent = probe.pc_online
        ? `PC: ${probe.pc_active_model || 'ON'}`
        : 'PC: offline';
      els.pillPC.className = `pill ${probe.pc_online ? 'ok' : ''}`;

      const sdk = st.phone_sdk || {};
      if (els.pillSDK) {
        els.pillSDK.textContent = sdk.Ready ? 'Phone SDK: Ready' : 'Phone SDK: CLI/Wait';
        els.pillSDK.className = `pill ${sdk.Ready ? 'ok' : ''}`;
        els.pillSDK.title = sdk.Detail || '';
      }

      const shiz = st.shizuku || {};
      if (els.pillShizuku) {
        els.pillShizuku.textContent = shiz.granted ? 'Shizuku: OK' : (shiz.available ? 'Shizuku: нет прав' : 'Shizuku: offline');
        els.pillShizuku.className = `pill ${shiz.granted ? 'ok' : (shiz.available ? 'warn' : '')}`;
        els.pillShizuku.title = shiz.detail || '';
      }
      if (els.btnShizukuPerm) {
        els.btnShizukuPerm.hidden = !(shiz.available && !shiz.granted);
      }

      els.pillPhone.textContent = probe.phone_online ? 'Phone LLM: ON' : 'Phone LLM: offline';
      els.pillPhone.className = `pill ${probe.phone_online ? 'ok' : ''}`;

      const mcps = [];
      if (probe.tubepilot_ok) mcps.push('TubePilot');
      if (probe.titanium_ok) mcps.push('Titanium');
      for (const [k, ok] of Object.entries(probe.custom_mcp_ok || {})) {
        if (ok) mcps.push(k);
      }
      els.pillMCP.textContent = mcps.length ? `MCP: ${mcps.join('+')}` : 'MCP: offline';
      els.pillMCP.className = `pill ${mcps.length ? 'ok' : ''}`;

      const wsName = (st.config?.workspace_dir || '').split('/').filter(Boolean).pop() || '—';
      els.pillWS.textContent = `WS: ${wsName}`;
      if (els.drawerWsNote) {
        els.drawerWsNote.textContent = `Workspace: ${st.config?.workspace_dir || wsName}`;
      }

      const badges = [];
      if (probe.pc_online) badges.push(`PC: ${shortModelLabel(probe.pc_active_model) || 'ON'}`);
      else if (probe.colab_online) badges.push('Colab');
      else if (probe.phone_online) badges.push('Phone LLM');
      else if (probe.cloud_configured) badges.push('Cloud');
      if (probe.colab_online && probe.pc_online) badges.push('Colab');
      if (sdk.Ready) badges.push('SDK');
      if (shiz.granted) badges.push('Shizuku');
      if (mcps.length) badges.push(mcps.join('+'));
      if (els.statusDot) {
        els.statusDot.className = `status-dot ${(probe.pc_online || probe.colab_online || probe.phone_online || probe.cloud_configured) ? 'ok' : ''}`;
      }
      els.subtitle.textContent = badges.length ? badges.join(' · ') : 'Ожидание узла · нажмите';

      const routeMode = st.config?.route_mode || 'auto';
      const curVal = els.modelSelect.value || st.config?.active_model || 'auto';
      const opts = [`<option value="auto">Auto (${escapeHTML(routeMode === 'cloud' && st.config?.cloud_auto_best_free ? 'Best :free AI' : routeMode)})</option>`];
      for (const m of (probe.models || [])) {
        if (routeMode !== 'auto' && m.backend !== routeMode) continue;
        const ctxK = Math.round((m.context_window || 8192) / 1024);
        const vis = m.vision ? ' · Vision' : '';
        const free = m.free ? ' [FREE]' : '';
        const ai = (m.intelligence_score > 0) ? ` [AI:${m.intelligence_score}]` : '';
        const act = m.active ? ' ★' : '';
        opts.push(`<option value="${escapeHTML(m.full_id)}">${escapeHTML(m.name)}${free}${ai} (${ctxK}K${vis})${act}</option>`);
      }
      els.modelSelect.innerHTML = opts.join('');
      if ([...els.modelSelect.options].some((o) => o.value === curVal)) {
        els.modelSelect.value = curVal;
      }
    } catch (err) {
      els.subtitle.textContent = `Ошибка связи: ${err.message}`;
    }
  }

  // --- Sessions ---
  async function refreshSessionListOnly() {
    try {
      const data = await api('/api/sessions');
      state.sessions = data.sessions || [];
      renderSessionList();
    } catch (_) {}
  }

  async function refreshSessions() {
    try {
      const data = await api('/api/sessions');
      state.sessions = data.sessions || [];
      renderSessionList();
      if (!state.sessionId && state.sessions.length > 0) {
        await loadSession(state.sessions[0].id);
      } else if (state.sessionId) {
        await loadSession(state.sessionId);
      }
    } catch (_) {}
  }

  function renderSessionList() {
    els.sessionList.innerHTML = '';
    if (state.sessions.length === 0) {
      const li = document.createElement('li');
      li.className = 'pill';
      li.textContent = 'Нет сохранённых сессий';
      els.sessionList.appendChild(li);
      return;
    }
    for (const s of state.sessions) {
      const li = document.createElement('li');
      li.className = 'session-row';
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `session-btn ${s.id === state.sessionId ? 'active' : ''}`;
      btn.textContent = s.title || s.id;
      btn.onclick = async () => {
        cancelActiveTurn();
        await loadSession(s.id);
        closeDrawer();
      };
      const del = document.createElement('button');
      del.type = 'button';
      del.className = 'del-btn';
      del.ariaLabel = 'Удалить сессию';
      del.textContent = '✕';
      del.onclick = async () => {
        if (state.sessionId === s.id) {
          cancelActiveTurn();
          state.sessionId = '';
          localStorage.removeItem('bf_session_id');
          els.messages.innerHTML = '';
          els.emptyState.hidden = false;
          updateMeter(0, 16384);
        }
        await api(`/api/sessions/${encodeURIComponent(s.id)}`, { method: 'DELETE' });
        await refreshSessions();
      };
      li.append(btn, del);
      els.sessionList.appendChild(li);
    }
  }

  async function loadSession(id) {
    if (!id) return;
    let res;
    try {
      res = await api(`/api/sessions/${encodeURIComponent(id)}`);
    } catch (err) {
      sendDiagLog('warn', `loadSession fetch failed (${id}): ${err.message}`);
      state.sessionId = '';
      localStorage.removeItem('bf_session_id');
      return;
    }
    const sess = res.session;
    state.sessionId = sess.id;
    localStorage.setItem('bf_session_id', sess.id);
    try {
      renderSessionMessages(sess);
    } catch (err) {
      sendDiagLog('error', `renderSessionMessages failed (${id}): ${err.message}`);
    }
    updateMeter(res.tokens || 0, res.window || 16384);
    renderSessionList();
  }

  function updateMeter(tokens, windowSize) {
    const win = windowSize || 16384;
    const pct = Math.min(100, Math.round((tokens / win) * 100));
    els.ctxMeter.textContent = `${pct}%`;
    els.btnCompact.title = `Контекст: ~${tokens} / ${win} токенов (нажмите для сжатия)`;
  }

  function baseNameOf(p) {
    const clean = String(p || '').replace(/[\\/]+$/, '');
    const parts = clean.split(/[\\/]/);
    return parts[parts.length - 1] || clean;
  }

  function clipBrief(s, max = 44) {
    const t = String(s || '').replace(/\s+/g, ' ').trim();
    return t.length > max ? t.slice(0, max) + '…' : t;
  }

  function describeToolStep(name, why, rawArgs) {
    let obj = {};
    try {
      obj = (typeof rawArgs === 'string' ? JSON.parse(rawArgs) : rawArgs) || {};
    } catch (_) {}
    const explicitWhy = String(why || obj?.why || '').replace(/\s+/g, ' ').trim();
    if (explicitWhy) return clipBrief(explicitWhy, 72);

    const p = baseNameOf(obj?.path || obj?.apk_path || obj?.local_path || obj?.remote_path || obj?.project_dir || obj?.repo_dir || '');
    switch (name) {
      case 'pc_ssh': {
        const c = clipBrief(obj?.command || '', 38);
        return c ? `На ПК: ${c}` : 'Выполняю команду на ПК';
      }
      case 'run_shell': {
        const c = clipBrief(obj?.command || '', 38);
        return c ? `На телефоне: ${c}` : 'Выполняю команду на телефоне';
      }
      case 'read_file': {
        const range = obj?.start_line ? ` (${obj.start_line}–${obj.end_line || '…'})` : '';
        return `Читаю файл ${p || ''}${range}`.trim();
      }
      case 'write_file':
        return `Записываю файл ${p || ''}`.trim();
      case 'edit_file':
        return `Редактирую файл ${p || ''}`.trim();
      case 'list_dir':
        return `Просмотр каталога ${p || '.'}`;
      case 'find_files':
        return `Поиск файлов: ${clipBrief(obj?.pattern || obj?.path || '*', 32)}`;
      case 'grep_search':
        return `Поиск по коду: «${clipBrief(obj?.pattern || '', 28)}»`;
      case 'repo_map':
        return `Карта структуры ${p || 'проекта'}`;
      case 'pc_sync':
        return `Обмен ПК↔Телефон (${obj?.direction || 'sync'}: ${p || 'файл'})`;
      case 'bg_start': {
        const tgt = obj?.target === 'pc' ? 'ПК' : 'телефон';
        const nm = clipBrief(obj?.name || obj?.command || '', 30);
        return `Фоновый запуск (${tgt}): ${nm}`;
      }
      case 'bg_logs':
        return `Проверяю лог фоновой задачи ${obj?.task_id || ''}`.trim();
      case 'bg_kill':
        return `Останавливаю задачу ${obj?.task_id || ''}`.trim();
      case 'plan_steps':
        return `Обновляю план (${Array.isArray(obj?.steps) ? obj.steps.length : 0} этапов)`;
      case 'delegate_task':
        return `Субагент: ${clipBrief(obj?.role || 'подзадача', 34)}`;
      case 'android_init_project':
        return `Создаю Android-проект ${p || obj?.app_name || ''}`.trim();
      case 'android_build_apk':
        return `Собираю и подписываю APK (${p || 'проект'})`;
      case 'android_install_apk':
        return `Устанавливаю APK ${p || ''}`.trim();
      case 'android_shizuku':
        return `Shizuku ADB: ${clipBrief(obj?.command || '', 34)}`;
      case 'git_tool':
        return `Git: ${clipBrief(obj?.subcommand || obj?.command || 'статус', 34)}`;
      case 'web_search':
        return `Поиск в сети: «${clipBrief(obj?.query || '', 30)}»`;
      case 'web_fetch':
        return `Загрузка страницы ${clipBrief(obj?.url || '', 30)}`;
      case 'download_file':
        return `Скачивание ${p || clipBrief(obj?.url || '', 30)}`;
      case 'extract_archive':
        return `Распаковка архива ${p || ''}`.trim();
      case 'read_skill':
        return `Читаю навык ${obj?.name || p || ''}`.trim();
      case 'memory_search':
        return `Поиск в памяти: «${clipBrief(obj?.query || '', 28)}»`;
      case 'memory_save':
        return `Сохраняю урок: ${clipBrief(obj?.title || '', 30)}`;
      case 'ask_user':
        return `Запрос выбора: ${clipBrief(obj?.title || obj?.question || '', 30)}`;
      case 'browser_mcp':
        return `Браузер MCP (${obj?.server || ''} · ${obj?.tool || ''})`;
      case 'schedule_task':
        return `Планировщик (${obj?.action || 'задача'})`;
      default: {
        const val = obj?.command || obj?.path || obj?.url || obj?.query || obj?.title || '';
        return val ? `${name}: ${clipBrief(val, 36)}` : name;
      }
    }
  }

  function extractApkPaths(text) {
    const out = [];
    const seen = new Set();
    const re = /(\/(?:storage\/emulated\/0|sdcard|data\/user\/\d+|data\/data)\/[^\s"'`<>()\[\]]+\.apk)/gi;
    let m;
    while ((m = re.exec(String(text || ''))) !== null) {
      const clean = m[1].replace(/[.,;:]+$/, '');
      if (!seen.has(clean)) {
        seen.add(clean);
        out.push(clean);
      }
    }
    return out;
  }

  function attachApkButtons(card, container, text) {
    const paths = extractApkPaths(text);
    if (!paths.length || !card || !container) return;
    if (!card._apkSeen) card._apkSeen = new Set();
    const newPaths = paths.filter((p) => !card._apkSeen.has(p));
    if (!newPaths.length) return;
    const row = document.createElement('div');
    row.className = 'apk-install-row';
    for (const apkPath of newPaths) {
      card._apkSeen.add(apkPath);
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'chip-btn primary apk-install-btn';
      btn.textContent = `📦 Установить ${baseNameOf(apkPath)}`;
      btn.title = apkPath;
      btn.onclick = async () => {
        btn.disabled = true;
        const orig = btn.textContent;
        btn.textContent = `⏳ Установка ${baseNameOf(apkPath)}…`;
        try {
          const res = await api('/api/apk/install', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ apk_path: apkPath })
          });
          btn.textContent = res.ok ? `✓ Запущено: ${baseNameOf(apkPath)}` : `✗ ${res.output || 'Ошибка'}`;
        } catch (err) {
          btn.textContent = `✗ ${err.message}`;
        } finally {
          setTimeout(() => { btn.disabled = false; if (!btn.textContent.startsWith('✓')) btn.textContent = orig; }, 3500);
        }
      };
      row.appendChild(btn);
    }
    container.appendChild(row);
  }

  function formatToolArgsReadable(name, rawArgs) {
    try {
      const obj = typeof rawArgs === 'string' ? JSON.parse(rawArgs) : rawArgs;
      if (obj && typeof obj === 'object') {
        if (typeof obj.command === 'string' && obj.command.trim()) {
          const meta = [`tool=${name}`];
          if (obj.cwd) meta.push(`cwd=${obj.cwd}`);
          if (obj.target) meta.push(`target=${obj.target}`);
          return `[${meta.join(', ')}]\n${obj.command}`;
        }
        return `[tool=${name}]\n` + JSON.stringify(obj, null, 2);
      }
    } catch (_) {}
    return `[tool=${name}]\n` + String(rawArgs || '');
  }

  function updateToolSummary(det, icon, labelText, cls) {
    if (!det) return;
    det.classList.remove('running', 'err');
    if (cls) det.classList.add(cls);
    det.dataset.status = cls === 'err' ? 'err' : (cls === 'running' ? 'running' : 'ok');
    const stepNo = det.dataset.stepNum ? `#${det.dataset.stepNum} · ` : '';
    det.querySelector('summary').textContent = `${stepNo}${icon} ${labelText}`;
  }

  function compactToolTimeline(card) {
    if (!card) return;
    const histDet = card.querySelector('.tool-history');
    const histList = card.querySelector('.tool-history-list');
    const timeline = card.querySelector('.timeline');
    if (!histDet || !histList || !timeline) return;

    const liveTools = [...timeline.querySelectorAll(':scope > details.tool-box')];
    const keepVisible = 4;
    if (liveTools.length > keepVisible) {
      const moveCount = liveTools.length - keepVisible;
      for (let i = 0; i < moveCount; i++) {
        const el = liveTools[i];
        if (el.dataset.status === 'running') break;
        while (el.previousElementSibling && el.previousElementSibling.classList?.contains('supervisor-pill')) {
          histList.appendChild(el.previousElementSibling);
        }
        el.open = false;
        histList.appendChild(el);
      }
    }

    const archived = [...histList.querySelectorAll('details.tool-box')];
    if (archived.length > 0) {
      let okCnt = 0;
      let errCnt = 0;
      for (const a of archived) {
        if (a.dataset.status === 'err') errCnt++;
        else okCnt++;
      }
      const firstNo = archived[0].dataset.stepNum || '1';
      const lastNo = archived[archived.length - 1].dataset.stepNum || String(archived.length);
      const stats = errCnt > 0 ? `✓ ${okCnt} · ✗ ${errCnt}` : `✓ ${okCnt}`;
      histDet.querySelector('summary').textContent = `История шагов #${firstNo}–#${lastNo} (${stats})`;
      histDet.hidden = false;
    } else {
      histDet.hidden = true;
    }
  }

  function createAssistantCard() {
    const card = document.createElement('article');
    card.className = 'msg assistant';
    card.dataset.rawText = '';
    card.innerHTML = `
      <div class="msg-role">
        <span>BionicForge</span>
        <div class="msg-actions">
          <span class="meta-label"></span>
          <button type="button" class="copy-msg-btn" title="Копировать сообщение" aria-label="Копировать сообщение">Копировать</button>
        </div>
      </div>
      <details class="trace-box" hidden><summary>Размышления</summary><pre class="reasoning-pre"></pre></details>
      <ul class="plan-list" hidden></ul>
      <details class="tool-history" hidden><summary></summary><div class="tool-history-list"></div></details>
      <div class="timeline"></div>
      <div class="tools-wrap"></div>
      <div class="msg-body"></div>
    `;
    return card;
  }

  function addContinueButton(card, promptText = 'продолжи с места остановки') {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'chip-btn primary';
    btn.textContent = '▶ Продолжить';
    btn.onclick = () => {
      btn.remove();
      sendTurn(promptText);
    };
    card.appendChild(btn);
  }

  function shortModelLabel(m) {
    return String(m || '').replace(/^(pc|phone|cloud)\//, '');
  }

  function renderSessionMessages(sess) {
    els.messages.innerHTML = '';
    const msgs = sess?.messages || [];
    els.emptyState.hidden = msgs.length > 0 || Boolean(sess?.summary);
    if (sess?.summary) {
      const sum = document.createElement('details');
      sum.className = 'trace-box';
      sum.innerHTML = `<summary>Сжатое резюме предыдущего диалога</summary><pre>${escapeHTML(sess.summary)}</pre>`;
      els.messages.appendChild(sum);
    }

    let currentCard = null;
    const toolMap = new Map();
    for (const m of msgs) {
      if (m.role === 'user') {
        currentCard = null;
        appendUserMessage(m.content);
      } else if (m.role === 'assistant') {
        if (!currentCard) {
          currentCard = createAssistantCard();
          if (sess?.model) currentCard.querySelector('.meta-label').textContent = shortModelLabel(sess.model);
          els.messages.appendChild(currentCard);
        }
        const timeline = currentCard.querySelector('.timeline');
        if (m.reasoning_content) {
          const det = currentCard.querySelector('.trace-box');
          det.hidden = false;
          det.querySelector('.reasoning-pre').textContent += (det.querySelector('.reasoning-pre').textContent ? '\n---\n' : '') + m.reasoning_content;
        }
        if (typeof m.content === 'string' && m.content) {
          currentCard.dataset.rawText = (currentCard.dataset.rawText ? currentCard.dataset.rawText + '\n\n' : '') + m.content;
          if (m.tool_calls && m.tool_calls.length > 0) {
            const seg = document.createElement('div');
            seg.className = 'msg-body';
            seg.innerHTML = renderRichText(m.content);
            timeline.appendChild(seg);
          } else {
            currentCard.querySelector('.msg-body').innerHTML = renderRichText(m.content);
          }
        }
        for (const tc of (m.tool_calls || [])) {
          const name = tc.function?.name || 'tool';
          const rawArgs = tc.function?.arguments || '';
          if (name === 'plan_steps') {
            try {
              const pObj = JSON.parse(rawArgs);
              const planEl = currentCard.querySelector('.plan-list');
              if (planEl && Array.isArray(pObj?.steps)) {
                const pIcon = { done: '✓', in_progress: '⏳', failed: '✗', skipped: '↷', pending: '○' };
                planEl.innerHTML = pObj.steps.map((s) => `<li class="plan-item ${escapeHTML(s.status || 'pending')}"><span>${pIcon[s.status] || '○'}</span><span>${escapeHTML(s.title)}</span></li>`).join('');
                planEl.hidden = pObj.steps.length === 0;
              }
            } catch (_) {}
          }
          currentCard._toolSeq = (currentCard._toolSeq || 0) + 1;
          const desc = describeToolStep(name, '', rawArgs);
          const det = addToolEntry(currentCard, name, rawArgs, '⏸ не завершён (сессия прервана)', timeline, currentCard._toolSeq, desc);
          updateToolSummary(det, '⏸', desc, 'err');
          if (tc.id) toolMap.set(tc.id, { det, name, rawArgs, desc });
          det.dataset.toolName = name;
          det.dataset.toolDesc = desc;
        }
      } else if (m.role === 'system' && currentCard && typeof m.content === 'string' && m.content.startsWith('[Supervisor Thread]')) {
        const supBox = document.createElement('div');
        supBox.className = 'supervisor-pill';
        supBox.textContent = `🛡 Супервизор: ${m.content.replace(/^\[Supervisor Thread\]\s*/, '')}`;
        currentCard.querySelector('.timeline')?.appendChild(supBox);
      } else if (m.role === 'tool' && currentCard) {
        const entry = m.tool_call_id ? toolMap.get(m.tool_call_id) : null;
        const det = entry?.det || currentCard.querySelector('.timeline details.tool-box:last-of-type');
        if (det) {
          const outText = m.content || '';
          det.querySelector('.tool-out').textContent = outText;
          const isErr = /^(exit=|error:|SSH auth|SSH dial|Blocked by Watchdog|Error: invalid|⏹ Выполнение прервано)/i.test(outText.trim());
          const desc = det.dataset.toolDesc || entry?.desc || det.dataset.toolName || 'шаг';
          updateToolSummary(det, isErr ? '✗' : '✓', desc, isErr ? 'err' : '');
          attachApkButtons(currentCard, currentCard.querySelector('.timeline'), outText);
          compactToolTimeline(currentCard);
        }
      }
    }
    document.querySelectorAll('#messages .msg.assistant').forEach(compactToolTimeline);

    const last = msgs[msgs.length - 1];
    if (last && currentCard && (last.role === 'tool' || (last.role === 'assistant' && last.tool_calls && last.tool_calls.length > 0))) {
      const note = document.createElement('div');
      note.className = 'pill warn';
      note.textContent = '⏸ Ответ не завершён (прервано).';
      currentCard.appendChild(note);
      addContinueButton(currentCard);
    } else if (currentCard && last?.role === 'assistant') {
      const metaEl = currentCard.querySelector('.meta-label');
      if (metaEl && !metaEl.textContent.includes('✓')) {
        metaEl.textContent = metaEl.textContent ? `${metaEl.textContent} · ✓` : '✓';
      }
      if (typeof last.content === 'string' && (last.content.includes('Достигнут лимит шагов') || last.content.includes('⏹ Остановлено пользователем.'))) {
        addContinueButton(currentCard);
      }
    }
    scrollBottom();
  }

  function appendUserMessage(content) {
    els.emptyState.hidden = true;
    const card = document.createElement('article');
    card.className = 'msg user';
    let text = '';
    const imgs = [];
    if (typeof content === 'string') {
      text = content;
    } else if (Array.isArray(content)) {
      for (const p of content) {
        if (p.type === 'text') text += p.text || '';
        if (p.type === 'image_url' && p.image_url?.url) imgs.push(p.image_url.url);
      }
    }
    card.dataset.rawText = text;
    card.innerHTML = `<div class="msg-role"><span>Вы</span><button type="button" class="copy-msg-btn" title="Копировать" aria-label="Копировать">Копировать</button></div>`;
    if (imgs.length) {
      const strip = document.createElement('div');
      strip.className = 'msg-images';
      for (const url of imgs) {
        const img = document.createElement('img');
        img.src = url;
        img.alt = 'Вложенное изображение';
        strip.appendChild(img);
      }
      card.appendChild(strip);
    }
    const body = document.createElement('div');
    body.className = 'msg-body';
    body.innerHTML = renderRichText(text);
    card.appendChild(body);
    els.messages.appendChild(card);
    scrollBottom();
  }

  function addToolEntry(card, name, args, out, containerOverride, stepNo, explicitWhy) {
    const det = document.createElement('details');
    det.className = 'tool-box';
    card._toolSeq = (card._toolSeq || 0) + 1;
    const seq = stepNo || card._toolSeq;
    det.dataset.stepNum = String(seq);
    const desc = describeToolStep(name, explicitWhy, args);
    det.dataset.toolName = name;
    det.dataset.toolDesc = desc;
    const readableArgs = formatToolArgsReadable(name, args);
    det.innerHTML = `<summary>${escapeHTML(`#${seq} · ${desc}`)}</summary><pre class="tool-args">${escapeHTML(readableArgs)}</pre><pre class="tool-out">${escapeHTML(out || 'выполнение…')}</pre>`;
    (containerOverride || card.querySelector('.timeline') || card.querySelector('.tools-wrap')).appendChild(det);
    compactToolTimeline(card);
    return det;
  }

  let autoFollow = true;
  let programmaticScroll = false;

  function isNearBottom() {
    const el = els.chatMain;
    return el.scrollHeight - el.scrollTop - el.clientHeight < 64;
  }

  function updateScrollFab() {
    if (!els.btnScrollBottom) return;
    els.btnScrollBottom.hidden = isNearBottom();
  }

  function scrollBottom() {
    programmaticScroll = true;
    els.chatMain.scrollTop = els.chatMain.scrollHeight;
    updateScrollFab();
    requestAnimationFrame(() => { programmaticScroll = false; });
  }

  function scrollFollow(card) {
    if (!autoFollow) {
      updateScrollFab();
      return;
    }
    programmaticScroll = true;
    const el = els.chatMain;
    // Always follow the bottom of new content while auto-follow is on. Never jump back to a long card's start — that makes text "bounce" to the beginning of reasoning on every new print. Long answers stay readable by scrolling manually (autoFollow turns off when you leave the bottom) or via the FAB button.
    el.scrollTop = el.scrollHeight;
    updateScrollFab();
    requestAnimationFrame(() => { programmaticScroll = false; });
  }

  els.chatMain?.addEventListener('scroll', () => {
    if (!programmaticScroll) {
      autoFollow = isNearBottom();
    }
    updateScrollFab();
  }, { passive: true });

  els.btnScrollBottom?.addEventListener('click', () => {
    autoFollow = true;
    scrollBottom();
  });

  // --- Image Attachment (downscale camera photos cleanly for Vision) ---
  async function compressImageFile(file) {
    const rawUrl = await new Promise((resolve, reject) => {
      const r = new FileReader();
      r.onload = () => resolve(r.result);
      r.onerror = () => reject(r.error || new Error('FileReader error'));
      r.readAsDataURL(file);
    });
    return new Promise((resolve) => {
      const img = new Image();
      img.onload = () => {
        const maxDim = 1280;
        let { width, height } = img;
        if (width <= maxDim && height <= maxDim && rawUrl.length < 700000) {
          resolve(rawUrl);
          return;
        }
        if (width > maxDim || height > maxDim) {
          if (width >= height) {
            height = Math.max(1, Math.round((height * maxDim) / width));
            width = maxDim;
          } else {
            width = Math.max(1, Math.round((width * maxDim) / height));
            height = maxDim;
          }
        }
        const canvas = document.createElement('canvas');
        canvas.width = width;
        canvas.height = height;
        const ctx = canvas.getContext('2d');
        if (!ctx) {
          resolve(rawUrl);
          return;
        }
        ctx.drawImage(img, 0, 0, width, height);
        resolve(canvas.toDataURL('image/jpeg', 0.85));
      };
      img.onerror = () => resolve(rawUrl);
      img.src = rawUrl;
    });
  }

  document.getElementById('btn-attach')?.addEventListener('click', () => {
    sendDiagLog('info', 'attach button clicked');
    els.imageInput?.click();
  });

  els.imageInput?.addEventListener('change', async () => {
    const files = [...(els.imageInput.files || [])];
    sendDiagLog('info', `image input changed: ${files.length} file(s)`);
    for (const file of files) {
      try {
        const dataUrl = await compressImageFile(file);
        state.images.push(dataUrl);
        sendDiagLog('info', `attached image ${file.name} (${dataUrl.length} chars)`);
      } catch (err) {
        els.subtitle.textContent = `Ошибка чтения фото: ${err.message}`;
        sendDiagLog('error', `image read error: ${err.message}`);
      }
    }
    els.imageInput.value = '';
    renderAttachments();
    pushUIState();
    window.BionicAndroid?.captureSnapshot?.('attach_image');
  });

  function renderAttachments() {
    els.attStrip.innerHTML = '';
    els.attStrip.hidden = state.images.length === 0;
    state.images.forEach((url, idx) => {
      const chip = document.createElement('div');
      chip.className = 'att-chip';
      const img = document.createElement('img');
      img.src = url;
      img.alt = 'Превью';
      const rm = document.createElement('button');
      rm.type = 'button';
      rm.textContent = '×';
      rm.onclick = () => {
        state.images.splice(idx, 1);
        renderAttachments();
      };
      chip.append(img, rm);
      els.attStrip.appendChild(chip);
    });
  }

  // --- Send & SSE Stream ---
  let turnTimerId = null;
  let turnStartedAt = 0;

  function setTurnStatus(active, text) {
    if (!els.turnStatus) return;
    if (!active) {
      els.turnStatus.hidden = true;
      if (turnTimerId) {
        clearInterval(turnTimerId);
        turnTimerId = null;
      }
      return;
    }
    if (!turnStartedAt) turnStartedAt = Date.now();
    els.turnStatus.hidden = false;
    if (text) els.turnStatusText.textContent = text;
    const upd = () => {
      const sec = Math.max(0, Math.floor((Date.now() - turnStartedAt) / 1000));
      els.turnElapsed.textContent = `${sec}с`;
    };
    upd();
    if (!turnTimerId) turnTimerId = setInterval(upd, 1000);
  }

  function cancelActiveTurn() {
    state.turnToken = (state.turnToken || 0) + 1;
    if (state.abortCtrl) {
      try { state.abortCtrl.abort(); } catch (_) {}
      state.abortCtrl = null;
    }
    const upd = document.getElementById('dlg-user-prompt');
    if (upd?.open) upd.close('replaced');
    state.streaming = false;
    turnStartedAt = 0;
    setTurnStatus(false);
    if (els.btnSend) els.btnSend.hidden = false;
    if (els.btnStop) els.btnStop.hidden = true;
  }

  async function sendTurn(text, imagesOverride, skipUserRender = false) {
    if (state.streaming) return;
    const imgs = imagesOverride ?? [...state.images];
    if (!text.trim() && imgs.length === 0) return;

    const myTurnToken = ++state.turnToken;
    state.pendingUserText = text;
    state.pendingImages = imgs;
    if (!skipUserRender) {
      appendUserMessage(imgs.length ? [{ type: 'text', text }, ...imgs.map((u) => ({ type: 'image_url', image_url: { url: u } }))] : text);
      els.promptInput.value = '';
      els.promptInput.style.height = 'auto';
      state.images = [];
      renderAttachments();
    }

    state.streaming = true;
    autoFollow = true;
    turnStartedAt = Date.now();
    setTurnStatus(true, 'Подключаюсь к модели…');
    els.btnSend.hidden = true;
    els.btnStop.hidden = false;
    state.abortCtrl = new AbortController();

    const card = createAssistantCard();
    els.messages.appendChild(card);
    const timeline = card.querySelector('.timeline');
    let activeBody = card.querySelector('.msg-body');
    const metaEl = card.querySelector('.meta-label');
    const traceDet = card.querySelector('.trace-box');
    const traceSum = traceDet.querySelector('summary');
    const tracePre = card.querySelector('.reasoning-pre');
    let stepContent = '';
    let allContent = '';
    const runningTools = [];
    let currentStep = 1;

    try {
      const resp = await fetch('/api/chat/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        signal: state.abortCtrl.signal,
        body: JSON.stringify({
          session_id: state.sessionId,
          message: text,
          images: imgs,
          model: els.modelSelect.value,
          approved_commands: state.approvedCmds
        })
      });
      if (!resp.ok) throw new Error(await resp.text());

      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let buf = '';

      while (true) {
        const { value, done } = await reader.read();
        if (done || myTurnToken !== state.turnToken) break;
        buf += dec.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          if (myTurnToken !== state.turnToken) break;
          const rawEvent = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          for (const line of rawEvent.split('\n')) {
            if (myTurnToken !== state.turnToken) break;
            if (!line.startsWith('data: ')) continue;
            const ev = JSON.parse(line.slice(6));
            if (ev.session_id && ev.session_id !== state.sessionId) {
              state.sessionId = ev.session_id;
              localStorage.setItem('bf_session_id', ev.session_id);
            }
            if (ev.type === 'meta') {
              const sm = shortModelLabel(ev.model);
              metaEl.textContent = sm;
              setTurnStatus(true, `${sm || 'Модель'} обрабатывает запрос…`);
              updateMeter(ev.tokens || 0, ev.window || 16384);
            } else if (ev.type === 'compacted') {
              const info = document.createElement('div');
              info.className = 'pill warn';
              info.textContent = ev.text || 'Контекст сжат';
              card.prepend(info);
              updateMeter(ev.tokens || 0, ev.window || 16384);
            } else if (ev.type === 'reasoning') {
              traceDet.hidden = false;
              traceSum.textContent = `Размышления (шаг ${ev.step || currentStep}…)`;
              tracePre.textContent += ev.text || '';
              setTurnStatus(true, `Шаг ${ev.step || currentStep}: размышляет…`);
            } else if (ev.type === 'content') {
              if (!traceDet.hidden) traceSum.textContent = 'Размышления ✓';
              if (!activeBody) {
                activeBody = document.createElement('div');
                activeBody.className = 'msg-body';
                timeline.appendChild(activeBody);
              }
              stepContent += ev.text || '';
              allContent += ev.text || '';
              card.dataset.rawText = allContent;
              activeBody.innerHTML = renderRichText(stepContent);
              setTurnStatus(true, 'Печатает ответ…');
              scrollFollow(card);
            } else if (ev.type === 'tool_start') {
              if (!traceDet.hidden) traceSum.textContent = 'Размышления ✓';
              currentStep = ev.step || currentStep;
              if (stepContent) {
                if (activeBody && activeBody === card.querySelector('.msg-body')) {
                  timeline.appendChild(activeBody);
                  const tailBody = document.createElement('div');
                  tailBody.className = 'msg-body';
                  card.appendChild(tailBody);
                }
                stepContent = '';
                activeBody = null;
                allContent += '\n\n';
              }
              const det = addToolEntry(card, ev.tool, ev.args, 'выполнение…', timeline, currentStep, ev.why);
              runningTools.push(det);
              const desc = det.dataset.toolDesc || ev.tool;
              updateToolSummary(det, '⏳', desc, 'running');
              setTurnStatus(true, `Шаг ${currentStep}: ${desc}…`);
              scrollFollow(card);
            } else if (ev.type === 'tool_end') {
              let detIdx = runningTools.findIndex((d) => d.dataset.toolName === ev.tool);
              if (detIdx < 0 && runningTools.length > 0) detIdx = 0;
              const doneDet = detIdx >= 0 ? runningTools.splice(detIdx, 1)[0] : null;
              const outTxt = ev.output || '';
              if (doneDet) {
                doneDet.querySelector('.tool-out').textContent = outTxt;
                const isErr = /^(exit=|error:|SSH auth|SSH dial|Blocked by Watchdog|Error: invalid)/i.test(outTxt.trim());
                const desc = doneDet.dataset.toolDesc || describeToolStep(ev.tool, ev.why, '');
                updateToolSummary(doneDet, isErr ? '✗' : '✓', desc, isErr ? 'err' : '');
              }
              attachApkButtons(card, timeline, outTxt);
              compactToolTimeline(card);
              if (ev.tokens) updateMeter(ev.tokens, ev.window || 16384);
              setTurnStatus(true, `Шаг ${currentStep} завершён — следующий шаг…`);
            } else if (ev.type === 'supervisor') {
              const supBox = document.createElement('div');
              supBox.className = 'supervisor-pill';
              supBox.textContent = `🛡 Супервизор (шаг ${ev.step || currentStep}): ${ev.text || ''}`;
              timeline.appendChild(supBox);
              setTurnStatus(true, 'Супервизор скорректировал ход задачи…');
              scrollFollow(card);
            } else if (ev.type === 'approval_required') {
              setTurnStatus(true, 'Ожидает подтверждения команды…');
              openApprovalModal(ev.command);
            } else if (ev.type === 'user_prompt') {
              setTurnStatus(true, `${ev.title || 'Ожидается ответ'}…`);
              openUserPromptModal(ev, card);
            } else if (ev.type === 'plan_steps') {
              const planEl = card.querySelector('.plan-list');
              if (planEl && Array.isArray(ev.plan)) {
                const icon = { done: '✓', in_progress: '⏳', failed: '✗', skipped: '↷', pending: '○' };
                planEl.innerHTML = ev.plan.map((s) => `<li class="plan-item ${escapeHTML(s.status || 'pending')}"><span>${icon[s.status] || '○'}</span><span>${escapeHTML(s.title)}</span></li>`).join('');
                planEl.hidden = ev.plan.length === 0;
              }
            } else if (ev.type === 'error') {
              const errBox = document.createElement('div');
              errBox.className = 'pill warn';
              errBox.textContent = `Ошибка: ${ev.text}`;
              card.appendChild(errBox);
              window.BionicAndroid?.captureSnapshot?.('agent_error');
            } else if (ev.type === 'done') {
              if (!traceDet.hidden) traceSum.textContent = 'Размышления ✓';
              const sec = Math.max(1, Math.round((Date.now() - turnStartedAt) / 1000));
              metaEl.textContent = `${metaEl.textContent || shortModelLabel(ev.model) || ''} · ✓ ${sec}с`;
              if (allContent.includes('Достигнут лимит шагов')) {
                addContinueButton(card);
              }
              if (ev.tokens) updateMeter(ev.tokens, ev.window || 16384);
            }
          }
        }
      }
    } catch (err) {
      if (myTurnToken !== state.turnToken) {
        // Superseded by New Chat or session switch; keep old stream isolated
      } else if (err.name === 'AbortError') {
        const stopBox = document.createElement('div');
        stopBox.className = 'pill warn';
        stopBox.textContent = '⏹ Остановлено пользователем.';
        card.appendChild(stopBox);
        addContinueButton(card);
      } else {
        if (activeBody) activeBody.textContent = `Ошибка: ${err.message}`;
        sendDiagLog('error', `chat stream error: ${err.message}`);
        window.BionicAndroid?.captureSnapshot?.('agent_error');
      }
    } finally {
      if (myTurnToken === state.turnToken) {
        const upd = document.getElementById('dlg-user-prompt');
        if (upd?.open) upd.close('replaced');
        state.streaming = false;
        turnStartedAt = 0;
        setTurnStatus(false);
        els.btnSend.hidden = false;
        els.btnStop.hidden = true;
        state.abortCtrl = null;
        await refreshSessionListOnly();
        updateScrollFab();
        pushUIState();
        window.BionicAndroid?.captureSnapshot?.('after_turn');
      } else {
        await refreshSessionListOnly();
      }
    }
  }

  function openApprovalModal(cmd) {
    const dlg = document.getElementById('dlg-approve');
    document.getElementById('approve-cmd').textContent = cmd;
    const allow = document.getElementById('btn-allow-cmd');
    const deny = document.getElementById('btn-deny-cmd');
    allow.onclick = () => {
      state.approvedCmds[cmd] = true;
      dlg.close();
      sendTurn(state.pendingUserText, state.pendingImages, true);
    };
    deny.onclick = () => dlg.close();
    dlg.showModal();
  }

  function openUserPromptModal(ev, card) {
    const dlg = document.getElementById('dlg-user-prompt');
    if (!dlg) return;
    if (dlg.open) dlg.close('replaced');

    const titleEl = document.getElementById('user-prompt-title');
    const qEl = document.getElementById('user-prompt-question');
    const cmdEl = document.getElementById('user-prompt-cmd');
    const tailEl = document.getElementById('user-prompt-tail');
    const optsEl = document.getElementById('user-prompt-options');
    const customRow = document.getElementById('user-prompt-custom-row');
    const inputEl = document.getElementById('user-prompt-input');
    const sendBtn = document.getElementById('btn-user-prompt-send');
    const abortBtn = document.getElementById('btn-user-prompt-abort');
    const closeBtn = document.getElementById('btn-user-prompt-close');

    titleEl.textContent = ev.title || 'Запрос пользователю';
    qEl.textContent = ev.question || 'Выберите действие:';
    if (ev.command) {
      cmdEl.textContent = ev.command;
      cmdEl.hidden = false;
    } else {
      cmdEl.hidden = true;
    }
    if (ev.output_tail) {
      tailEl.textContent = ev.output_tail;
      tailEl.hidden = false;
    } else {
      tailEl.hidden = true;
    }

    let settled = false;
    const submitReply = async (payload, labelText) => {
      if (settled) return;
      settled = true;
      if (dlg.open) dlg.close(payload.abort ? 'abort' : 'answered');
      if (card) {
        const note = document.createElement('div');
        note.className = `pill ${payload.abort ? 'warn' : 'ok'}`;
        note.textContent = payload.abort
          ? '⏹ Пользователь отменил интерактивный запрос.'
          : `✓ Ответ пользователя: ${labelText}`;
        card.appendChild(note);
        scrollFollow(card);
      }
      setTurnStatus(true, payload.abort ? 'Прерывание команды…' : `Отправлен ответ: ${labelText}`);
      try {
        await api('/api/prompt/respond', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ prompt_id: ev.prompt_id, ...payload })
        });
      } catch (err) {
        sendDiagLog('error', `prompt respond error: ${err.message}`);
      }
    };

    optsEl.innerHTML = '';
    const options = Array.isArray(ev.options) && ev.options.length ? ev.options : ['Yes', 'No'];
    for (const opt of options) {
      const btn = document.createElement('button');
      btn.type = 'button';
      const isPositive = /^(yes|да|enter)/i.test(opt.trim());
      btn.className = `chip-btn${isPositive ? ' primary' : ''}`;
      btn.textContent = opt;
      btn.onclick = () => {
        const yesAll = /ко всем|all/i.test(opt);
        submitReply({ value: opt, yes_all: yesAll, abort: false }, opt);
      };
      optsEl.appendChild(btn);
    }

    if (ev.allow_custom !== false) {
      customRow.hidden = false;
      inputEl.value = '';
      sendBtn.onclick = () => {
        const val = inputEl.value;
        submitReply({ value: val, yes_all: false, abort: false }, val || '<Enter>');
      };
      inputEl.onkeydown = (ke) => {
        if (ke.key === 'Enter') {
          ke.preventDefault();
          sendBtn.click();
        }
      };
    } else {
      customRow.hidden = true;
    }

    abortBtn.onclick = () => submitReply({ value: '', abort: true }, 'Отмена');
    closeBtn.onclick = () => dlg.requestClose ? dlg.requestClose() : dlg.close('');

    dlg.onclose = () => {
      const rv = dlg.returnValue;
      dlg.returnValue = '';
      if (!settled && rv !== 'replaced') {
        submitReply({ value: '', abort: true }, 'Закрыто');
      }
    };

    dlg.showModal();
  }

  els.chatForm?.addEventListener('submit', (e) => {
    e.preventDefault();
    sendTurn(els.promptInput.value);
  });

  els.btnStop?.addEventListener('click', () => {
    state.abortCtrl?.abort();
  });

  els.promptInput?.addEventListener('input', () => {
    els.promptInput.style.height = 'auto';
    els.promptInput.style.height = `${Math.min(140, els.promptInput.scrollHeight)}px`;
  });

  els.promptInput?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      sendTurn(els.promptInput.value);
    }
  });

  document.querySelectorAll('.hint-btn').forEach((b) => {
    b.addEventListener('click', () => sendTurn(b.dataset.prompt || ''));
  });

  els.btnNewSession?.addEventListener('click', () => {
    cancelActiveTurn();
    state.sessionId = '';
    localStorage.removeItem('bf_session_id');
    els.messages.innerHTML = '';
    els.emptyState.hidden = false;
    updateMeter(0, 16384);
    renderSessionList();
    closeDrawer();
    pushUIState();
  });

  els.btnCompact?.addEventListener('click', async () => {
    if (!state.sessionId) return;
    const res = await api(`/api/sessions/${encodeURIComponent(state.sessionId)}/compact`, { method: 'POST' });
    updateMeter(res.tokens || 0, res.window || 16384);
    await loadSession(state.sessionId);
  });

  // --- Settings & SSH ---
  async function loadSettingsIntoForm() {
    const res = await api('/api/config');
    const cfg = res.config || {};
    for (const [k, v] of Object.entries(cfg)) {
      const inp = els.settingsForm.elements.namedItem(k);
      if (!inp) continue;
      if (inp.type === 'checkbox') inp.checked = Boolean(v);
      else inp.value = v ?? '';
    }
    const mcpInp = els.settingsForm.elements.namedItem('custom_mcp_json');
    if (mcpInp) {
      mcpInp.value = Array.isArray(cfg.custom_mcp) && cfg.custom_mcp.length ? JSON.stringify(cfg.custom_mcp, null, 2) : '';
    }
    els.sshPubKey.value = res.ssh_public_key || '';
    els.settingsMsg.hidden = true;
    if (cfg.cloud_base_url && cfg.cloud_key) {
      fetchCloudCatalog(true);
    }
  }

  els.settingsForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const fd = new FormData(els.settingsForm);
    const payload = { ...state.config };
    for (const [k, v] of fd.entries()) {
      if (k !== 'custom_mcp_json') payload[k] = v;
    }
    const rawMCP = String(fd.get('custom_mcp_json') || '').trim();
    if (rawMCP) {
      try {
        const parsed = JSON.parse(rawMCP);
        if (!Array.isArray(parsed)) throw new Error('must be array');
        payload.custom_mcp = parsed;
      } catch (err) {
        els.settingsMsg.textContent = `Ошибка JSON в доп. MCP: ${err.message}`;
        els.settingsMsg.hidden = false;
        return;
      }
    } else {
      payload.custom_mcp = [];
    }
    payload.confirm_destructive = Boolean(els.settingsForm.elements.namedItem('confirm_destructive').checked);
    payload.supervisor_enabled = Boolean(els.settingsForm.elements.namedItem('supervisor_enabled').checked);
    payload.supervisor_periodic = Boolean(els.settingsForm.elements.namedItem('supervisor_periodic').checked);
    payload.cloud_auto_best_free = Boolean(els.settingsForm.elements.namedItem('cloud_auto_best_free').checked);
    payload.max_agent_steps = Math.max(0, parseInt(payload.max_agent_steps ?? '0', 10) || 0);
    payload.vision_timeout_sec = Math.max(0, parseInt(payload.vision_timeout_sec ?? '0', 10) || 0);
    payload.max_concurrent_subagents = Math.max(1, parseInt(payload.max_concurrent_subagents ?? '2', 10) || 2);
    await api('/api/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    els.settingsMsg.textContent = 'Настройки сохранены.';
    els.settingsMsg.hidden = false;
    await refreshStatus();
  });

  async function triggerShizukuPermission() {
    const calledJS = window.BionicAndroid?.requestShizukuPermission?.();
    const st = await api('/api/shizuku/request', { method: 'POST' }).catch(() => ({}));
    if (els.settingsMsg) {
      els.settingsMsg.textContent = st.detail || (calledJS ? 'Запрос Shizuku отправлен.' : 'Запустите приложение Shizuku.');
      els.settingsMsg.hidden = false;
    }
    setTimeout(refreshStatus, 1000);
  }
  els.btnShizukuPerm?.addEventListener('click', triggerShizukuPermission);
  document.getElementById('btn-settings-shizuku')?.addEventListener('click', triggerShizukuPermission);

  document.getElementById('btn-keygen')?.addEventListener('click', async () => {
    const res = await api('/api/ssh/keygen', { method: 'POST' });
    els.sshPubKey.value = res.public_key || '';
    els.settingsMsg.textContent = 'Создана новая пара ключей Ed25519.';
    els.settingsMsg.hidden = false;
  });

  document.getElementById('btn-copy-key')?.addEventListener('click', async () => {
    if (!els.sshPubKey.value) return;
    await copyText(els.sshPubKey.value);
    els.settingsMsg.textContent = 'Публичный ключ скопирован в буфер.';
    els.settingsMsg.hidden = false;
  });

  document.getElementById('btn-copy-ps')?.addEventListener('click', async () => {
    const pub = els.sshPubKey.value.trim();
    if (!pub) return;
    const cmd = `$d="$HOME\\.ssh"; New-Item -ItemType Directory -Force $d | Out-Null; Add-Content -Path "$d\\authorized_keys" -Value '${pub}'`;
    await copyText(cmd);
    els.settingsMsg.textContent = 'PowerShell-команда скопирована: выполните её на ПК.';
    els.settingsMsg.hidden = false;
  });

  function renderCloudModelPicker() {
    const picker = document.getElementById('cloud-model-picker');
    const wrap = document.getElementById('cloud-picker-wrap');
    if (!picker || !wrap) return;
    const onlyFree = Boolean(document.getElementById('cloud-only-free')?.checked);
    const sortMode = document.getElementById('cloud-model-sort')?.value || 'intel';
    const q = (document.getElementById('cloud-model-search')?.value || '').trim().toLowerCase();
    let list = (state.cloudCatalog || []).filter((m) => {
      if (onlyFree && !m.free && !m.model_id.endsWith(':free') && m.model_id !== 'openrouter/free') return false;
      if (q && !m.model_id.toLowerCase().includes(q) && !(m.name || '').toLowerCase().includes(q)) return false;
      return true;
    });
    list = [...list].sort((a, b) => {
      if (sortMode === 'ctx') return (b.context_window || 0) - (a.context_window || 0);
      if (sortMode === 'provider') return a.model_id.localeCompare(b.model_id);
      const fa = (a.free || a.model_id.endsWith(':free') || a.model_id === 'openrouter/free') ? 0 : 1;
      const fb = (b.free || b.model_id.endsWith(':free') || b.model_id === 'openrouter/free') ? 0 : 1;
      if (fa !== fb) return fa - fb;
      if (sortMode === 'intel') {
        const sa = a.intelligence_score || 0;
        const sb = b.intelligence_score || 0;
        if (sa !== sb) return sb - sa;
      }
      return a.model_id.localeCompare(b.model_id);
    });
    picker.innerHTML = `<option value="">— показано ${list.length} моделей (выберите) —</option>` +
      list.map((m) => {
        const ctxK = Math.round((m.context_window || 8192) / 1024);
        const vis = m.vision ? ' · Vision' : '';
        const free = (m.free || m.model_id.endsWith(':free') || m.model_id === 'openrouter/free') ? ' [FREE]' : '';
        const ai = (m.intelligence_score > 0) ? ` [AI:${m.intelligence_score}]` : '';
        return `<option value="${escapeHTML(m.model_id)}">${escapeHTML(m.model_id)}${free}${ai} (${ctxK}K${vis})</option>`;
      }).join('');
    wrap.hidden = false;
  }

  document.getElementById('cloud-only-free')?.addEventListener('change', renderCloudModelPicker);
  document.getElementById('cloud-model-sort')?.addEventListener('change', renderCloudModelPicker);
  document.getElementById('cloud-model-search')?.addEventListener('input', renderCloudModelPicker);

  async function fetchCloudCatalog(silent = false) {
    const base = els.settingsForm.elements.namedItem('cloud_base_url')?.value || '';
    const key = els.settingsForm.elements.namedItem('cloud_key')?.value || '';
    if (!base) return;
    if (!silent) {
      els.settingsMsg.textContent = 'Загрузка списка моделей…';
      els.settingsMsg.hidden = false;
    }
    try {
      const res = await api('/api/cloud/models', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ cloud_base_url: base, cloud_key: key })
      });
      state.cloudCatalog = res.models || [];
      renderCloudModelPicker();
      const picker = document.getElementById('cloud-model-picker');
      if (picker) {
        picker.onchange = () => {
          const val = picker.value;
          if (!val) return;
          const inp = els.settingsForm.elements.namedItem('cloud_model');
          if (!inp) return;
          const existing = inp.value.split(',').map((s) => s.trim()).filter(Boolean);
          if (!existing.includes(val)) existing.push(val);
          inp.value = existing.join(', ');
        };
      }
      if (!silent) {
        els.settingsMsg.textContent = `Загружено моделей: ${state.cloudCatalog.length}. Фильтруйте (:free / провайдер), выберите нужные и нажмите «Сохранить».`;
      }
    } catch (err) {
      if (!silent) {
        els.settingsMsg.textContent = `Ошибка загрузки моделей: ${err.message}`;
      }
    }
  }

  document.getElementById('btn-fetch-cloud-models')?.addEventListener('click', () => fetchCloudCatalog(false));

  document.getElementById('btn-test-ssh')?.addEventListener('click', async () => {
    els.settingsMsg.textContent = 'Проверка SSH соединения с ПК…';
    els.settingsMsg.hidden = false;
    try {
      const res = await api('/api/ssh/test', { method: 'POST' });
      els.settingsMsg.textContent = res.ok ? `SSH подключён: ${res.output}` : `SSH ошибка: ${res.output}`;
    } catch (err) {
      els.settingsMsg.textContent = `Ошибка теста SSH: ${err.message}`;
    }
  });

  // --- Knowledge RAG Manager ---
  async function refreshKnowledge() {
    const data = await api('/api/knowledge');
    els.knowledgeList.innerHTML = '';
    const items = data.items || [];
    if (!items.length) {
      els.knowledgeList.innerHTML = '<li class="pill">Память пока пуста. Агент сохраняет сюда уроки автоматически через memory_save.</li>';
      return;
    }
    for (const it of items) {
      const li = document.createElement('li');
      li.className = 'knowledge-item';
      li.innerHTML = `
        <div class="knowledge-head">
          <strong>[${escapeHTML(it.kind)}] ${escapeHTML(it.title)}</strong>
          <button type="button" class="del-btn" aria-label="Удалить запись">✕</button>
        </div>
        <div style="font-size:0.82rem;color:var(--fg-muted)">${escapeHTML(it.content)}</div>
      `;
      li.querySelector('.del-btn').onclick = async () => {
        await api(`/api/knowledge?id=${encodeURIComponent(it.id)}`, { method: 'DELETE' });
        await refreshKnowledge();
      };
      els.knowledgeList.appendChild(li);
    }
  }

  els.memoryAddForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const fd = new FormData(els.memoryAddForm);
    await api('/api/knowledge', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        kind: fd.get('kind'),
        title: fd.get('title'),
        content: fd.get('content'),
        project: state.config?.workspace_dir || ''
      })
    });
    els.memoryAddForm.reset();
    await refreshKnowledge();
  });

  // --- About, README, Help ---
  async function loadAbout() {
    const a = await api('/api/about');
    document.getElementById('about-body').innerHTML = `
      <p><strong>${escapeHTML(a.app_name)}</strong> v${escapeHTML(a.version)} (code ${a.version_code}, ${escapeHTML(a.build_variant)})</p>
      <p><strong>Package ID:</strong> <code>${escapeHTML(a.package_id)}</code></p>
      <p><strong>Назначение:</strong> ${escapeHTML(a.purpose)}</p>
      <h3>Источники данных и интеграции</h3>
      <ul>${(a.data_sources || []).map((x) => `<li>${escapeHTML(x)}</li>`).join('')}</ul>
      <h3>Разрешения Android</h3>
      <ul>${(a.permissions || []).map((x) => `<li><code>${escapeHTML(x)}</code></li>`).join('')}</ul>
      <h3>Живая диагностика узлов</h3>
      <pre class="doc-pre" role="region" aria-label="Диагностика" tabindex="0">${escapeHTML(JSON.stringify(a.runtime_status, null, 2))}</pre>
    `;
  }

  async function loadDocs(kind) {
    const d = await api('/api/docs');
    if (kind === 'readme') {
      document.getElementById('readme-body').textContent = d.readme || '';
    } else {
      document.getElementById('help-body').innerHTML = d.help_html || '';
    }
  }

  // --- Built-in Diagnostics & Telemetry ---
  let lastClientError = '';
  function sendDiagLog(level, message) {
    if (level === 'error') lastClientError = String(message);
    fetch('/api/diag/log', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source: 'webview', level, message: String(message) })
    }).catch(() => {});
  }

  function pushUIState() {
    const openDialogs = [...document.querySelectorAll('dialog[open]')].map((d) => d.id);
    const pills = [els.pillPC?.textContent, els.pillPhone?.textContent, els.pillMCP?.textContent, els.pillWS?.textContent].filter(Boolean);
    const visibleTail = [...document.querySelectorAll('#messages .msg')].slice(-4).map((el) => {
      const role = el.querySelector('.msg-role span')?.textContent || '';
      const txt = (el.querySelector('.msg-body')?.textContent || '').trim().slice(0, 140);
      return `${role}: ${txt}`;
    });
    fetch('/api/diag/ui-state', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        ui_state: {
          title: document.title,
          session_id: state.sessionId,
          model: els.modelSelect?.value || '',
          streaming: state.streaming,
          open_dialogs: openDialogs,
          viewport: `${window.innerWidth}x${window.innerHeight}`,
          attached_count: state.images.length,
          pills,
          last_error: lastClientError,
          visible_tail: visibleTail
        }
      })
    }).catch(() => {});
  }

  async function loadDiag() {
    const snap = await api('/api/diag/snapshot');
    const sc = snap.screen || {};
    const ui = snap.ui_state || {};
    document.getElementById('diag-meta').innerHTML = `
      <p><strong>Версия:</strong> ${escapeHTML(snap.app)} v${escapeHTML(snap.version)} (${escapeHTML(snap.build_variant)})</p>
      <p><strong>Экран / PixelCopy:</strong> ${sc.has_screenshot ? `готов (${sc.bytes} Б, trigger: ${escapeHTML(sc.trigger || '—')})` : 'пока нет снимка'}</p>
      <p><strong>UI Viewport:</strong> ${escapeHTML(ui.viewport || '—')} | <strong>Вложений:</strong> ${ui.attached_count || 0}</p>
      <p style="font-size:0.78rem;color:var(--fg-muted)">API для ассистента: <code>127.0.0.1:8790/api/diag/snapshot</code> и <code>/api/diag/screen.png</code></p>
    `;
    const lines = (snap.recent_logs || []).map((e) => `${e.time} [${e.source}/${e.level}] ${e.message}`);
    document.getElementById('diag-logs').textContent = lines.length ? lines.join('\n') : 'Логи пока пусты.';
  }

  document.getElementById('btn-refresh-diag')?.addEventListener('click', loadDiag);
  document.getElementById('btn-capture-now')?.addEventListener('click', () => {
    window.BionicAndroid?.captureSnapshot?.('manual_diag');
    setTimeout(loadDiag, 450);
  });

  window.addEventListener('error', (e) => {
    sendDiagLog('error', `JS error: ${e.message} @ ${e.filename}:${e.lineno}`);
  });
  window.addEventListener('unhandledrejection', (e) => {
    sendDiagLog('error', `Promise rejection: ${e.reason?.message || e.reason}`);
  });
  const origConsoleErr = console.error.bind(console);
  console.error = (...args) => {
    origConsoleErr(...args);
    sendDiagLog('error', args.map((a) => String(a)).join(' '));
  };

  // Lock document scroll position when virtual keyboard opens/closes without yanking chat scroll
  window.visualViewport?.addEventListener('resize', () => {
    window.scrollTo(0, 0);
    updateScrollFab();
  });

  // Offline popover fallback for older WebViews lacking native Popover API
  if (!Object.hasOwn(HTMLElement.prototype, 'popover') && els.nodesPopover) {
    document.querySelectorAll('[popovertarget="nodes-popover"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const act = btn.getAttribute('popovertargetaction');
        if (act === 'hide') els.nodesPopover.classList.remove(':popover-open');
        else els.nodesPopover.classList.toggle(':popover-open');
      });
    });
  }

  // Boot
  refreshStatus().then(pushUIState);
  refreshSessions().then(pushUIState);
  setInterval(() => {
    refreshStatus();
    pushUIState();
  }, 15000);
})();
