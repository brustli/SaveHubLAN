(() => {
  'use strict';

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
    openDropdownKey: null,
    boundDirHandle: null,
    boundDirGranted: false,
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
      $('btnBindDir').textContent = '📂 绑定上传/下载目录';
      return;
    }
    bar.classList.remove('hidden');
    $('boundDirName').textContent = state.boundDirHandle.name || '已选目录';
    if (state.boundDirGranted) {
      $('boundDirBadge').className = 'badge badge-synced';
      $('boundDirBadge').textContent = '📂 上传/下载共用目录已就绪';
      $('boundDirHint').textContent = '下载直写并自动清理同游戏旧云端包 · 上传自动区分 Eden 导出包';
      $('btnScanBoundDir').textContent = '🔍 扫描目录 ZIP';
    } else {
      $('boundDirBadge').className = 'badge badge-conflict';
      $('boundDirBadge').textContent = '🔒 已记住目录（点一下恢复授权）';
      $('boundDirHint').textContent = '点右侧按钮恢复读写权限，上传与下载均自动使用此目录';
      $('btnScanBoundDir').textContent = '🔓 恢复授权并扫描';
    }
    $('btnBindDir').textContent = `📂 ${state.boundDirHandle.name || '已绑定目录'}`;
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
    if (!iso) return '未知';
    const d = new Date(iso);
    const diffSec = Math.floor((Date.now() - d.getTime()) / 1000);
    if (diffSec < 10) return '刚刚';
    if (diffSec < 60) return `${diffSec} 秒前`;
    const min = Math.floor(diffSec / 60);
    if (min < 60) return `${min} 分钟前`;
    const hr = Math.floor(min / 60);
    if (hr < 24) return `${hr} 小时前`;
    const day = Math.floor(hr / 24);
    if (day < 30) return `${day} 天前`;
    return formatExact(iso);
  }

  function formatExact(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime()) || d.getFullYear() < 1980) return '-';
    return d.toLocaleString('zh-CN', { hour12: false });
  }

  function deviceBadge(dev) {
    const d = (dev || 'unknown').toLowerCase();
    if (d.includes('android') || d.includes('phone')) return { label: 'Android', cls: 'badge-dev-android' };
    if (d.includes('deck') || d.includes('steamos')) return { label: 'Steam Deck', cls: 'badge-dev-deck' };
    if (d === 'pc' || d.includes('win')) return { label: 'Windows PC', cls: 'badge-dev-pc' };
    return { label: dev || 'Web', cls: 'badge-dev-other' };
  }

  function effectiveName(g) {
    return g.custom_alias || g.display_name || g.english_name || g.title_id;
  }

  function noteLabel(note) {
    const map = {
      replaced_by_upload: '常规更新旧档',
      force_overwrite: '强制覆盖前旧档',
      pre_rollback: '回滚前自动备份',
      conflict_discarded: '冲突裁决留底',
      replaced_by_conflict: '被冲突版替换留底',
    };
    return map[note] || note || '历史快照';
  }

  // --- Modal Management ---
  function openModal(id) {
    closeAllModals();
    $('modalBackdrop').classList.remove('hidden');
    $(id).classList.remove('hidden');
  }

  function closeAllModals() {
    $('modalBackdrop').classList.add('hidden');
    document.querySelectorAll('.modal').forEach((m) => m.classList.add('hidden'));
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
        $('sseDot').className = 'dot dot-warn';
        $('sseText').textContent = '服务端连接异常';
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

  function renderHealth() {
    const h = state.health;
    if (!h) return;

    const deck = h.deck_agent || {};
    const deckPill = $('deckPill');
    if (deck.online) {
      deckPill.className = 'status-pill ' + (deck.eden_running ? 'pill-warn' : 'pill-ok');
      $('deckPillText').textContent = deck.eden_running
        ? 'Deck: 游戏中 (已锁写)'
        : `Deck: 在线 (${deck.ago_seconds}s前)`;
    } else {
      deckPill.className = 'status-pill pill-muted';
      $('deckPillText').textContent = 'Deck: 未在线';
    }

    const pc = h.pc_watcher || {};
    const pcPill = $('pcPill');
    if (pc.mode === 'vault_only') {
      pcPill.className = 'status-pill pill-info hide-xs';
      $('pcPillText').textContent = 'PC: 纯云端中心';
    } else if (pc.mode === 'eden_running') {
      pcPill.className = 'status-pill pill-warn hide-xs';
      $('pcPillText').textContent = 'PC: Eden 运行中';
    } else if (pc.mode === 'paused') {
      pcPill.className = 'status-pill pill-muted hide-xs';
      $('pcPillText').textContent = 'PC: 本机同步已暂停';
    } else {
      pcPill.className = 'status-pill pill-ok hide-xs';
      $('pcPillText').textContent = 'PC: 本机同步中';
    }
  }

  function renderConflictBanner() {
    const conflicts = state.games.filter((g) => g.status === 'conflict' || g.conflict_count > 0);
    const banner = $('conflictBanner');
    if (conflicts.length === 0) {
      banner.classList.add('hidden');
      return;
    }
    banner.classList.remove('hidden');
    const names = conflicts.map((g) => effectiveName(g)).join('、');
    $('conflictBannerText').textContent = `共 ${conflicts.length} 款游戏存在双端离线冲突（${names}），已安全隔离，绝未覆盖您的存档。`;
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
      const showSubEN = g.english_name && g.english_name !== name;
      const dev = deviceBadge(g.source_device);
      const isConflict = g.status === 'conflict' || g.conflict_count > 0;
      const isMuted = g.ignored || g.archived;
      const key = `${g.platform}/${g.title_id}`;
      const localBase = getDownloadedBase(g.platform, g.title_id);
      const localHint = localBase && localBase.revision ? ` · 本机上次下载 rev${localBase.revision}` : '';

      return `
        <article class="game-card ${isConflict ? 'is-conflict' : ''} ${isMuted ? 'is-muted' : ''}" data-key="${escapeHtml(key)}">
          <div class="card-head">
            <div>
              <div class="game-title">${escapeHtml(name)}</div>
              ${showSubEN ? `<div class="game-en">${escapeHtml(g.english_name)}</div>` : ''}
              <span class="tid-chip mono" data-copy-tid="${escapeHtml(g.title_id)}" title="点击复制 TitleID">${escapeHtml(g.title_id)}</span>
            </div>
            <div class="menu-wrap">
              <button class="menu-btn" data-menu-btn="${escapeHtml(key)}" aria-label="更多操作">⋯</button>
              <div class="dropdown hidden" data-menu-panel="${escapeHtml(key)}">
                <button data-act="rename" data-key="${escapeHtml(key)}">✏️ 编辑显示名称</button>
                <button data-act="download-flat" data-key="${escapeHtml(key)}">📄 下载平铺 ZIP (flat)</button>
                <button data-act="toggle-ignore" data-key="${escapeHtml(key)}">${g.ignored ? '✅ 恢复自动同步' : '🔕 忽略自动同步'}</button>
                <button data-act="toggle-archive" data-key="${escapeHtml(key)}">${g.archived ? '📂 取消归档' : '📦 归档隐藏'}</button>
                <button class="danger" data-act="delete" data-key="${escapeHtml(key)}">🗑️ 彻底删除云端存档</button>
              </div>
            </div>
          </div>

          <div class="badges">
            <span class="badge badge-rev mono">rev${g.revision}</span>
            <span class="badge ${dev.cls}">${escapeHtml(dev.label)}</span>
            ${isConflict
              ? `<span class="badge badge-conflict" data-act="resolve" data-key="${escapeHtml(key)}">⚠ 存在冲突 (${g.conflict_count || 1}) · 点击处理</span>`
              : `<span class="badge badge-synced">已同步</span>`}
            ${g.ignored ? `<span class="badge badge-ignored">已忽略</span>` : ''}
            ${g.archived ? `<span class="badge badge-archived">已归档</span>` : ''}
          </div>

          <div class="meta-row">
            <span title="${escapeHtml(formatExact(g.updated_at))}">🕒 ${escapeHtml(formatRelative(g.updated_at))}${escapeHtml(localHint)}</span>
            <span class="mono">${g.file_count || 0} 文件 · ${formatBytes(g.total_bytes)}</span>
          </div>

          <div class="card-actions">
            <button class="btn btn-primary" data-act="download" data-key="${escapeHtml(key)}" ${g.revision === 0 ? 'disabled' : ''}>⬇ 下载最新</button>
            <button class="btn btn-secondary" data-act="upload" data-key="${escapeHtml(key)}">⬆ 上传覆盖</button>
            <button class="btn btn-secondary" data-act="history" data-key="${escapeHtml(key)}">🕘 历史/回滚</button>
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
              <div class="compare-title">☁️ 云端当前版本 (rev${cloud.revision})</div>
              <div class="kv-list">
                <div class="kv-row"><span>来源设备</span><strong>${escapeHtml(cloudDev.label)}</strong></div>
                <div class="kv-row"><span>上传时间</span><span>${escapeHtml(formatExact(cloud.updated_at))}</span></div>
                <div class="kv-row"><span>内部最新修改</span><span>${escapeHtml(formatExact(cloud.newest_file_mtime))}</span></div>
                <div class="kv-row"><span>文件统计</span><span class="mono">${cloud.file_count} 文件 · ${formatBytes(cloud.total_bytes)}</span></div>
                <div class="kv-row"><span>内容哈希</span><span class="mono">${escapeHtml((cloud.content_hash || '').slice(7, 19))}</span></div>
              </div>
              ${renderFileDetails(cloud.files)}
              <button class="btn btn-primary" data-resolve="keep_cloud" data-cid="${escapeHtml(c.id)}">保留云端版本</button>
            </div>

            <div class="compare-col col-conflict">
              <div class="compare-title">⚡ 冲突提交版本</div>
              <div class="kv-list">
                <div class="kv-row"><span>来源设备</span><strong>${escapeHtml(confDev.label)}</strong></div>
                <div class="kv-row"><span>上传时间</span><span>${escapeHtml(formatExact(c.uploaded_at))}</span></div>
                <div class="kv-row"><span>内部最新修改</span><span>${escapeHtml(formatExact(c.newest_file_mtime))}</span></div>
                <div class="kv-row"><span>文件统计</span><span class="mono">${c.file_count} 文件 · ${formatBytes(c.total_bytes)}</span></div>
                <div class="kv-row"><span>内容哈希</span><span class="mono">${escapeHtml((c.content_hash || '').slice(7, 19))}</span></div>
              </div>
              ${renderFileDetails(c.files)}
              <button class="btn btn-warning" data-resolve="use_conflict" data-cid="${escapeHtml(c.id)}">采用冲突版本</button>
            </div>
          </div>
          <p class="muted small" style="margin:0;">安全提示：无论选择哪一方，被舍弃的版本都会自动归档保存至历史快照（history/），随时可回滚。</p>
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
        <summary>展开查看 ${files.length} 个存档文件</summary>
        <ul class="file-list mono">
          ${files.map((f) => `<li><span>${escapeHtml(f.path)}</span><span>${formatBytes(f.size)}</span></li>`).join('')}
        </ul>
      </details>
    `;
  }

  // --- History Modal ---
  async function openHistoryModal(g) {
    $('historyModalTitle').textContent = `历史快照 · ${effectiveName(g)}`;
    $('historyModalSub').textContent = `当前云端 rev${g.revision} · 默认保留最近 10 份历史快照`;
    $('historyModalBody').innerHTML = '<div class="muted">正在加载历史记录...</div>';
    openModal('historyModal');

    try {
      const { data } = await apiFetch(`/api/games/${g.platform}/${g.title_id}/history`);
      const items = data.history || [];
      const conflicts = data.conflicts || [];
      let html = '';

      if (conflicts.length > 0) {
        html += `
          <div class="conflict-banner">
            <div><strong>当前存在 ${conflicts.length} 个未裁决冲突</strong></div>
            <button id="btnJumpConflictFromHist" class="btn btn-warning btn-sm">前往对比裁决</button>
          </div>
        `;
      }

      if (items.length === 0) {
        html += '<div class="muted">暂无历史快照（每次上传覆盖或冲突裁决时会自动留存旧版）。</div>';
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
                  <button class="btn btn-secondary btn-sm" data-hist-download="${escapeHtml(h.filename)}" title="下载此历史快照（含 TitleID 目录，可直接供手机 Eden 导入）">⬇ 下载</button>
                  <button class="btn btn-secondary btn-sm" data-rollback="${escapeHtml(h.filename)}">回滚到此版本</button>
                </div>
              </div>
              <div class="row-between small muted">
                <span>保存于 ${escapeHtml(formatExact(h.created_at))}</span>
                <span class="mono">${h.file_count || 0} 文件 · ${formatBytes(h.total_bytes)} · ${escapeHtml((h.content_hash || '').slice(7, 17))}</span>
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
      timerEl.textContent = '未生成';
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
        timerEl.textContent = '已过期，请重新生成';
        revokeBtn.classList.add('hidden');
        return;
      }
      const mm = String(Math.floor(rem / 60)).padStart(2, '0');
      const ss = String(rem % 60).padStart(2, '0');
      timerEl.textContent = `剩余 ${mm}:${ss} · 可用 ${active.remaining_claims ?? 1} 次`;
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
        <div class="pair-summary-row"><span>局域网主地址</span><span class="mono">${escapeHtml(info.lan_url)}</span></div>
        <div class="pair-summary-row"><span>外网备用地址</span><span class="mono">${info.remote_url ? escapeHtml(info.remote_url) : '<span class="muted">未配置（可在 ⚙ 设置中一键填入 Tailscale）</span>'}</span></div>
        <div class="pair-summary-row"><span>访问令牌保护</span><span>${info.has_token ? '🔒 已开启（自动包含在配对码内）' : '🔓 局域网免密模式'}</span></div>
      `;
      $('btnCopyPairUri').onclick = () => copyText(info.pair_uri, '已复制配对 URI（savehub://pair...）');
      $('btnCopyPairText').onclick = () => copyText(info.pair_code_text, '已复制紧凑配对码（SHP1...）');
      renderSixDigitState(info.active_code);
    } else {
      $('qrImage').src = `/api/qr.svg?text=${encodeURIComponent(lanUrl)}${tokParam}`;
      $('qrUrlText').textContent = lanUrl;
      $('btnCopyLanUrl').onclick = () => copyText(lanUrl, '已复制局域网地址：' + lanUrl);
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
      links.push({ label: `指定主地址: ${h.public_lan_url.replace(/^https?:\/\//, '')}`, url: h.public_lan_url });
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

  // --- Settings Modal ---
  async function loadAndRenderSettingsModal() {
    await loadHealth();
    const h = state.health || {};
    const pc = h.pc_watcher || {};
    const deck = h.deck_agent || {};

    $('settingsStats').innerHTML = `
      <div class="info-tile"><div class="info-tile-label">服务端版本</div><div class="info-tile-val mono">${escapeHtml(h.version || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">局域网主地址</div><div class="info-tile-val mono">${escapeHtml(h.primary_lan_url || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">外网备用地址</div><div class="info-tile-val mono">${escapeHtml(h.remote_url || '未配置')}</div></div>
      <div class="info-tile"><div class="info-tile-label">Vault 路径</div><div class="info-tile-val mono">${escapeHtml(h.vault_dir || '-')}</div></div>
      <div class="info-tile"><div class="info-tile-label">PC 本机模式</div><div class="info-tile-val">${escapeHtml(pc.message || '纯云端模式')}</div></div>
      <div class="info-tile"><div class="info-tile-label">Steam Deck 状态</div><div class="info-tile-val">${deck.online ? `在线 (${deck.ago_seconds}s 前)` : '未在线'}</div></div>
    `;

    try {
      const { resp, data: cfg } = await apiFetch('/api/settings');
      if (resp.ok && cfg) {
        $('cfgRemoteUrl').value = cfg.remote_url || '';
        $('cfgPublicLanUrl').value = cfg.public_lan_url || '';
        $('cfgAuthToken').value = cfg.auth_token || '';
        $('cfgAuthToken').type = 'password';
        $('cfgPersistBadge').textContent = cfg.config_writable ? '自动写入 config.yaml' : '仅内存生效';

        const envWarn = $('cfgEnvWarning');
        if (cfg.env_locked && cfg.env_locked.length > 0) {
          envWarn.textContent = `ℹ️ 检测到环境变量锁定了 ${cfg.env_locked.join(', ')}（重启容器时会以环境变量为准，如需由网页持久化请移除对应环境变量）。`;
          envWarn.classList.remove('hidden');
        } else {
          envWarn.classList.add('hidden');
        }

        const tsPills = $('cfgTailscalePills');
        const tsList = cfg.tailscale_addresses || [];
        tsPills.innerHTML = tsList.map((a) => `
          <button type="button" class="pill-suggest" data-fill-remote="${escapeHtml(a.url)}">⚡ 检测到本机 Tailscale：${escapeHtml(a.url)}（点此填入）</button>
        `).join('');
        tsPills.querySelectorAll('[data-fill-remote]').forEach((b) => {
          b.addEventListener('click', () => {
            $('cfgRemoteUrl').value = b.dataset.fillRemote;
            toast('已填入本机 Tailscale 地址，点击「保存设置」即可生效', 'ok');
          });
        });

        const lanPills = $('cfgLanPills');
        const lanList = cfg.lan_addresses || [];
        lanPills.innerHTML = lanList.map((a) => `
          <button type="button" class="pill-suggest" data-fill-lan="${escapeHtml(a.url)}">${escapeHtml(a.interface)}: ${escapeHtml(a.ip)}</button>
        `).join('') + (cfg.public_lan_url ? `<button type="button" class="pill-suggest" data-fill-lan="">恢复自动识别</button>` : '');
        lanPills.querySelectorAll('[data-fill-lan]').forEach((b) => {
          b.addEventListener('click', () => {
            $('cfgPublicLanUrl').value = b.dataset.fillLan;
          });
        });
      }
    } catch {}

    $('deckInstallCmd').textContent = h.deck_install_cmd || '';
    $('deckBinHint').textContent = h.deck_agent_built
      ? '✅ 已检测到 Linux 版 savehub-agent 二进制，Steam Deck 可直接执行上方命令安装。'
      : 'ℹ️ 尚未编译 Linux 版 savehub-agent（运行 scripts/build.ps1 或使用官方 Docker/Release 包即可内置）。';
    $('tdbStatusText').textContent = `当前已索引 ${h.titledb_count || 0} 款 Switch 游戏（支持离线检索）`;

    const tok = getAuthToken();
    $('btnExportAll').href = '/api/backup/export-all' + (tok ? `?token=${encodeURIComponent(tok)}` : '');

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
      toast(data && data.persisted ? '设置已保存并写入 config.yaml，立即生效 ✅' : '设置已在内存生效 ✅', 'ok');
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
      $('sseDot').className = 'dot dot-ok';
      $('sseText').textContent = '实时同步已连接';
    });
    es.addEventListener('game_updated', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('game_deleted', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('conflict_detected', (ev) => {
      toast('检测到新的存档冲突，请及时对比裁决', 'warn');
      loadGames();
      loadHealth();
    });
    es.addEventListener('conflict_resolved', () => {
      loadGames();
      loadHealth();
    });
    es.addEventListener('agent_heartbeat', () => {
      loadHealth();
    });
    es.addEventListener('pc_status', () => {
      loadHealth();
    });
    es.onerror = () => {
      $('sseDot').className = 'dot dot-warn';
      $('sseText').textContent = '实时连接重连中...';
    };
  }

  // --- Boot ---
  async function init() {
    const savedDir = await loadDirHandle();
    if (savedDir && typeof window.showDirectoryPicker === 'function') {
      state.boundDirHandle = savedDir;
      await ensureDirPermission(savedDir, false);
    }
    renderBoundDirBar();
    await loadHealth();
    await loadGames();
    connectSSE();
    setInterval(loadHealth, 30000);
  }

  init();
})();
