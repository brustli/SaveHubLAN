(() => {
  'use strict';

  const i18n = window.SaveHubI18n;
  const t = (k, vars) => (i18n ? i18n.t(k, vars) : k);

  const STORAGE_BASES_KEY = 'savehub_lan_downloaded_bases_v1';
  const STORAGE_TOKEN_KEY = 'savehub_lan_auth_token_v1';
  const STORAGE_AUTOCLEAN_KEY = 'savehub_lan_autoclean_export_v1';
  const CLOUD_PREFIX = '00_云端最新_';
  const IDB_NAME = 'savehub_lan_fs_v1';
  const IDB_STORE = 'handles';
  const IDB_DIR_KEY = 'sync_dir';

  function isCloudDownloadFilename(name) {
    if (!name) return false;
    if (name.startsWith(CLOUD_PREFIX)) return true;
    // Also recognize legacy SaveHub download filenames: <name>_<16hex>_revN(_flat)?.zip
    return /_[0-9A-Fa-f]{16}_rev\d+(_flat)?\.zip$/i.test(name);
  }

  function isAutoCleanExportsEnabled() {
    return localStorage.getItem(STORAGE_AUTOCLEAN_KEY) === '1';
  }

  function setAutoCleanExportsEnabled(enabled) {
    localStorage.setItem(STORAGE_AUTOCLEAN_KEY, enabled ? '1' : '0');
  }

  function shortDeviceTag(dev) {
    const d = (dev || '').toLowerCase();
    if (d.includes('deck') || d.includes('steamos')) return 'Deck';
    if (d.includes('android') || d.includes('phone')) return 'Android';
    if (d === 'pc' || d.includes('win')) return 'PC';
    return d ? d.replace(/[^a-zA-Z0-9_-]+/g, '') : 'Cloud';
  }

  function formatCompactTimeTag(iso) {
    const d = iso ? new Date(iso) : new Date();
    const ok = !Number.isNaN(d.getTime()) && d.getFullYear() >= 1980 ? d : new Date();
    const pad = (n) => String(n).padStart(2, '0');
    return `${pad(ok.getMonth() + 1)}${pad(ok.getDate())}-${pad(ok.getHours())}${pad(ok.getMinutes())}`;
  }

  function buildCloudDownloadFilename(g, format) {
    const safeName = effectiveName(g).replace(/[\\/:*?"<>|]+/g, '_').replace(/^[ ._]+|[ ._]+$/g, '');
    const timeTag = formatCompactTimeTag(g.updated_at);
    const devTag = shortDeviceTag(g.source_device);
    const suffix = format === 'flat' ? '_flat.zip' : '.zip';
    if (!safeName || safeName.toUpperCase() === g.title_id.toUpperCase()) {
      return `${CLOUD_PREFIX}rev${g.revision}_${timeTag}_${devTag}_${g.title_id}${suffix}`;
    }
    return `${CLOUD_PREFIX}${safeName}_rev${g.revision}_${timeTag}_${devTag}_${g.title_id}${suffix}`;
  }

  async function cleanupOldCloudDownloadsInBoundDir(titleID, keepFilename) {
    if (!state.boundDirHandle || !titleID) return 0;
    const upperTID = titleID.toUpperCase();
    const toRemove = [];
    try {
      for await (const entry of state.boundDirHandle.values()) {
        if (entry.kind !== 'file' || entry.name === keepFilename) continue;
        if (isCloudDownloadFilename(entry.name) && entry.name.toUpperCase().includes(upperTID)) {
          toRemove.push(entry.name);
        }
      }
      let removed = 0;
      for (const fname of toRemove) {
        try {
          await state.boundDirHandle.removeEntry(fname);
          removed++;
        } catch {}
      }
      return removed;
    } catch {
      return 0;
    }
  }

  async function removeBoundDirFile(filename) {
    if (!state.boundDirHandle || !filename) return false;
    try {
      const ok = await ensureDirPermission(state.boundDirHandle, true);
      if (!ok) return false;
      await state.boundDirHandle.removeEntry(filename);
      return true;
    } catch {
      return false;
    }
  }

  const state = {
    health: null,
    games: [],
    includeIgnored: false,
    includeArchived: false,
    searchQuery: '',
    activeCardUploadGame: null,
    pendingConfirmUpload: null,
    renameTargetGame: null,
    sse: null,
    sseState: 'connecting',
    openDropdownKey: null,
    boundDirHandle: null,
    boundDirGranted: false,
    activities: [],
    activityFilter: 'all',
    activityUnread: 0,
    activityOpen: false,
    backupStatus: null,
  };

  // --- IndexedDB Directory Handle Persistence ---
  function openHandleDB() {
    return new Promise((resolve, reject) => {
      if (!('indexedDB' in window)) return reject(new Error('no indexedDB'));
      const req = indexedDB.open(IDB_NAME, 1);
      req.onupgradeneeded = () => req.result.createObjectStore(IDB_STORE);
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error);
    });
  }

  async function saveDirHandle(handle) {
    try {
      const db = await openHandleDB();
      await new Promise((res, rej) => {
        const tx = db.transaction(IDB_STORE, 'readwrite');
        tx.objectStore(IDB_STORE).put(handle, IDB_DIR_KEY);
        tx.oncomplete = () => res();
        tx.onerror = () => rej(tx.error);
      });
    } catch {}
  }

  async function loadDirHandle() {
    try {
      const db = await openHandleDB();
      return await new Promise((res, rej) => {
        const tx = db.transaction(IDB_STORE, 'readonly');
        const req = tx.objectStore(IDB_STORE).get(IDB_DIR_KEY);
        req.onsuccess = () => res(req.result || null);
        req.onerror = () => rej(req.error);
      });
    } catch {
      return null;
    }
  }

  async function clearDirHandle() {
    state.boundDirHandle = null;
    state.boundDirGranted = false;
    try {
      const db = await openHandleDB();
      await new Promise((res) => {
        const tx = db.transaction(IDB_STORE, 'readwrite');
        tx.objectStore(IDB_STORE).delete(IDB_DIR_KEY);
        tx.oncomplete = () => res();
        tx.onerror = () => res();
      });
    } catch {}
    renderBoundDirBar();
  }

  async function ensureDirPermission(handle, interactive) {
    if (!handle) return false;
    try {
      const opts = { mode: 'readwrite' };
      if ((await handle.queryPermission(opts)) === 'granted') {
        state.boundDirGranted = true;
        return true;
      }
      if (interactive) {
        if ((await handle.requestPermission(opts)) === 'granted') {
          state.boundDirGranted = true;
          return true;
        }
      }
    } catch {}
    state.boundDirGranted = false;
    return false;
  }

  async function listZipFilesInBoundDir(interactive = true) {
    if (!state.boundDirHandle) return [];
    const ok = await ensureDirPermission(state.boundDirHandle, interactive);
    renderBoundDirBar();
    if (!ok) return null;
    const files = [];
    for await (const entry of state.boundDirHandle.values()) {
      if (entry.kind === 'file' && entry.name.toLowerCase().endsWith('.zip')) {
        try {
          const f = await entry.getFile();
          files.push({ name: entry.name, file: f, size: f.size, lastModified: f.lastModified });
        } catch {}
      }
    }
    files.sort((a, b) => b.lastModified - a.lastModified);
    return files;
  }

  function renderBoundDirBar() {
    const bar = $('boundDirBar');
    if (!state.boundDirHandle) {
      bar.classList.add('hidden');
      $('btnBindDir').textContent = t('btn_bind_dir');
      return;
    }
    bar.classList.remove('hidden');
    $('boundDirName').textContent = state.boundDirHandle.name || 'SyncDir';
    if (state.boundDirGranted) {
      $('boundDirBadge').className = 'badge badge-synced';
      $('boundDirBadge').textContent = t('bound_ready_badge');
      $('boundDirHint').textContent = t('bound_ready_hint');
      $('btnScanBoundDir').textContent = t('bound_scan_btn');
    } else {
      $('boundDirBadge').className = 'badge badge-conflict';
      $('boundDirBadge').textContent = t('bound_locked_badge');
      $('boundDirHint').textContent = t('bound_locked_hint');
      $('btnScanBoundDir').textContent = t('bound_unlock_btn');
    }
    $('btnBindDir').textContent = `📂 ${state.boundDirHandle.name || 'SyncDir'}`;
  }

  // --- Helpers ---
  const $ = (id) => document.getElementById(id);

  function getAuthToken() {
    return localStorage.getItem(STORAGE_TOKEN_KEY) || '';
  }

  function setAuthToken(tok) {
    if (tok) {
      localStorage.setItem(STORAGE_TOKEN_KEY, tok);
      document.cookie = `savehub_token=${encodeURIComponent(tok)}; path=/; SameSite=Lax`;
    } else {
      localStorage.removeItem(STORAGE_TOKEN_KEY);
      document.cookie = 'savehub_token=; path=/; Max-Age=0';
    }
  }

  function loadDownloadedBases() {
    try {
      return JSON.parse(localStorage.getItem(STORAGE_BASES_KEY) || '{}');
    } catch {
      return {};
    }
  }

  function saveDownloadedBase(platform, titleID, revision, contentHash) {
    const map = loadDownloadedBases();
    map[`${platform}:${titleID}`] = {
      revision,
      content_hash: contentHash,
      downloaded_at: new Date().toISOString(),
    };
    localStorage.setItem(STORAGE_BASES_KEY, JSON.stringify(map));
  }

  function getDownloadedBase(platform, titleID) {
    const map = loadDownloadedBases();
    return map[`${platform}:${titleID}`] || null;
  }

  function getFlatBaseHashMap() {
    const map = loadDownloadedBases();
    const out = {};
    for (const [k, v] of Object.entries(map)) {
      if (v && v.content_hash) out[k] = v.content_hash;
    }
    return out;
  }

  async function apiFetch(url, options = {}) {
    const headers = new Headers(options.headers || {});
    const tok = getAuthToken();
    if (tok) headers.set('Authorization', `Bearer ${tok}`);
    const resp = await fetch(url, { ...options, headers });
    const ct = resp.headers.get('content-type') || '';
    const data = ct.includes('application/json') ? await resp.json() : null;
    if (resp.status === 401) {
      $('authCard').classList.remove('hidden');
      throw Object.assign(new Error((data && data.error) || '需要访问令牌'), { status: 401, data });
    }
    return { resp, data };
  }

  function toast(msg, kind = 'ok') {
    const el = document.createElement('div');
    el.className = `toast toast-${kind}`;
    el.textContent = msg;
    $('toastStack').appendChild(el);
    setTimeout(() => {
      el.style.opacity = '0';
      el.style.transition = 'opacity 0.25s';
      setTimeout(() => el.remove(), 260);
    }, 4200);
  }

  function escapeHtml(s) {
    return String(s ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    let v = bytes;
    let i = 0;
    while (v >= 1024 && i < units.length - 1) {
      v /= 1024;
      i++;
    }
    return `${v.toFixed(i === 0 ? 0 : 2)} ${units[i]}`;
  }

  function formatRelative(iso) {
    if (!iso) return t('time_unknown');
    const d = new Date(iso);
    const diffSec = Math.floor((Date.now() - d.getTime()) / 1000);
    if (diffSec < 10) return t('time_just_now');
    if (diffSec < 60) return t('time_sec_ago', { n: diffSec });
    const min = Math.floor(diffSec / 60);
    if (min < 60) return t('time_min_ago', { n: min });
    const hr = Math.floor(min / 60);
    if (hr < 24) return t('time_hr_ago', { n: hr });
    const day = Math.floor(hr / 24);
    if (day < 30) return t('time_day_ago', { n: day });
    return formatExact(iso);
  }

  function formatExact(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime()) || d.getFullYear() < 1980) return '-';
    const locale = i18n && i18n.getLang() === 'en' ? 'en-US' : 'zh-CN';
    return d.toLocaleString(locale, { hour12: false });
  }

  function deviceBadge(dev) {
    const d = (dev || 'unknown').toLowerCase();
    if (d.includes('android') || d.includes('phone')) return { label: 'Android', cls: 'badge-dev-android' };
    if (d.includes('deck') || d.includes('steamos')) return { label: 'Steam Deck', cls: 'badge-dev-deck' };
    if (d === 'pc' || d.includes('win')) return { label: 'Windows PC', cls: 'badge-dev-pc' };
    return { label: dev || 'Web', cls: 'badge-dev-other' };
  }

  function effectiveName(g) {
    if (g.custom_alias) return g.custom_alias;
    if (i18n && i18n.getLang() === 'en' && g.english_name) return g.english_name;
    return g.display_name || g.english_name || g.title_id;
  }

  function noteLabel(note) {
    const keyMap = {
      replaced_by_upload: 'note_replaced_by_upload',
      force_overwrite: 'note_force_overwrite',
      pre_rollback: 'note_pre_rollback',
      conflict_discarded: 'note_conflict_discarded',
      replaced_by_conflict: 'note_replaced_by_conflict',
    };
    return keyMap[note] ? t(keyMap[note]) : (note || t('note_default'));
  }

  // --- Modal & Drawer Management ---
  function openModal(id) {
    closeAllModals();
    $('modalBackdrop').classList.remove('hidden');
    $(id).classList.remove('hidden');
  }

  function closeAllModals() {
    $('modalBackdrop').classList.add('hidden');
    document.querySelectorAll('.modal, .drawer').forEach((m) => m.classList.add('hidden'));
    state.activityOpen = false;
    stopPairingCountdown();
  }

  document.addEventListener('click', (e) => {
    if (e.target.matches('[data-close]') || e.target.id === 'modalBackdrop') {
      closeAllModals();
    }
    if (!e.target.closest('.menu-wrap')) {
      closeDropdowns();
    }
  });

  function closeDropdowns() {
    state.openDropdownKey = null;
    document.querySelectorAll('.dropdown').forEach((d) => d.classList.add('hidden'));
  }

  // --- Data Loading & SSE ---
  async function loadHealth() {
    try {
      const { data } = await apiFetch('/api/health');
      $('authCard').classList.add('hidden');
      state.health = data;
      renderHealth();
    } catch (err) {
      if (err.status !== 401) {
        state.sseState = 'error';
        $('sseDot').className = 'dot dot-warn';
        $('sseText').textContent = t('sse_error');
      }
    }
  }

  async function loadGames() {
    try {
      const qs = `?include_ignored=${state.includeIgnored}&include_archived=${state.includeArchived}`;
      const { data } = await apiFetch('/api/games' + qs);
      state.games = data.games || [];
      renderGames();
      renderConflictBanner();
    } catch (err) {
      if (err.status !== 401) {
        toast('加载游戏列表失败：' + err.message, 'err');
      }
    }
  }

  function renderSSEStatus() {
    const map = {
      connecting: ['dot dot-muted', t('sse_connecting')],
      connected: ['dot dot-ok', t('sse_connected')],
      reconnecting: ['dot dot-warn', t('sse_reconnecting')],
      error: ['dot dot-warn', t('sse_error')],
    };
    const [cls, text] = map[state.sseState] || map.connecting;
    $('sseDot').className = cls;
    $('sseText').textContent = text;
  }

  function routeBadgeHtml(route) {
    const r = (route || 'lan').toLowerCase();
    const cls = r === 'tailscale' ? 'route-tailscale' : r === 'local' ? 'route-local' : 'route-lan';
    const ico = r === 'tailscale' ? '🌐 ' : r === 'local' ? '💻 ' : '🏠 ';
    const label = t(`dev_route_${r}`) || route;
    return `<span class="route-pill ${cls}">${ico}${escapeHtml(label)}</span>`;
  }

  function deviceIcon(d) {
    const name = (d.device_name || '').toLowerCase();
    if (d.role === 'server') return '🖥️';
    if (d.role === 'agent' || name.includes('deck')) return '🎮';
    if (name.includes('android') || (d.os || '').toLowerCase() === 'android') return '📱';
    return '💻';
  }

  function renderDevices() {
    const h = state.health;
    const strip = $('devicesStrip');
    if (!h || !Array.isArray(h.devices) || h.devices.length === 0) {
      strip.classList.add('hidden');
      return;
    }
    strip.classList.remove('hidden');
    const targetVer = (h.agent_meta && h.agent_meta.server_version) || h.version || '';

    strip.innerHTML = `
      <div class="devices-strip-head">
        <div class="devices-strip-title">
          <span>📡 ${escapeHtml(t('devices_title'))}</span>
          <span class="badge badge-rev mono">${h.devices.length}</span>
        </div>
        <span class="muted small">${escapeHtml(t('devices_subtitle'))}</span>
      </div>
      <div class="devices-grid">
        ${h.devices.map((d) => {
          const isAgent = d.role === 'agent';
          const isServer = d.role === 'server';
          const dotCls = d.eden_running ? 'dot-warn' : d.online ? 'dot-ok' : 'dot-muted';
          const cardCls = d.eden_running ? 'is-playing' : d.online ? 'is-online' : '';
          const statusLabel = d.eden_running
            ? t('dev_playing')
            : d.online
              ? (d.role === 'client' ? t('dev_recent') : t('dev_online'))
              : t('dev_offline');
          const roleLabel = isServer ? t('dev_role_server') : isAgent ? t('dev_role_agent') : t('dev_role_client');
          const verHtml = d.version ? `<span class="badge badge-rev mono">v${escapeHtml(d.version)}</span>` : '';
          const routeHtml = d.active_route ? routeBadgeHtml(d.active_route) : '';
          const rightInfo = isAgent && d.synced_games > 0
            ? t('dev_games_count', { n: d.synced_games })
            : (d.last_seen_at && !isServer ? formatRelative(d.last_seen_at) : roleLabel);
          const showUpdateBtn = isAgent && d.online && d.update_available && h.deck_agent_built;

          return `
            <div class="device-card ${cardCls}">
              <div class="device-card-top">
                <div class="device-name-wrap">
                  <span class="dot ${dotCls}"></span>
                  <span>${deviceIcon(d)} ${escapeHtml(d.device_name)}</span>
                </div>
                <span class="badge ${d.eden_running ? 'badge-conflict' : d.online ? 'badge-synced' : 'badge-ignored'}">${escapeHtml(statusLabel)}</span>
              </div>
              <div class="device-meta">
                <span class="badge badge-dev-other">${escapeHtml(roleLabel)}</span>
                ${verHtml}
                ${routeHtml}
              </div>
              <div class="device-foot">
                <span title="${escapeHtml(formatExact(d.last_seen_at))}">${escapeHtml(rightInfo)}</span>
                ${showUpdateBtn
                  ? `<button type="button" class="btn btn-warning btn-sm" style="min-height:26px;padding:2px 9px;font-size:0.75rem;" data-trigger-deck-update>${escapeHtml(t('dev_update_btn', { ver: targetVer }))}</button>`
                  : (isAgent && d.online && !d.update_available && h.deck_agent_built ? `<span class="small" style="color:#34d399;">✓ ${escapeHtml(t('dev_up_to_date'))}</span>` : '')}
              </div>
            </div>
          `;
        }).join('')}
      </div>
    `;

    strip.querySelectorAll('[data-trigger-deck-update]').forEach((btn) => {
      btn.addEventListener('click', () => triggerRemoteDeckUpdate(btn));
    });
  }

  function renderHealth() {
    const h = state.health;
    if (!h) return;

    const deck = h.deck_agent || {};
    const deckPill = $('deckPill');
    if (deck.online) {
      deckPill.className = 'status-pill ' + (deck.eden_running ? 'pill-warn' : 'pill-ok');
      $('deckPillText').textContent = deck.eden_running
        ? t('deck_pill_playing')
        : t('deck_pill_online', { sec: deck.ago_seconds });
    } else {
      deckPill.className = 'status-pill pill-muted';
      $('deckPillText').textContent = t('deck_pill_offline');
    }

    const pc = h.pc_watcher || {};
    const pcPill = $('pcPill');
    if (pc.mode === 'vault_only') {
      pcPill.className = 'status-pill pill-info hide-xs';
      $('pcPillText').textContent = t('pc_pill_vault_only');
    } else if (pc.mode === 'eden_running') {
      pcPill.className = 'status-pill pill-warn hide-xs';
      $('pcPillText').textContent = t('pc_pill_running');
    } else if (pc.mode === 'paused') {
      pcPill.className = 'status-pill pill-muted hide-xs';
      $('pcPillText').textContent = t('pc_pill_paused');
    } else {
      pcPill.className = 'status-pill pill-ok hide-xs';
      $('pcPillText').textContent = t('pc_pill_watching');
    }

    renderSSEStatus();
    renderDevices();
  }

  function renderConflictBanner() {
    const conflicts = state.games.filter((g) => g.status === 'conflict' || g.conflict_count > 0);
    const banner = $('conflictBanner');
    if (conflicts.length === 0) {
      banner.classList.add('hidden');
      return;
    }
    banner.classList.remove('hidden');
    const sep = i18n && i18n.getLang() === 'en' ? ', ' : '、';
    const names = conflicts.map((g) => effectiveName(g)).join(sep);
    $('conflictBannerText').textContent = t('conflict_banner_text', { count: conflicts.length, names });
    $('btnOpenFirstConflict').onclick = () => openConflictModal(conflicts[0]);
  }

  function renderGames() {
    const q = state.searchQuery.trim().toLowerCase();
    const list = state.games.filter((g) => {
      if (!q) return true;
      return (
        (g.title_id || '').toLowerCase().includes(q) ||
        (g.display_name || '').toLowerCase().includes(q) ||
        (g.english_name || '').toLowerCase().includes(q) ||
        (g.custom_alias || '').toLowerCase().includes(q)
      );
    });

    const grid = $('gamesGrid');
    const empty = $('emptyState');
    if (list.length === 0) {
      grid.innerHTML = '';
      empty.classList.remove('hidden');
      return;
    }
    empty.classList.add('hidden');

    grid.innerHTML = list.map((g) => {
      const name = effectiveName(g);
      const subName = (i18n && i18n.getLang() === 'en') ? (g.display_name && g.display_name !== name ? g.display_name : '') : (g.english_name && g.english_name !== name ? g.english_name : '');
      const dev = deviceBadge(g.source_device);
      const isConflict = g.status === 'conflict' || g.conflict_count > 0;
      const isMuted = g.ignored || g.archived;
      const key = `${g.platform}/${g.title_id}`;
      const localBase = getDownloadedBase(g.platform, g.title_id);
      const localHint = localBase && localBase.revision ? t('card_local_hint', { rev: localBase.revision }) : '';

      return `
        <article class="game-card ${isConflict ? 'is-conflict' : ''} ${isMuted ? 'is-muted' : ''}" data-key="${escapeHtml(key)}">
          <div class="card-head">
            <div>
              <div class="game-title">${escapeHtml(name)}</div>
              ${subName ? `<div class="game-en">${escapeHtml(subName)}</div>` : ''}
              <span class="tid-chip mono" data-copy-tid="${escapeHtml(g.title_id)}" title="${escapeHtml(t('copy_tid_title'))}">${escapeHtml(g.title_id)}</span>
            </div>
            <div class="menu-wrap">
              <button class="menu-btn" data-menu-btn="${escapeHtml(key)}" aria-label="More">⋯</button>
              <div class="dropdown hidden" data-menu-panel="${escapeHtml(key)}">
                <button data-act="rename" data-key="${escapeHtml(key)}">${escapeHtml(t('menu_rename'))}</button>
                <button data-act="download-flat" data-key="${escapeHtml(key)}">${escapeHtml(t('menu_download_flat'))}</button>
                <button data-act="toggle-ignore" data-key="${escapeHtml(key)}">${escapeHtml(g.ignored ? t('menu_unignore') : t('menu_ignore'))}</button>
                <button data-act="toggle-archive" data-key="${escapeHtml(key)}">${escapeHtml(g.archived ? t('menu_unarchive') : t('menu_archive'))}</button>
                <button class="danger" data-act="delete" data-key="${escapeHtml(key)}">${escapeHtml(t('menu_delete'))}</button>
              </div>
            </div>
          </div>

          <div class="badges">
            <span class="badge badge-rev mono">rev${g.revision}</span>
            <span class="badge ${dev.cls}">${escapeHtml(dev.label)}</span>
            ${isConflict
              ? `<span class="badge badge-conflict" data-act="resolve" data-key="${escapeHtml(key)}">${escapeHtml(t('card_conflict', { n: g.conflict_count || 1 }))}</span>`
              : `<span class="badge badge-synced">${escapeHtml(t('card_synced'))}</span>`}
            ${g.ignored ? `<span class="badge badge-ignored">${escapeHtml(t('card_ignored'))}</span>` : ''}
            ${g.archived ? `<span class="badge badge-archived">${escapeHtml(t('card_archived'))}</span>` : ''}
          </div>

          <div class="meta-row">
            <span title="${escapeHtml(formatExact(g.updated_at))}">🕒 ${escapeHtml(formatRelative(g.updated_at))}${escapeHtml(localHint)}</span>
            <span class="mono">${escapeHtml(t('card_files_meta', { n: g.file_count || 0, size: formatBytes(g.total_bytes) }))}</span>
          </div>

          <div class="card-actions">
            <button class="btn btn-primary" data-act="download" data-key="${escapeHtml(key)}" ${g.revision === 0 ? 'disabled' : ''}>${escapeHtml(t('card_btn_download'))}</button>
            <button class="btn btn-secondary" data-act="upload" data-key="${escapeHtml(key)}">${escapeHtml(t('card_btn_upload'))}</button>
            <button class="btn btn-secondary" data-act="history" data-key="${escapeHtml(key)}">${escapeHtml(t('card_btn_history'))}</button>
          </div>
        </article>
      `;
    }).join('');
  }

  function findGameByKey(key) {
    const [platform, title_id] = key.split('/');
    return state.games.find((g) => g.platform === platform && g.title_id === title_id);
  }

  // --- Card Actions ---
  $('gamesGrid').addEventListener('click', async (e) => {
    const copyTid = e.target.closest('[data-copy-tid]');
    if (copyTid) {
      await copyText(copyTid.dataset.copyTid, '已复制 TitleID：' + copyTid.dataset.copyTid);
      return;
    }
    const menuBtn = e.target.closest('[data-menu-btn]');
    if (menuBtn) {
      e.stopPropagation();
      const key = menuBtn.dataset.menuBtn;
      const wasOpen = state.openDropdownKey === key;
      closeDropdowns();
      if (!wasOpen) {
        state.openDropdownKey = key;
        const panel = document.querySelector(`[data-menu-panel="${CSS.escape(key)}"]`);
        if (panel) panel.classList.remove('hidden');
      }
      return;
    }

    const actBtn = e.target.closest('[data-act]');
    if (!actBtn) return;
    const act = actBtn.dataset.act;
    const g = findGameByKey(actBtn.dataset.key);
    if (!g) return;
    closeDropdowns();

    switch (act) {
      case 'download':
        triggerDownload(g, 'eden_android');
        break;
      case 'download-flat':
        triggerDownload(g, 'flat');
        break;
      case 'upload':
        state.activeCardUploadGame = g;
        if (state.boundDirHandle) {
          openBoundPickModalForGame(g);
        } else {
          $('cardUploadInput').value = '';
          $('cardUploadInput').click();
        }
        break;
      case 'history':
        openHistoryModal(g);
        break;
      case 'resolve':
        openConflictModal(g);
        break;
      case 'rename':
        openRenameModal(g);
        break;
      case 'toggle-ignore':
        await patchGame(g, { ignored: !g.ignored }, g.ignored ? '已恢复自动同步' : '已设为忽略自动同步');
        break;
      case 'toggle-archive':
        await patchGame(g, { archived: !g.archived }, g.archived ? '已取消归档' : '已归档隐藏');
        break;
      case 'delete':
        await confirmDeleteGame(g);
        break;
    }
  });

  async function triggerDownload(g, format) {
    // Record version baseline in Android browser localStorage so future uploads detect conflicts accurately!
    if (g.content_hash) {
      saveDownloadedBase(g.platform, g.title_id, g.revision, g.content_hash);
    }
    const tok = getAuthToken();
    const tokParam = tok ? `&token=${encodeURIComponent(tok)}` : '';
    const url = `/api/games/${g.platform}/${g.title_id}/download?format=${format}${tokParam}`;

    // If a local sync directory is bound via File System Access API, write straight into it
    // using top-pinned cloud naming and clean up older cloud downloads for the same game!
    if (state.boundDirHandle) {
      const ok = await ensureDirPermission(state.boundDirHandle, true);
      renderBoundDirBar();
      if (ok) {
        try {
          toast(`正在写入 ${state.boundDirHandle.name}...`, 'ok');
          const headers = new Headers();
          if (tok) headers.set('Authorization', `Bearer ${tok}`);
          const resp = await fetch(url, { headers });
          if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
          const blob = await resp.blob();
          const safeName = buildCloudDownloadFilename(g, format);
          const fh = await state.boundDirHandle.getFileHandle(safeName, { create: true });
          const writable = await fh.createWritable();
          await writable.write(blob);
          await writable.close();
          const cleaned = await cleanupOldCloudDownloadsInBoundDir(g.title_id, safeName);
          const cleanNote = cleaned > 0 ? `（已自动清理 ${cleaned} 份旧云端包）` : '';
          toast(`已保存：${safeName}${cleanNote}`, 'ok');
          renderGames();
          if (!$('boundDirList').classList.contains('hidden')) {
            scanAndRenderBoundDir();
          }
          return;
        } catch (err) {
          toast(`直写绑定目录失败（${err.message}），已自动回退为浏览器常规下载`, 'warn');
        }
      }
    }

    const a = document.createElement('a');
    a.href = url;
    a.download = '';
    document.body.appendChild(a);
    a.click();
    a.remove();
    toast(
      format === 'eden_android'
        ? `开始下载 ${effectiveName(g)} rev${g.revision}（含 ${g.title_id}/ 目录，适配手机 Eden 直接导入）`
        : `开始下载 ${effectiveName(g)} rev${g.revision}（无壳平铺包）`,
      'ok'
    );
    renderGames();
  }

  async function handleAutoUploadFiles(fileList) {
    const files = Array.from(fileList || []).filter((f) => f && f.name.toLowerCase().endsWith('.zip'));
    if (files.length === 0) return;
    if (files.length === 1) {
      await handleAutoUploadFile(files[0]);
      return;
    }
    toast(`开始批量导入 ${files.length} 个 ZIP 存档...`, 'ok');
    let okCount = 0;
    let conflictCount = 0;
    let failCount = 0;
    for (let i = 0; i < files.length; i++) {
      const f = files[i];
      const fd = new FormData();
      fd.append('file', f);
      fd.append('source_device', 'android');
      fd.append('base_hashes', JSON.stringify(getFlatBaseHashMap()));
      try {
        const { resp, data } = await apiFetch('/api/upload/auto', { method: 'POST', body: fd });
        if (resp.status === 409) {
          conflictCount++;
        } else if (resp.ok) {
          okCount++;
          if (data && data.game && data.game.content_hash) {
            saveDownloadedBase(data.game.platform, data.game.title_id, data.game.revision, data.game.content_hash);
          }
        } else {
          failCount++;
          toast(`${f.name}：${(data && data.error) || '失败'}`, 'err');
        }
      } catch (err) {
        failCount++;
        toast(`${f.name}：${err.message}`, 'err');
      }
    }
    await loadGames();
    await loadHealth();
    toast(`批量导入完成：成功 ${okCount} 个${conflictCount ? `，冲突 ${conflictCount} 个` : ''}${failCount ? `，失败 ${failCount} 个` : ''}`, conflictCount || failCount ? 'warn' : 'ok');
  }

  // --- Upload Handlers ---
  async function handleAutoUploadFile(file, opts = {}) {
    if (!file) return false;
    const fd = new FormData();
    fd.append('file', file);
    fd.append('source_device', 'android');
    fd.append('base_hashes', JSON.stringify(getFlatBaseHashMap()));

    toast(`正在解析上传 ${file.name}...`, 'ok');
    try {
      const { resp, data } = await apiFetch('/api/upload/auto', { method: 'POST', body: fd });
      if (resp.status === 409 && data && data.game) {
        toast(`检测到双端存档冲突：${effectiveName(data.game)}，请进行比对裁决`, 'warn');
        await loadGames();
        openConflictModal(data.game);
        return false;
      }
      if (!resp.ok) {
        toast((data && data.error) || '上传失败', 'err');
        return false;
      }
      if (data.game && data.game.content_hash) {
        saveDownloadedBase(data.game.platform, data.game.title_id, data.game.revision, data.game.content_hash);
      }
      let cleanSuffix = '';
      if (opts.fromBoundDir && !isCloudDownloadFilename(file.name) && isAutoCleanExportsEnabled()) {
        if (await removeBoundDirFile(file.name)) {
          cleanSuffix = '（已自动清理本地导出包）';
        }
      }
      if (data.outcome === 'noop') {
        toast(`${effectiveName(data.game)} 与云端内容完全一致，无需更新${cleanSuffix}`, 'ok');
      } else if (data.outcome === 'created') {
        toast(`已自动识别 ${effectiveName(data.game)} (${data.game.title_id}) 并入库 rev${data.game.revision}${cleanSuffix}`, 'ok');
      } else {
        toast(`已更新 ${effectiveName(data.game)} 至 rev${data.game.revision}${cleanSuffix}`, 'ok');
      }
      await loadGames();
      await loadHealth();
      return true;
    } catch (err) {
      toast('上传失败：' + err.message, 'err');
      return false;
    }
  }

  async function executeCardUpload(g, file, baseHash, force, fromBoundDir = false) {
    const fd = new FormData();
    fd.append('file', file);
    fd.append('source_device', 'android');
    if (baseHash) fd.append('base_hash', baseHash);
    if (force) fd.append('force', 'true');

    toast(`正在上传至 ${effectiveName(g)}...`, 'ok');
    try {
      const { resp, data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/upload`, {
        method: 'POST',
        body: fd,
      });
      if (resp.status === 409 && data && data.game) {
        toast(`云端版本较新，已将本次上传隔离为冲突待裁决`, 'warn');
        await loadGames();
        openConflictModal(data.game);
        return;
      }
      if (!resp.ok) {
        toast((data && data.error) || '上传失败', 'err');
        return;
      }
      if (data.game && data.game.content_hash) {
        saveDownloadedBase(data.game.platform, data.game.title_id, data.game.revision, data.game.content_hash);
      }
      let cleanSuffix = '';
      if (fromBoundDir && !isCloudDownloadFilename(file.name) && isAutoCleanExportsEnabled()) {
        if (await removeBoundDirFile(file.name)) {
          cleanSuffix = '（已自动清理本地导出包）';
        }
      }
      if (data.outcome === 'noop') {
        toast(`内容与云端一致，无需重复保存${cleanSuffix}`, 'ok');
      } else {
        toast(`上传成功：${effectiveName(data.game)} 已更新至 rev${data.game.revision}${cleanSuffix}`, 'ok');
      }
      await loadGames();
      await loadHealth();
      if (fromBoundDir && !$('boundDirList').classList.contains('hidden')) {
        scanAndRenderBoundDir();
      }
    } catch (err) {
      toast('上传失败：' + err.message, 'err');
    }
  }

  async function handleCardFileChosen(g, file, fromBoundDir = false) {
    if (!file || !g) return;
    const base = getDownloadedBase(g.platform, g.title_id);
    if (g.revision > 0 && (!base || !base.content_hash)) {
      state.pendingConfirmUpload = { g, file, fromBoundDir };
      const dev = deviceBadge(g.source_device);
      $('uploadConfirmBody').innerHTML = `
        <p>本设备浏览器尚未记录 <strong>${escapeHtml(effectiveName(g))}</strong> 的上次下载基线版本。</p>
        <div class="info-tile">
          <div class="info-tile-label">云端当前最新存档</div>
          <div class="info-tile-val">rev${g.revision} · 来自 ${escapeHtml(dev.label)} · ${escapeHtml(formatRelative(g.updated_at))}（${formatBytes(g.total_bytes)}）</div>
        </div>
        <p class="muted small">推荐选择「作为冲突提交比对」，可并排查看两份存档详情再决定保留哪份；直接覆盖也会先把当前云端自动备份进历史快照。</p>
      `;
      openModal('uploadConfirmModal');
      return;
    }
    await executeCardUpload(g, file, base ? base.content_hash : '', false, fromBoundDir);
  }

  $('cardUploadInput').addEventListener('change', async (e) => {
    const file = e.target.files[0];
    await handleCardFileChosen(state.activeCardUploadGame, file);
  });

  // --- Bound Directory Actions ---
  async function bindLocalDirectory() {
    if (typeof window.showDirectoryPicker !== 'function') {
      $('fsGuideOrigin').textContent = window.location.origin;
      openModal('fsGuideModal');
      return;
    }
    try {
      const handle = await window.showDirectoryPicker({ mode: 'readwrite' });
      state.boundDirHandle = handle;
      state.boundDirGranted = true;
      await saveDirHandle(handle);
      renderBoundDirBar();
      toast(`已绑定固定目录：${handle.name}（之后下载直写、上传直读）`, 'ok');
      await scanAndRenderBoundDir();
    } catch (err) {
      if (err && err.name !== 'AbortError') {
        toast('绑定目录失败：' + err.message, 'err');
      }
    }
  }

  async function scanAndRenderBoundDir() {
    const listEl = $('boundDirList');
    const files = await listZipFilesInBoundDir(true);
    if (files === null) {
      toast('未获得目录读写授权，请点击允许', 'warn');
      return;
    }
    listEl.classList.remove('hidden');
    if (files.length === 0) {
      listEl.innerHTML = '<div class="muted small">该目录内暂无 .zip 存档文件（在 Eden 导出存档或点击「下载最新」后这里会自动列出）。</div>';
      return;
    }

    const edenExports = files.filter((x) => !isCloudDownloadFilename(x.name));
    const cloudDownloads = files.filter((x) => isCloudDownloadFilename(x.name));
    const autoClean = isAutoCleanExportsEnabled();

    let html = `
      <div class="bound-group-title">
        <span>📱 手机 Eden 导出包（待上传：${edenExports.length}）</span>
        <div class="row-gap">
          <label class="inline-check" title="勾选后，从此处成功上传的 Eden 导出包会被自动删除以保持文件夹整洁">
            <input id="chkAutoCleanExport" type="checkbox" ${autoClean ? 'checked' : ''} />
            <span>传完自动清理导出包</span>
          </label>
          ${edenExports.length > 0 ? `<button id="btnUploadAllBound" class="btn btn-primary btn-sm">一键导入全部 (${edenExports.length})</button>` : ''}
        </div>
      </div>
    `;

    if (edenExports.length === 0) {
      html += '<div class="muted small">当前没有新的 Eden 导出包（文件夹非常干净 👍）。</div>';
    } else {
      html += edenExports.map((item, idx) => `
        <div class="bound-zip-row" data-export-row="${idx}">
          <div>
            <div class="bound-zip-name">📱 ${escapeHtml(item.name)}</div>
            <div class="bound-zip-meta mono">${formatBytes(item.size)} · ${escapeHtml(formatRelative(new Date(item.lastModified).toISOString()))} (${escapeHtml(formatExact(new Date(item.lastModified).toISOString()))})</div>
          </div>
          <div class="row-gap">
            <button class="btn btn-primary btn-sm" data-bound-upload-idx="${idx}">上传</button>
            <button class="btn btn-secondary btn-sm" data-bound-delete-name="${escapeHtml(item.name)}" title="删除手机本地该导出包（不影响云端）">🗑️</button>
          </div>
        </div>
      `).join('');
    }

    if (cloudDownloads.length > 0) {
      html += `
        <details class="bound-cloud-details">
          <summary>☁️ 已从云端下载的最新包（${cloudDownloads.length} 个 · 供手机 Eden 导入用，无需重复上传）</summary>
          <div style="display:flex;flex-direction:column;gap:6px;">
            ${cloudDownloads.map((item, idx) => `
              <div class="bound-zip-row is-cloud">
                <div>
                  <div class="bound-zip-name">☁️ ${escapeHtml(item.name)}</div>
                  <div class="bound-zip-meta mono">${formatBytes(item.size)} · ${escapeHtml(formatExact(new Date(item.lastModified).toISOString()))}</div>
                </div>
                <div class="row-gap">
                  <button class="btn btn-secondary btn-sm" data-bound-cloud-upload-idx="${idx}" title="如确需重传可点此">重传</button>
                  <button class="btn btn-secondary btn-sm" data-bound-delete-name="${escapeHtml(item.name)}" title="清理本地此下载包">🗑️</button>
                </div>
              </div>
            `).join('')}
          </div>
        </details>
      `;
    }

    listEl.innerHTML = html;

    const chkAuto = $('chkAutoCleanExport');
    if (chkAuto) {
      chkAuto.addEventListener('change', (e) => {
        setAutoCleanExportsEnabled(e.target.checked);
        toast(e.target.checked ? '已开启：上传成功后自动清理本地 Eden 导出包' : '已关闭自动清理（可随时手动点 🗑️ 清理）', 'ok');
      });
    }

    const allBtn = $('btnUploadAllBound');
    if (allBtn) {
      allBtn.addEventListener('click', async () => {
        allBtn.disabled = true;
        for (const item of edenExports) {
          await handleAutoUploadFile(item.file, { fromBoundDir: true });
        }
        await scanAndRenderBoundDir();
      });
    }

    listEl.querySelectorAll('[data-bound-upload-idx]').forEach((b) => {
      b.addEventListener('click', async () => {
        const idx = Number(b.dataset.boundUploadIdx);
        const item = edenExports[idx];
        if (!item) return;
        b.disabled = true;
        const ok = await handleAutoUploadFile(item.file, { fromBoundDir: true });
        if (ok) {
          if (isAutoCleanExportsEnabled()) {
            await scanAndRenderBoundDir();
          } else {
            b.textContent = '✅ 已上传';
            b.className = 'btn btn-secondary btn-sm';
            b.disabled = false;
          }
        } else {
          b.disabled = false;
        }
      });
    });

    listEl.querySelectorAll('[data-bound-cloud-upload-idx]').forEach((b) => {
      b.addEventListener('click', async () => {
        const item = cloudDownloads[Number(b.dataset.boundCloudUploadIdx)];
        if (item) await handleAutoUploadFile(item.file, { fromBoundDir: true });
      });
    });

    listEl.querySelectorAll('[data-bound-delete-name]').forEach((b) => {
      b.addEventListener('click', async () => {
        const fname = b.dataset.boundDeleteName;
        if (!confirm(`确定删除本地目录里的「${fname}」吗？\n（仅删手机/本机该 ZIP，绝不影响 PC 云端存档。）`)) return;
        if (await removeBoundDirFile(fname)) {
          toast(`已清理本地文件：${fname}`, 'ok');
          await scanAndRenderBoundDir();
        } else {
          toast('清理失败，请检查目录写权限', 'err');
        }
      });
    });
  }

  async function openBoundPickModalForGame(g) {
    $('boundPickTitle').textContent = `上传覆盖 · ${effectiveName(g)}`;
    $('boundPickSub').textContent = `从绑定目录「${state.boundDirHandle.name}」选择 Eden 导出包（已自动置顶并折叠云端下载包）`;
    $('boundPickBody').innerHTML = '<div class="muted small">正在读取绑定目录...</div>';
    openModal('boundPickModal');

    const files = await listZipFilesInBoundDir(true);
    if (files === null) {
      $('boundPickBody').innerHTML = '<div class="muted small">未获得目录授权，可点下方按钮使用系统文件选择器。</div>';
      return;
    }
    if (files.length === 0) {
      $('boundPickBody').innerHTML = '<div class="muted small">绑定目录中暂无 .zip 文件，请先在 Eden 导出或点下方从其他目录选择。</div>';
      return;
    }
    const edenExports = files.filter((x) => !isCloudDownloadFilename(x.name));
    const cloudDownloads = files.filter((x) => isCloudDownloadFilename(x.name));
    const nameTokens = [g.title_id, g.display_name, g.english_name, g.custom_alias].filter(Boolean).map((s) => s.toLowerCase());

    const renderRows = (arr, prefixAttr, isCloud) => arr.map((item, idx) => {
      const lower = item.name.toLowerCase();
      const matched = !isCloud && nameTokens.some((tok) => tok.length >= 2 && lower.includes(tok));
      return `
        <div class="bound-zip-row ${matched ? 'match' : ''} ${isCloud ? 'is-cloud' : ''}">
          <div>
            <div class="bound-zip-name">${matched ? '⭐ ' : (isCloud ? '☁️ ' : '📱 ')}${escapeHtml(item.name)}</div>
            <div class="bound-zip-meta mono">${formatBytes(item.size)} · ${escapeHtml(formatRelative(new Date(item.lastModified).toISOString()))}</div>
          </div>
          <button class="btn ${isCloud ? 'btn-secondary' : 'btn-primary'} btn-sm" ${prefixAttr}="${idx}">选此包上传</button>
        </div>
      `;
    }).join('');

    let html = edenExports.length > 0
      ? renderRows(edenExports, 'data-pick-export-idx', false)
      : '<div class="muted small">目录里暂未发现新的 Eden 导出包（请先在手机 Eden 里导出存档）。</div>';

    if (cloudDownloads.length > 0) {
      html += `
        <details class="bound-cloud-details">
          <summary>☁️ 云端下载包（${cloudDownloads.length} 个 · 一般无需重传）</summary>
          <div style="display:flex;flex-direction:column;gap:6px;">
            ${renderRows(cloudDownloads, 'data-pick-cloud-idx', true)}
          </div>
        </details>
      `;
    }
    $('boundPickBody').innerHTML = html;

    $('boundPickBody').querySelectorAll('[data-pick-export-idx]').forEach((b) => {
      b.addEventListener('click', async () => {
        const item = edenExports[Number(b.dataset.pickExportIdx)];
        closeAllModals();
        if (item) await handleCardFileChosen(g, item.file, true);
      });
    });
    $('boundPickBody').querySelectorAll('[data-pick-cloud-idx]').forEach((b) => {
      b.addEventListener('click', async () => {
        const item = cloudDownloads[Number(b.dataset.pickCloudIdx)];
        closeAllModals();
        if (item) await handleCardFileChosen(g, item.file, true);
      });
    });
  }

  $('btnBindDir').addEventListener('click', bindLocalDirectory);
  $('btnRebindDir').addEventListener('click', bindLocalDirectory);
  $('btnUnbindDir').addEventListener('click', async () => {
    await clearDirHandle();
    $('boundDirList').classList.add('hidden');
    toast('已解绑本地固定目录', 'ok');
  });
  $('btnScanBoundDir').addEventListener('click', scanAndRenderBoundDir);
  $('btnFallbackSystemPicker').addEventListener('click', () => {
    closeAllModals();
    $('cardUploadInput').value = '';
    $('cardUploadInput').click();
  });
  $('btnCopyChromeFlag').addEventListener('click', () => {
    copyText('chrome://flags/#unsafely-treat-insecure-origin-as-secure', '已复制 Chrome Flags 地址');
  });
  $('btnCopyGuideOrigin').addEventListener('click', () => {
    copyText($('fsGuideOrigin').textContent, '已复制局域网源地址');
  });

  $('btnConfirmAsConflict').addEventListener('click', async () => {
    const p = state.pendingConfirmUpload;
    closeAllModals();
    if (p) await executeCardUpload(p.g, p.file, '', false, p.fromBoundDir);
  });

  $('btnConfirmForce').addEventListener('click', async () => {
    const p = state.pendingConfirmUpload;
    closeAllModals();
    if (p) await executeCardUpload(p.g, p.file, '', true, p.fromBoundDir);
  });

  // Drop zone bindings
  const dropZone = $('dropZone');
  $('btnAutoUpload').addEventListener('click', () => {
    $('autoUploadInput').value = '';
    $('autoUploadInput').click();
  });
  $('btnEmptyUpload').addEventListener('click', () => {
    $('autoUploadInput').value = '';
    $('autoUploadInput').click();
  });
  $('autoUploadInput').addEventListener('change', (e) => {
    handleAutoUploadFiles(e.target.files);
  });
  ['dragenter', 'dragover'].forEach((ev) => {
    dropZone.addEventListener(ev, (e) => {
      e.preventDefault();
      dropZone.classList.add('dragover');
    });
  });
  ['dragleave', 'drop'].forEach((ev) => {
    dropZone.addEventListener(ev, (e) => {
      e.preventDefault();
      dropZone.classList.remove('dragover');
    });
  });
  dropZone.addEventListener('drop', (e) => {
    if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
      handleAutoUploadFiles(e.dataTransfer.files);
    }
  });

  // --- Conflict Modal ---
  async function openConflictModal(g) {
    $('conflictModalTitle').textContent = `冲突裁决 · ${effectiveName(g)}`;
    $('conflictModalSub').textContent = `${g.platform.toUpperCase()} / ${g.title_id}`;
    $('conflictModalBody').innerHTML = '<div class="muted">正在加载版本比对详情...</div>';
    openModal('conflictModal');

    try {
      const { data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/history`);
      const cloud = data.game;
      const conflicts = data.conflicts || [];
      if (conflicts.length === 0) {
        $('conflictModalBody').innerHTML = '<div class="muted">当前没有待处理的冲突。</div>';
        return;
      }

      const cloudDev = deviceBadge(cloud.source_device);
      $('conflictModalBody').innerHTML = conflicts.map((c) => {
        const confDev = deviceBadge(c.source_device);
        return `
          <div class="compare-grid">
            <div class="compare-col col-cloud">
              <div class="compare-title">${escapeHtml(t('conf_cloud_ver', { rev: cloud.revision }))}</div>
              <div class="kv-list">
                <div class="kv-row"><span>${escapeHtml(t('conf_dev'))}</span><strong>${escapeHtml(cloudDev.label)}</strong></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_time'))}</span><span>${escapeHtml(formatExact(cloud.updated_at))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_mtime'))}</span><span>${escapeHtml(formatExact(cloud.newest_file_mtime))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_files'))}</span><span class="mono">${escapeHtml(t('card_files_meta', { n: cloud.file_count, size: formatBytes(cloud.total_bytes) }))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_hash'))}</span><span class="mono">${escapeHtml((cloud.content_hash || '').slice(7, 19))}</span></div>
              </div>
              ${renderFileDetails(cloud.files)}
              <button class="btn btn-primary" data-resolve="keep_cloud" data-cid="${escapeHtml(c.id)}">${escapeHtml(t('conf_keep_cloud'))}</button>
            </div>

            <div class="compare-col col-conflict">
              <div class="compare-title">${escapeHtml(t('conf_submit_ver'))}</div>
              <div class="kv-list">
                <div class="kv-row"><span>${escapeHtml(t('conf_dev'))}</span><strong>${escapeHtml(confDev.label)}</strong></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_time'))}</span><span>${escapeHtml(formatExact(c.uploaded_at))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_mtime'))}</span><span>${escapeHtml(formatExact(c.newest_file_mtime))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_files'))}</span><span class="mono">${escapeHtml(t('card_files_meta', { n: c.file_count, size: formatBytes(c.total_bytes) }))}</span></div>
                <div class="kv-row"><span>${escapeHtml(t('conf_hash'))}</span><span class="mono">${escapeHtml((c.content_hash || '').slice(7, 19))}</span></div>
              </div>
              ${renderFileDetails(c.files)}
              <button class="btn btn-warning" data-resolve="use_conflict" data-cid="${escapeHtml(c.id)}">${escapeHtml(t('conf_use_conflict'))}</button>
            </div>
          </div>
          <p class="muted small" style="margin:0;">${escapeHtml(t('conf_safety_tip'))}</p>
        `;
      }).join('<hr style="border:none;border-top:1px solid var(--border);margin:8px 0;"/>');

      $('conflictModalBody').querySelectorAll('[data-resolve]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          btn.disabled = true;
          const action = btn.dataset.resolve;
          const cid = btn.dataset.cid;
          try {
            const { resp, data: res } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/resolve-conflict`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ conflict_id: cid, action }),
            });
            if (!resp.ok) {
              toast((res && res.error) || '裁决失败', 'err');
              btn.disabled = false;
              return;
            }
            toast(action === 'keep_cloud' ? '已保留云端版本（冲突版已自动留底进历史）' : `已采用冲突版本并升至 rev${res.revision}`, 'ok');
            closeAllModals();
            await loadGames();
            await loadHealth();
          } catch (err) {
            toast('裁决失败：' + err.message, 'err');
            btn.disabled = false;
          }
        });
      });
    } catch (err) {
      $('conflictModalBody').innerHTML = `<div class="muted">加载失败：${escapeHtml(err.message)}</div>`;
    }
  }

  function renderFileDetails(files) {
    if (!files || files.length === 0) return '';
    return `
      <details class="file-details">
        <summary>${escapeHtml(t('hist_expand_files', { n: files.length }))}</summary>
        <ul class="file-list mono">
          ${files.map((f) => `<li><span>${escapeHtml(f.path)}</span><span>${formatBytes(f.size)}</span></li>`).join('')}
        </ul>
      </details>
    `;
  }

  // --- History Modal ---
  async function openHistoryModal(g) {
    $('historyModalTitle').textContent = `${t('modal_history_title')} · ${effectiveName(g)}`;
    $('historyModalSub').textContent = t('hist_sub', { rev: g.revision });
    $('historyModalBody').innerHTML = '<div class="muted">...</div>';
    openModal('historyModal');

    try {
      const { data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/history`);
      const items = data.history || [];
      const conflicts = data.conflicts || [];
      let html = '';

      if (conflicts.length > 0) {
        html += `
          <div class="conflict-banner">
            <div><strong>${escapeHtml(t('card_conflict', { n: conflicts.length }))}</strong></div>
            <button id="btnJumpConflictFromHist" class="btn btn-warning btn-sm">${escapeHtml(t('conflict_btn'))}</button>
          </div>
        `;
      }

      if (items.length === 0) {
        html += `<div class="muted">${escapeHtml(t('hist_empty'))}</div>`;
      } else {
        html += items.map((h) => {
          const dev = deviceBadge(h.source_device);
          return `
            <div class="history-item">
              <div class="row-between">
                <div class="row-gap">
                  <span class="badge badge-rev mono">rev${h.revision}</span>
                  <span class="badge ${dev.cls}">${escapeHtml(dev.label)}</span>
                  <span class="badge badge-dev-other">${escapeHtml(noteLabel(h.note))}</span>
                </div>
                <div class="row-gap">
                  <button class="btn btn-secondary btn-sm" data-hist-download="${escapeHtml(h.filename)}">${escapeHtml(t('hist_download'))}</button>
                  <button class="btn btn-secondary btn-sm" data-rollback="${escapeHtml(h.filename)}">${escapeHtml(t('hist_rollback'))}</button>
                </div>
              </div>
              <div class="row-between small muted">
                <span>${escapeHtml(t('hist_saved_at', { time: formatExact(h.created_at) }))}</span>
                <span class="mono">${escapeHtml(t('card_files_meta', { n: h.file_count || 0, size: formatBytes(h.total_bytes) }))} · ${escapeHtml((h.content_hash || '').slice(7, 17))}</span>
              </div>
              ${renderFileDetails(h.files)}
            </div>
          `;
        }).join('');
      }

      $('historyModalBody').innerHTML = html;

      const jumpBtn = $('btnJumpConflictFromHist');
      if (jumpBtn) jumpBtn.addEventListener('click', () => openConflictModal(g));

      $('historyModalBody').querySelectorAll('[data-hist-download]').forEach((btn) => {
        btn.addEventListener('click', () => {
          const fname = btn.dataset.histDownload;
          const tok = getAuthToken();
          const tokParam = tok ? `&token=${encodeURIComponent(tok)}` : '';
          const url = `/api/games/${g.platform}/${g.title_id}/history/${encodeURIComponent(fname)}/download?format=eden_android${tokParam}`;
          const a = document.createElement('a');
          a.href = url;
          a.download = '';
          document.body.appendChild(a);
          a.click();
          a.remove();
          toast(`正在下载历史快照（${effectiveName(g)}）...`, 'ok');
        });
      });

      $('historyModalBody').querySelectorAll('[data-rollback]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const fname = btn.dataset.rollback;
          if (!confirm(`确认将 ${effectiveName(g)} 回滚至该历史快照吗？\n当前云端最新版本会自动备份进历史记录。`)) return;
          btn.disabled = true;
          try {
            const { resp, data: res } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/rollback`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ filename: fname, source_device: 'web-ui' }),
            });
            if (!resp.ok) {
              toast((res && res.error) || '回滚失败', 'err');
              btn.disabled = false;
              return;
            }
            toast(`已回滚至历史版本，当前版本升至 rev${res.revision}`, 'ok');
            closeAllModals();
            await loadGames();
          } catch (err) {
            toast('回滚失败：' + err.message, 'err');
            btn.disabled = false;
          }
        });
      });
    } catch (err) {
      $('historyModalBody').innerHTML = `<div class="muted">加载失败：${escapeHtml(err.message)}</div>`;
    }
  }

  // --- Manual Add Game & TitleDB Autocomplete ---
  function openManualModal() {
    $('tdbSearchInput').value = '';
    $('manualTitleID').value = '';
    $('manualAlias').value = '';
    $('manualZipFile').value = '';
    $('tdbSuggestions').classList.add('hidden');
    openModal('manualModal');
  }
  $('btnManualAdd').addEventListener('click', openManualModal);
  $('btnEmptyManual').addEventListener('click', openManualModal);

  let tdbTimer = null;
  $('tdbSearchInput').addEventListener('input', () => {
    clearTimeout(tdbTimer);
    const q = $('tdbSearchInput').value.trim();
    if (!q) {
      $('tdbSuggestions').classList.add('hidden');
      return;
    }
    tdbTimer = setTimeout(async () => {
      try {
        const { data } = await apiFetch(`/api/titledb/search?q=${encodeURIComponent(q)}&limit=8`);
        const items = (data && data.items) || [];
        if (items.length === 0) {
          $('tdbSuggestions').classList.add('hidden');
          return;
        }
        $('tdbSuggestions').innerHTML = items.map((it) => `
          <div class="suggestion-item" data-pick-tid="${escapeHtml(it.title_id)}" data-pick-name="${escapeHtml(it.cn || it.en || '')}">
            <span>${escapeHtml(it.cn || it.en || it.title_id)} ${it.cn && it.en ? `<span class="muted small">(${escapeHtml(it.en)})</span>` : ''}</span>
            <span class="mono muted small">${escapeHtml(it.title_id)}</span>
          </div>
        `).join('');
        $('tdbSuggestions').classList.remove('hidden');
      } catch {}
    }, 180);
  });

  $('tdbSuggestions').addEventListener('click', (e) => {
    const item = e.target.closest('[data-pick-tid]');
    if (!item) return;
    $('manualTitleID').value = item.dataset.pickTid;
    $('tdbSearchInput').value = item.dataset.pickName;
    $('tdbSuggestions').classList.add('hidden');
  });

  $('btnSubmitManual').addEventListener('click', async () => {
    const tid = $('manualTitleID').value.trim().toUpperCase();
    const alias = $('manualAlias').value.trim();
    const file = $('manualZipFile').files[0];
    if (!/^[0-9A-F]{16}$/.test(tid)) {
      toast('请输入合法的 16 位十六进制 TitleID', 'err');
      return;
    }
    $('btnSubmitManual').disabled = true;
    try {
      let resp, data;
      if (file) {
        const fd = new FormData();
        fd.append('platform', 'eden');
        fd.append('title_id', tid);
        fd.append('custom_alias', alias);
        fd.append('source_device', 'android');
        fd.append('file', file);
        ({ resp, data } = await apiFetch('/api/games', { method: 'POST', body: fd }));
      } else {
        ({ resp, data } = await apiFetch('/api/games', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ platform: 'eden', title_id: tid, custom_alias: alias, source_device: 'web-ui' }),
        }));
      }
      if (!resp.ok) {
        toast((data && data.error) || '创建失败', 'err');
        return;
      }
      toast(`已添加游戏：${effectiveName(data.game)} (${tid})`, 'ok');
      closeAllModals();
      await loadGames();
      await loadHealth();
    } catch (err) {
      toast('创建失败：' + err.message, 'err');
    } finally {
      $('btnSubmitManual').disabled = false;
    }
  });

  // --- Rename, Patch & Delete ---
  function openRenameModal(g) {
    state.renameTargetGame = g;
    $('renameLabel').textContent = `编辑 ${g.title_id} 的显示别名（留空恢复 TitleDB 名称：${g.display_name || g.title_id}）`;
    $('renameInput').value = g.custom_alias || '';
    openModal('renameModal');
    setTimeout(() => $('renameInput').focus(), 50);
  }

  $('btnSaveRename').addEventListener('click', async () => {
    const g = state.renameTargetGame;
    if (!g) return;
    await patchGame(g, { custom_alias: $('renameInput').value.trim() }, '名称已更新');
    closeAllModals();
  });

  async function patchGame(g, patch, okMsg) {
    try {
      const { resp, data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch),
      });
      if (!resp.ok) {
        toast((data && data.error) || '更新失败', 'err');
        return;
      }
      toast(okMsg, 'ok');
      await loadGames();
    } catch (err) {
      toast('操作失败：' + err.message, 'err');
    }
  }

  async function confirmDeleteGame(g) {
    const first = confirm(`⚠️ 危险操作：确定彻底删除「${effectiveName(g)} (${g.title_id})」的云端存档、历史快照和冲突记录吗？\n\n（注：不会删除你手机或 Steam Deck 本地已有存档。）`);
    if (!first) return;
    const typed = prompt(`二次确认：请输入该游戏的后 4 位 TitleID（${g.title_id.slice(-4)}）以确认彻底删除：`);
    if (!typed || typed.trim().toUpperCase() !== g.title_id.slice(-4)) {
      toast('已取消删除', 'warn');
      return;
    }
    try {
      const { resp, data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}?confirm=true`, {
        method: 'DELETE',
      });
      if (!resp.ok) {
        toast((data && data.error) || '删除失败', 'err');
        return;
      }
      toast(`已彻底删除 ${effectiveName(g)} 的云端存档`, 'ok');
      await loadGames();
      await loadHealth();
    } catch (err) {
      toast('删除失败：' + err.message, 'err');
    }
  }

  // --- QR & Device Pairing Modal ---
  const pairingState = {
    mode: 'pair', // 'pair' | 'web'
    selectedLanUrl: '',
    info: null,
    timerId: null,
  };

  function stopPairingCountdown() {
    if (pairingState.timerId) {
      clearInterval(pairingState.timerId);
      pairingState.timerId = null;
    }
  }

  function renderSixDigitState(active) {
    stopPairingCountdown();
    const digitsEl = $('pairDigitsDisplay');
    const timerEl = $('pairCodeTimer');
    const revokeBtn = $('btnRevokeSixCode');

    if (!active || !active.code) {
      digitsEl.textContent = '------';
      timerEl.textContent = t('qr_not_generated');
      revokeBtn.classList.add('hidden');
      return;
    }

    digitsEl.textContent = active.formatted_code || `${active.code.slice(0, 3)} ${active.code.slice(3)}`;
    revokeBtn.classList.remove('hidden');

    const expiresAtMs = new Date(active.expires_at).getTime();
    const tick = () => {
      const rem = Math.max(0, Math.floor((expiresAtMs - Date.now()) / 1000));
      if (rem <= 0) {
        stopPairingCountdown();
        digitsEl.textContent = '------';
        timerEl.textContent = t('qr_expired');
        revokeBtn.classList.add('hidden');
        return;
      }
      const mm = String(Math.floor(rem / 60)).padStart(2, '0');
      const ss = String(rem % 60).padStart(2, '0');
      timerEl.textContent = t('qr_remaining', { mm, ss, n: active.remaining_claims ?? 1 });
    };
    tick();
    pairingState.timerId = setInterval(tick, 1000);
  }

  function renderQRModalView() {
    const info = pairingState.info;
    const isPair = pairingState.mode === 'pair';
    $('tabQrPair').classList.toggle('active', isPair);
    $('tabQrWeb').classList.toggle('active', !isPair);
    $('qrPairPanel').classList.toggle('hidden', !isPair);
    $('qrWebPanel').classList.toggle('hidden', isPair);

    const tok = getAuthToken();
    const tokParam = tok ? `&token=${encodeURIComponent(tok)}` : '';
    const lanUrl = (info && info.lan_url) || pairingState.selectedLanUrl || window.location.origin;

    if (isPair && info) {
      $('qrImage').src = `/api/qr.svg?text=${encodeURIComponent(info.pair_uri)}${tokParam}`;
      $('qrPairSummary').innerHTML = `
        <div class="pair-summary-row"><span>${escapeHtml(t('qr_lan_label'))}</span><span class="mono">${escapeHtml(info.lan_url)}</span></div>
        <div class="pair-summary-row"><span>${escapeHtml(t('qr_remote_label'))}</span><span class="mono">${info.remote_url ? escapeHtml(info.remote_url) : `<span class="muted">${escapeHtml(t('qr_remote_unset'))}</span>`}</span></div>
        <div class="pair-summary-row"><span>${escapeHtml(t('qr_token_label'))}</span><span>${escapeHtml(info.has_token ? t('qr_token_on') : t('qr_token_off'))}</span></div>
      `;
      $('btnCopyPairUri').onclick = () => copyText(info.pair_uri, 'savehub://pair copied');
      $('btnCopyPairText').onclick = () => copyText(info.pair_code_text, 'SHP1 copied');
      renderSixDigitState(info.active_code);
    } else {
      $('qrImage').src = `/api/qr.svg?text=${encodeURIComponent(lanUrl)}${tokParam}`;
      $('qrUrlText').textContent = lanUrl;
      $('btnCopyLanUrl').onclick = () => copyText(lanUrl, lanUrl);
    }
  }

  async function refreshPairingInfo(lanUrl) {
    pairingState.selectedLanUrl = lanUrl || '';
    const q = lanUrl ? `?lan=${encodeURIComponent(lanUrl)}` : '';
    try {
      const { resp, data } = await apiFetch(`/api/pairing/info${q}`);
      if (resp.ok && data) {
        pairingState.info = data;
      }
    } catch {}
    renderQRModalView();
  }

  $('tabQrPair').addEventListener('click', () => {
    pairingState.mode = 'pair';
    renderQRModalView();
  });
  $('tabQrWeb').addEventListener('click', () => {
    pairingState.mode = 'web';
    renderQRModalView();
  });

  $('btnGenSixCode').addEventListener('click', async () => {
    const btn = $('btnGenSixCode');
    btn.disabled = true;
    try {
      const { resp, data } = await apiFetch('/api/pairing/create', { method: 'POST' });
      if (!resp.ok) {
        toast((data && data.error) || '生成配对码失败', 'err');
        return;
      }
      if (pairingState.info) pairingState.info.active_code = data;
      renderSixDigitState(data);
      toast(`已生成 6 位临时配对码：${data.formatted_code}（5 分钟内有效）`, 'ok');
    } catch (err) {
      toast('生成配对码失败：' + err.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });

  $('btnRevokeSixCode').addEventListener('click', async () => {
    try {
      await apiFetch('/api/pairing/active', { method: 'DELETE' });
      if (pairingState.info) pairingState.info.active_code = null;
      renderSixDigitState(null);
      toast('已作废当前临时配对码', 'ok');
    } catch (err) {
      toast('作废失败：' + err.message, 'err');
    }
  });

  $('btnQR').addEventListener('click', async () => {
    await loadHealth();
    const h = state.health || {};
    const primary = h.primary_lan_url || window.location.origin;

    const extra = $('qrExtraLinks');
    const links = [];
    if (h.public_lan_url) {
      links.push({ label: `${t('qr_lan_label')}: ${h.public_lan_url.replace(/^https?:\/\//, '')}`, url: h.public_lan_url });
    }
    (h.lan_addresses || []).forEach((a) => {
      if (!links.some((x) => x.url === a.url)) {
        links.push({ label: `${a.interface}: ${a.ip}`, url: a.url });
      }
    });
    if (h.mdns_enabled && h.mdns_hostname) {
      links.push({ label: `mDNS (${h.mdns_hostname})`, url: `http://${h.mdns_hostname}:${h.port}` });
    }
    extra.innerHTML = links.map((l) => `
      <button class="btn btn-secondary btn-sm" data-qr-pick="${escapeHtml(l.url)}">${escapeHtml(l.label)}</button>
    `).join('');
    extra.querySelectorAll('[data-qr-pick]').forEach((b) => {
      b.addEventListener('click', () => refreshPairingInfo(b.dataset.qrPick));
    });

    pairingState.mode = 'pair';
    openModal('qrModal');
    await refreshPairingInfo(primary);
  });

  // --- Remote Steam Deck Agent Update ---
  async function triggerRemoteDeckUpdate(btn) {
    const h = state.health || {};
    const targetVer = (h.agent_meta && h.agent_meta.server_version) || h.version || '';
    const origText = btn ? btn.textContent : '';
    if (btn) {
      btn.disabled = true;
      btn.textContent = t('dev_updating_btn');
    }
    try {
      const { resp, data } = await apiFetch('/api/agent/trigger-update', { method: 'POST' });
      if (!resp.ok) {
        toast((data && data.error) || 'Update failed', 'err');
      } else {
        toast(t('toast_agent_update_sent', { ver: (data && data.server_version) || targetVer }), 'ok');
      }
    } catch (err) {
      toast(err.message, 'err');
    } finally {
      if (btn) {
        btn.disabled = false;
        btn.textContent = origText;
      }
    }
  }

  // --- Built-In Vault Backup Status & Controls ---
  function renderBackupStatus(b) {
    if (!b) return;
    state.backupStatus = b;
    $('chkBackupEnabled').checked = !!b.enabled;
    $('cfgBackupDir').value = b.dir || '';
    $('cfgBackupInterval').value = b.interval_hours || 24;
    $('cfgBackupKeep').value = b.keep_count || 7;

    const parts = [];
    if (b.last_run_at) {
      parts.push(t('backup_last_run', { time: formatExact(b.last_run_at) }));
    } else {
      parts.push(t('backup_never'));
    }
    if (b.enabled && b.next_run_at) {
      parts.push(t('backup_next_run', { time: formatExact(b.next_run_at) }));
    }
    if (b.last_error) {
      parts.push('⚠ ' + b.last_error);
    }
    $('backupScheduleStatus').textContent = parts.join(' · ');

    const listEl = $('backupSnapshotsList');
    const snaps = b.snapshots || [];
    if (snaps.length === 0) {
      listEl.innerHTML = `<div class="muted small">${escapeHtml(t('backup_empty_list'))}</div>`;
      return;
    }
    const tok = getAuthToken();
    const tokParam = tok ? `?token=${encodeURIComponent(tok)}` : '';
    listEl.innerHTML = snaps.map((snap) => `
      <div class="backup-row">
        <div>
          <div class="mono" style="font-weight:600;word-break:break-all;">${escapeHtml(snap.filename)}</div>
          <div class="muted small mono">${formatBytes(snap.size)} · ${escapeHtml(formatExact(snap.created_at))}</div>
        </div>
        <div class="row-gap">
          <a class="btn btn-secondary btn-sm" href="/api/backup/snapshots/${encodeURIComponent(snap.filename)}/download${tokParam}" download>${escapeHtml(t('backup_dl'))}</a>
          <button type="button" class="btn btn-secondary btn-sm" data-del-backup="${escapeHtml(snap.filename)}">${escapeHtml(t('backup_del'))}</button>
        </div>
      </div>
    `).join('');

    listEl.querySelectorAll('[data-del-backup]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const name = btn.dataset.delBackup;
        if (!confirm(t('backup_del_confirm', { name }))) return;
        btn.disabled = true;
        try {
          const { resp, data } = await apiFetch(`/api/backup/snapshots/${encodeURIComponent(name)}`, { method: 'DELETE' });
          if (resp.ok && data && data.status) {
            renderBackupStatus(data.status);
          } else {
            toast((data && data.error) || 'Delete failed', 'err');
          }
        } catch (err) {
          toast(err.message, 'err');
        }
      });
    });
  }

  async function loadAndRenderBackupStatus() {
    try {
      const { resp, data } = await apiFetch('/api/backup/status');
      if (resp.ok && data) renderBackupStatus(data);
    } catch {}
  }

  $('btnRunBackupNow').addEventListener('click', async () => {
    const btn = $('btnRunBackupNow');
    btn.disabled = true;
    try {
      const { resp, data } = await apiFetch('/api/backup/run', { method: 'POST' });
      if (!resp.ok) {
        toast((data && data.error) || 'Backup failed', 'err');
      } else {
        if (data.status) renderBackupStatus(data.status);
        toast(t('toast_backup_created', { file: data.snapshot.filename, size: formatBytes(data.snapshot.size) }), 'ok');
      }
    } catch (err) {
      toast(err.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });

  $('btnSaveBackupSettings').addEventListener('click', async () => {
    const btn = $('btnSaveBackupSettings');
    btn.disabled = true;
    try {
      const payload = {
        backup_enabled: $('chkBackupEnabled').checked,
        backup_dir: $('cfgBackupDir').value.trim(),
        backup_interval_hours: parseInt($('cfgBackupInterval').value, 10) || 24,
        backup_keep_count: parseInt($('cfgBackupKeep').value, 10) || 7,
      };
      const { resp, data } = await apiFetch('/api/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      if (!resp.ok) {
        toast((data && data.error) || 'Save failed', 'err');
        return;
      }
      toast(t('toast_backup_saved'), 'ok');
      await loadAndRenderBackupStatus();
    } catch (err) {
      toast(err.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });

  $('btnTriggerDeckUpdate').addEventListener('click', () => {
    triggerRemoteDeckUpdate($('btnTriggerDeckUpdate'));
  });

  // --- Settings Modal ---
  async function loadAndRenderSettingsModal() {
    await loadHealth();
    const h = state.health || {};
    const pc = h.pc_watcher || {};
    const deck = h.deck_agent || {};
    const targetVer = (h.agent_meta && h.agent_meta.server_version) || h.version || '';

    $('settingsStats').innerHTML = `
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_ver'))}</div><div class="info-tile-val mono">${escapeHtml(h.version || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_lan'))}</div><div class="info-tile-val mono">${escapeHtml(h.primary_lan_url || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_remote'))}</div><div class="info-tile-val mono">${escapeHtml(h.remote_url || t('stat_unset'))}</div></div>
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_vault'))}</div><div class="info-tile-val mono">${escapeHtml(h.vault_dir || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_pc'))}</div><div class="info-tile-val">${escapeHtml(pc.message || t('pc_pill_vault_only'))}</div></div>
      <div class="info-tile"><div class="info-tile-label">${escapeHtml(t('stat_deck'))}</div><div class="info-tile-val">${deck.online ? escapeHtml(t('stat_online', { sec: deck.ago_seconds })) : escapeHtml(t('stat_offline'))}</div></div>
    `;

    // Render Deck remote update status row
    const updBtn = $('btnTriggerDeckUpdate');
    if (deck.online && h.deck_agent_built) {
      if (deck.update_available) {
        $('deckUpdateStatus').textContent = t('deck_remote_update_avail', { cur: deck.version || '<0.4.1', target: targetVer });
        updBtn.classList.remove('hidden');
      } else {
        $('deckUpdateStatus').textContent = t('deck_remote_update_ok', { ver: deck.version || targetVer });
        updBtn.classList.add('hidden');
      }
    } else {
      $('deckUpdateStatus').textContent = t('deck_remote_update_offline', { target: targetVer });
      updBtn.classList.add('hidden');
    }

    try {
      const { resp, data: cfg } = await apiFetch('/api/settings');
      if (resp.ok && cfg) {
        $('cfgRemoteUrl').value = cfg.remote_url || '';
        $('cfgPublicLanUrl').value = cfg.public_lan_url || '';
        $('cfgAuthToken').value = cfg.auth_token || '';
        $('cfgAuthToken').type = 'password';
        $('cfgPersistBadge').textContent = cfg.config_writable ? t('cfg_persist_yaml') : t('cfg_persist_mem');

        const envWarn = $('cfgEnvWarning');
        if (cfg.env_locked && cfg.env_locked.length > 0) {
          envWarn.textContent = `ℹ️ Env override active: ${cfg.env_locked.join(', ')}`;
          envWarn.classList.remove('hidden');
        } else {
          envWarn.classList.add('hidden');
        }

        const tsPills = $('cfgTailscalePills');
        const tsList = cfg.tailscale_addresses || [];
        tsPills.innerHTML = tsList.map((a) => `
          <button type="button" class="pill-suggest" data-fill-remote="${escapeHtml(a.url)}">⚡ Tailscale: ${escapeHtml(a.url)}</button>
        `).join('');
        tsPills.querySelectorAll('[data-fill-remote]').forEach((b) => {
          b.addEventListener('click', () => {
            $('cfgRemoteUrl').value = b.dataset.fillRemote;
            toast(b.dataset.fillRemote, 'ok');
          });
        });

        const lanPills = $('cfgLanPills');
        const lanList = cfg.lan_addresses || [];
        lanPills.innerHTML = lanList.map((a) => `
          <button type="button" class="pill-suggest" data-fill-lan="${escapeHtml(a.url)}">${escapeHtml(a.interface)}: ${escapeHtml(a.ip)}</button>
        `).join('') + (cfg.public_lan_url ? `<button type="button" class="pill-suggest" data-fill-lan="">Auto</button>` : '');
        lanPills.querySelectorAll('[data-fill-lan]').forEach((b) => {
          b.addEventListener('click', () => {
            $('cfgPublicLanUrl').value = b.dataset.fillLan;
          });
        });
      }
    } catch {}

    $('deckInstallCmd').textContent = h.deck_install_cmd || '';
    $('deckBinHint').textContent = h.deck_agent_built
      ? `✅ Linux savehub-agent ready (${formatBytes(h.agent_meta ? h.agent_meta.size : 0)} · SHA ${((h.agent_meta && h.agent_meta.sha256) || '').slice(0, 10)})`
      : 'ℹ️ Linux savehub-agent binary not found in agent-bin/';
    $('tdbStatusText').textContent = t('tdb_indexed', { n: h.titledb_count || 0 });

    const tok = getAuthToken();
    $('btnExportAll').href = '/api/backup/export-all' + (tok ? `?token=${encodeURIComponent(tok)}` : '');

    await loadAndRenderBackupStatus();

    // Load Windows Firewall status (auto-hidden cleanly on Docker/Linux servers)
    try {
      const { resp: fwResp, data: fw } = await apiFetch('/api/system/firewall');
      if (fwResp.ok && fw && fw.supported) {
        $('firewallSection').classList.remove('hidden');
        renderFirewallStatus(fw);
      } else {
        $('firewallSection').classList.add('hidden');
      }
    } catch {
      $('firewallSection').classList.add('hidden');
    }
  }

  function renderFirewallStatus(fw) {
    $('firewallStatusText').textContent = fw.message || '';
    $('firewallBadges').innerHTML = `
      <span class="badge ${fw.lan_allowed ? 'badge-synced' : 'badge-conflict'}">局域网 ${fw.port}: ${fw.lan_allowed ? '已放行' : '未放行'}</span>
      <span class="badge ${fw.tailscale_allowed ? 'badge-synced' : 'badge-dev-other'}">Tailscale: ${fw.tailscale_allowed ? '已放行' : '未放行'}</span>
    `;
  }

  $('btnApplyFirewall').addEventListener('click', async () => {
    const btn = $('btnApplyFirewall');
    btn.disabled = true;
    btn.textContent = '请在系统弹窗点「是」...';
    try {
      const { resp, data } = await apiFetch('/api/system/firewall', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ include_tailscale: true }),
      });
      if (!resp.ok) {
        toast((data && data.error) || '防火墙配置失败', 'err');
      } else {
        renderFirewallStatus(data);
        toast('Windows 防火墙规则已配置完成 ✅', 'ok');
      }
    } catch (err) {
      toast('防火墙配置失败：' + err.message, 'err');
    } finally {
      btn.disabled = false;
      btn.textContent = '🛡 一键放行局域网 + Tailscale';
    }
  });

  $('btnSettings').addEventListener('click', async () => {
    openModal('settingsModal');
    await loadAndRenderSettingsModal();
  });

  $('btnToggleCfgToken').addEventListener('click', () => {
    const el = $('cfgAuthToken');
    el.type = el.type === 'password' ? 'text' : 'password';
  });

  $('btnGenStrongToken').addEventListener('click', async () => {
    try {
      const { resp, data } = await apiFetch('/api/settings/generate-token', { method: 'POST' });
      if (resp.ok && data && data.token) {
        $('cfgAuthToken').value = data.token;
        $('cfgAuthToken').type = 'text';
        toast('已生成随机强令牌，点击「保存设置」后生效', 'ok');
      }
    } catch (err) {
      toast('生成令牌失败：' + err.message, 'err');
    }
  });

  $('btnClearCfgToken').addEventListener('click', () => {
    $('cfgAuthToken').value = '';
    toast('已清空令牌框（点击「保存设置」将切回局域网免密模式）', 'warn');
  });

  $('btnSaveServerSettings').addEventListener('click', async () => {
    const btn = $('btnSaveServerSettings');
    btn.disabled = true;
    try {
      const payload = {
        public_lan_url: $('cfgPublicLanUrl').value.trim(),
        remote_url: $('cfgRemoteUrl').value.trim(),
        auth_token: $('cfgAuthToken').value.trim(),
      };
      const { resp, data } = await apiFetch('/api/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      if (!resp.ok) {
        toast((data && data.error) || '保存设置失败', 'err');
        return;
      }
      if (data && data.token_changed) {
        setAuthToken(payload.auth_token);
        connectSSE();
      }
      toast(data && data.persisted ? t('toast_settings_saved') : t('toast_settings_saved_mem'), 'ok');
      await loadAndRenderSettingsModal();
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });

  $('btnCopyDeckCmd').addEventListener('click', () => {
    copyText($('deckInstallCmd').textContent, '已复制 Steam Deck 一键安装命令');
  });

  $('btnRefreshTitleDB').addEventListener('click', async () => {
    const btn = $('btnRefreshTitleDB');
    btn.disabled = true;
    btn.textContent = '正在拉取...';
    try {
      const { resp, data } = await apiFetch('/api/titledb/refresh', { method: 'POST' });
      if (!resp.ok) {
        toast((data && data.error) || '更新失败', 'err');
      } else {
        toast(`TitleDB 更新成功：总计 ${data.total_entries} 条，更新 ${data.updated_entries} 条`, 'ok');
        await loadHealth();
        await loadGames();
        $('tdbStatusText').textContent = `当前已索引 ${data.total_entries} 款 Switch 游戏`;
      }
    } catch (err) {
      toast('更新失败：' + err.message, 'err');
    } finally {
      btn.disabled = false;
      btn.textContent = '在线更新 TitleDB';
    }
  });

  // --- Filters & Auth ---
  $('searchInput').addEventListener('input', (e) => {
    state.searchQuery = e.target.value;
    renderGames();
  });
  $('chkIgnored').addEventListener('change', (e) => {
    state.includeIgnored = e.target.checked;
    loadGames();
  });
  $('chkArchived').addEventListener('change', (e) => {
    state.includeArchived = e.target.checked;
    loadGames();
  });
  $('btnSaveAuth').addEventListener('click', async () => {
    setAuthToken($('authTokenInput').value.trim());
    await loadHealth();
    await loadGames();
    connectSSE();
  });

  async function copyText(text, okMsg) {
    try {
      await navigator.clipboard.writeText(text);
      toast(okMsg, 'ok');
    } catch {
      const ta = document.createElement('textarea');
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
      toast(okMsg, 'ok');
    }
  }

  // --- Live Activity Drawer ---
  function activityIcon(ev) {
    switch (ev.action) {
      case 'upload_created': return '✨';
      case 'upload_updated': return '⬆️';
      case 'download': return '⬇️';
      case 'conflict_detected': return '⚠️';
      case 'conflict_resolved': return '⚖️';
      case 'rollback': return '⏪';
      case 'game_deleted': return '🗑️';
      case 'backup_created': return '📦';
      case 'agent_update_triggered': return '🚀';
      case 'agent_updated': return '🎉';
      case 'pairing_claimed': return '🔗';
      case 'titledb_refreshed': return '📚';
      default: return '⚙️';
    }
  }

  function formatActivityMessage(ev) {
    const dev = ev.device || 'unknown';
    const game = ev.game_name || ev.title_id || '';
    const size = formatBytes(ev.bytes);
    switch (ev.action) {
      case 'upload_created':
        return t('act_upload_created', { dev, game, rev: ev.revision || 1, size });
      case 'upload_updated':
        return t('act_upload_updated', { dev, game, rev: ev.revision || 1, size });
      case 'download':
        return t('act_download', { dev, game, rev: ev.revision || 1, size });
      case 'conflict_detected':
        return t('act_conflict_detected', { dev, game });
      case 'conflict_resolved': {
        const actLabel = ev.detail === 'keep_cloud' ? t('act_action_keep_cloud') : t('act_action_use_conflict');
        return t('act_conflict_resolved', { game, action: actLabel, rev: ev.revision || 1 });
      }
      case 'rollback':
        return t('act_rollback', { dev, game, rev: ev.revision || 1 });
      case 'game_deleted':
        return t('act_game_deleted', { game });
      case 'backup_created': {
        const [file = '', count = '0'] = (ev.detail || '').split('|');
        return t('act_backup_created', { file, count, size });
      }
      case 'settings_updated':
        return t('act_settings_updated');
      case 'pairing_claimed':
        return t('act_pairing_claimed', { dev });
      case 'agent_update_triggered':
        return t('act_agent_update_triggered', { detail: ev.detail || '' });
      case 'agent_updated':
        return t('act_agent_updated', { dev, detail: ev.detail || '' });
      case 'titledb_refreshed': {
        const [total = '0', updated = '0'] = (ev.detail || '').split('|');
        return t('act_titledb_refreshed', { total, updated });
      }
      default:
        return `${ev.action}${ev.detail ? ': ' + ev.detail : ''}`;
    }
  }

  function updateActivityBadge() {
    const badge = $('activityBadge');
    if (state.activityUnread > 0) {
      badge.textContent = state.activityUnread > 99 ? '99+' : String(state.activityUnread);
      badge.classList.remove('hidden');
    } else {
      badge.classList.add('hidden');
    }
  }

  function renderActivityList() {
    const listEl = $('activityList');
    if (!listEl) return;
    const items = state.activities.filter((ev) => state.activityFilter === 'all' || ev.category === state.activityFilter);
    if (items.length === 0) {
      listEl.innerHTML = `<div class="muted small" style="padding:18px 4px;text-align:center;">${escapeHtml(t('activity_empty'))}</div>`;
      return;
    }
    listEl.innerHTML = items.map((ev) => `
      <div class="activity-item cat-${escapeHtml(ev.category || 'system')}">
        <div class="activity-ico">${activityIcon(ev)}</div>
        <div class="activity-content">
          <div class="activity-msg">${escapeHtml(formatActivityMessage(ev))}</div>
          <div class="activity-meta">
            <span title="${escapeHtml(formatExact(ev.time))}">🕒 ${escapeHtml(formatRelative(ev.time))}</span>
            ${ev.route ? routeBadgeHtml(ev.route) : ''}
            ${ev.title_id ? `<span class="mono">${escapeHtml(ev.title_id)}</span>` : ''}
          </div>
        </div>
      </div>
    `).join('');
  }

  async function loadActivities() {
    try {
      const { resp, data } = await apiFetch('/api/activity?limit=200');
      if (resp.ok && data) {
        state.activities = data.items || [];
        renderActivityList();
      }
    } catch {}
  }

  function openActivityDrawer() {
    closeAllModals();
    state.activityOpen = true;
    state.activityUnread = 0;
    updateActivityBadge();
    $('modalBackdrop').classList.remove('hidden');
    $('activityDrawer').classList.remove('hidden');
    loadActivities();
  }

  $('btnActivity').addEventListener('click', openActivityDrawer);
  $('btnClearActivity').addEventListener('click', async () => {
    if (!confirm(t('activity_clear_confirm'))) return;
    try {
      await apiFetch('/api/activity', { method: 'DELETE' });
      state.activities = [];
      renderActivityList();
    } catch {}
  });
  document.querySelectorAll('[data-act-filter]').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.activityFilter = btn.dataset.actFilter;
      document.querySelectorAll('[data-act-filter]').forEach((b) => b.classList.toggle('active', b === btn));
      renderActivityList();
    });
  });

  // --- Language Toggle (ZH / EN) ---
  $('btnLangToggle').addEventListener('click', () => {
    if (!i18n) return;
    i18n.toggleLang();
    renderHealth();
    renderGames();
    renderConflictBanner();
    renderBoundDirBar();
    renderActivityList();
    if (!$('qrModal').classList.contains('hidden')) renderQRModalView();
    if (!$('settingsModal').classList.contains('hidden')) loadAndRenderSettingsModal();
  });

  // --- Live SSE ---
  function connectSSE() {
    if (state.sse) {
      state.sse.close();
      state.sse = null;
    }
    const tok = getAuthToken();
    const url = '/api/events' + (tok ? `?token=${encodeURIComponent(tok)}` : '');
    const es = new EventSource(url);
    state.sse = es;

    es.addEventListener('connected', () => {
      state.sseState = 'connected';
      renderSSEStatus();
    });
    es.addEventListener('game_updated', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('game_deleted', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('conflict_detected', () => {
      toast(t('conflict_badge'), 'warn');
      loadGames();
      loadHealth();
    });
    es.addEventListener('conflict_resolved', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('agent_heartbeat', () => {
      loadHealth();
      if (!$('settingsModal').classList.contains('hidden')) {
        loadAndRenderSettingsModal();
      }
    });
    es.addEventListener('pc_status', () => {
      loadHealth();
    });
    es.addEventListener('activity', (ev) => {
      try {
        const parsed = JSON.parse(ev.data);
        const item = parsed && parsed.data ? parsed.data : parsed;
        if (item && item.id) {
          state.activities = [item, ...state.activities.filter((x) => x.id !== item.id)].slice(0, 200);
          if (state.activityOpen) {
            renderActivityList();
          } else {
            state.activityUnread++;
            updateActivityBadge();
          }
          if (item.action === 'agent_updated') {
            toast(formatActivityMessage(item), 'ok');
            loadHealth();
          }
        }
      } catch {}
    });
    es.addEventListener('activity_cleared', () => {
      state.activities = [];
      state.activityUnread = 0;
      updateActivityBadge();
      renderActivityList();
    });
    es.addEventListener('backup_completed', () => {
      if (!$('settingsModal').classList.contains('hidden')) {
        loadAndRenderBackupStatus();
      }
    });
    es.onerror = () => {
      state.sseState = 'reconnecting';
      renderSSEStatus();
    };
  }

  // --- Boot ---
  async function init() {
    if (i18n) i18n.applyDOM();
    const savedDir = await loadDirHandle();
    if (savedDir && typeof window.showDirectoryPicker === 'function') {
      state.boundDirHandle = savedDir;
      await ensureDirPermission(savedDir, false);
    }
    renderBoundDirBar();
    await loadHealth();
    await loadGames();
    await loadActivities();
    connectSSE();
    setInterval(loadHealth, 30000);
  }

  init();
})();
