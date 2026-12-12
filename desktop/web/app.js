'use strict';

const $ = (id) => document.getElementById(id);
const state = { st: null, settings: null, items: new Map(), queue: [], sending: false, unseen: 0 };

// ---------- helpers ----------
async function api(path, body) {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-FastShare': '1' },
    body: body === undefined ? '{}' : JSON.stringify(body),
  });
  let data = {};
  try { data = await res.json(); } catch (_) { /* ignore */ }
  if (!res.ok || data.ok === false) throw new Error(data.error || `Hata (${res.status})`);
  return data;
}

function toast(msg, level = 'info', ms = 3500) {
  const el = document.createElement('div');
  el.className = 'toast ' + level;
  el.textContent = msg;
  $('toasts').appendChild(el);
  setTimeout(() => el.remove(), ms);
}

const nf1 = new Intl.NumberFormat('tr-TR', { maximumFractionDigits: 1 });
function fmtBytes(n) {
  if (n == null || n < 0) return '?';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i === 0 ? n : nf1.format(n)) + ' ' + u[i];
}
function fmtEta(sec) {
  if (!isFinite(sec) || sec <= 0) return '';
  if (sec < 60) return Math.ceil(sec) + ' sn';
  if (sec < 3600) return Math.floor(sec / 60) + ' dk ' + Math.ceil(sec % 60) + ' sn';
  return Math.floor(sec / 3600) + ' sa ' + Math.floor((sec % 3600) / 60) + ' dk';
}
function fmtTime(ms) {
  return new Date(ms).toLocaleTimeString('tr-TR', { hour: '2-digit', minute: '2-digit' });
}
function fmtCode(c) { return c && c.length === 6 ? c.slice(0, 3) + ' ' + c.slice(3) : (c || ''); }
const platformLabel = { android: 'Android', windows: 'Windows', macos: 'macOS', linux: 'Linux' };
function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

// ---------- rendering ----------
function renderState() {
  const st = state.st;
  if (!st) return;
  $('deviceName').textContent = st.deviceName || '';
  const pill = $('statusPill');
  pill.className = 'pill ' + st.status;
  $('statusText').textContent = st.status === 'connected' ? 'Bağlı'
    : st.status === 'searching' ? (st.reconnecting ? 'Yeniden bağlanıyor' : 'Aranıyor') : 'Bağlı değil';

  renderMode(st);
  $('viewIdle').classList.toggle('hidden', st.status !== 'idle');
  $('viewSearching').classList.toggle('hidden', st.status !== 'searching');
  $('viewConnected').classList.toggle('hidden', st.status !== 'connected');

  if (st.status === 'searching') {
    const host = st.role === 'host';
    const paired = st.role === 'paired';
    $('hostBlock').classList.toggle('hidden', !host);
    $('joinBlock').classList.toggle('hidden', host || paired);
    $('pairedBlock').classList.toggle('hidden', !paired);
    $('pairedNames').textContent = (st.paired || []).map((d) => d.name).join(' · ');
    $('bigCode').textContent = fmtCode(st.code);
    $('joinCode').textContent = fmtCode(st.code);
    $('searchDetail').textContent = st.detail || 'Aranıyor…';
  }
  if (st.status === 'connected' && st.peer) {
    $('peerName').textContent = st.peer.name;
    $('peerAvatar').textContent = st.peer.platform === 'android' ? '📱' : '💻';
    const via = $('peerVia');
    via.textContent = { lan: 'Yerel ağ', bluetooth: 'Bluetooth' }[st.via] || 'İnternet · doğrudan';
    via.className = 'badge' + ({ lan: '', bluetooth: ' bt' }[st.via] ?? ' inet');
    $('peerPlatform').textContent = (platformLabel[st.peer.platform] || st.peer.platform || '') + (st.remote ? ' · ' + st.remote : '');
  }
  document.title = (state.unseen ? `(${state.unseen}) ` : '') + 'FastShare';
}

const btNotes = {
  unsupported: 'Bluetooth bu cihazda kullanılamıyor. Bluetooth modu macOS 13 ve sonrası ile Android 10 ve sonrasında çalışır.',
  starting: 'Bluetooth başlatılıyor… macOS izin isterse "İzin Ver"i seçin.',
  off: 'Bluetooth kapalı. Bluetooth\'u açın; FastShare kendiliğinden devam eder.',
  unauthorized: 'FastShare\'in Bluetooth izni yok: Sistem Ayarları → Gizlilik ve Güvenlik → Bluetooth bölümünde FastShare\'i açın, ardından FastShare\'i kapatıp yeniden açın.',
};

function fmtSeen(ms) {
  if (!ms) return '';
  const d = new Date(ms);
  const today = new Date();
  if (d.toDateString() === today.toDateString()) return 'bugün ' + fmtTime(ms);
  return d.toLocaleDateString('tr-TR', { day: 'numeric', month: 'short' });
}

function renderMode(st) {
  const bt = st.transport === 'bluetooth';
  for (const b of document.querySelectorAll('.seg-btn')) {
    const on = b.dataset.mode === st.transport;
    b.classList.toggle('on', on);
    b.setAttribute('aria-checked', on ? 'true' : 'false');
  }
  const unsupported = bt && st.bluetooth === 'unsupported';
  $('btPanel').classList.toggle('hidden', !bt);
  $('pairGrid').classList.toggle('hidden', unsupported);
  $('pairedCard').classList.toggle('hidden', unsupported);
  $('pairTitle').classList.toggle('hidden', unsupported);
  $('hintNetwork').classList.toggle('hidden', bt);
  $('hintBluetooth').classList.toggle('hidden', !bt || unsupported);
  if (!bt) return;
  const note = btNotes[st.bluetooth] || '';
  $('btNote').textContent = note;
  $('btNote').classList.toggle('hidden', !note);
  const paired = st.paired || [];
  $('pairedEmpty').classList.toggle('hidden', paired.length > 0);
  $('btnConnectPaired').classList.toggle('hidden', paired.length === 0);
  $('btnConnectPaired').disabled = st.bluetooth !== 'on';
  $('pairTitle').textContent = paired.length ? 'Yeni cihaz eşleştir' : 'İlk eşleştirme';
  const list = $('pairedList');
  list.replaceChildren();
  for (const d of paired) {
    const li = el('li', 'paired-item');
    const ic = el('div', 'paired-ic');
    ic.textContent = d.platform === 'android' ? '📱' : '💻';
    const body = el('div', 'body');
    body.append(el('div', 'title', d.name || 'Cihaz'));
    const seen = fmtSeen(d.lastSeen || d.added);
    body.append(el('div', 'sub', (platformLabel[d.platform] || d.platform || '') + (seen ? ' · son bağlantı ' + seen : '')));
    const rm = el('button', 'btn ghost small', 'Kaldır');
    rm.onclick = () => {
      if (!confirm(`"${d.name}" eşleşmesi kaldırılsın mı? Tekrar bağlanmak için yeniden kodla eşleştirmeniz gerekir.`)) return;
      api('/api/forget', { id: d.id }).catch((e) => toast(e.message, 'error'));
    };
    li.append(ic, body, rm);
    list.append(li);
  }
}

function renderItems() {
  const list = $('items');
  const items = [...state.items.values()].sort((a, b) => b.time - a.time);
  $('activity').classList.toggle('hidden', items.length === 0);
  const keep = new Set();
  let prev = null;
  for (const it of items) {
    keep.add(it.key);
    let node = list.querySelector(`[data-key="${CSS.escape(it.key)}"]`);
    if (!node) {
      node = el('li', 'item');
      node.dataset.key = it.key;
    }
    updateItem(node, it);
    const want = prev ? prev.nextSibling : list.firstChild;
    if (node !== want) list.insertBefore(node, want);
    prev = node;
  }
  for (const n of [...list.children]) if (!keep.has(n.dataset.key)) n.remove();
}

function updateItem(node, it) {
  node.replaceChildren();
  if (it.kind === 'text') {
    const t = it.data;
    node.className = 'item ' + t.dir;
    node.append(el('div', 'ic', t.dir === 'in' ? '💬' : '✉️'));
    const body = el('div', 'body');
    body.append(el('div', 'sub', (t.dir === 'in' ? 'Gelen metin' : 'Gönderilen metin') + ' · ' + fmtTime(t.time)
      + (t.dir === 'in' && state.settings && state.settings.autoCopy ? ' · panoya kopyalandı' : '')));
    body.append(el('div', 'text', t.text));
    node.append(body);
    const acts = el('div', 'actions');
    const b = el('button', 'btn ghost small', 'Kopyala');
    b.onclick = () => copyText(t.text);
    acts.append(b);
    node.append(acts);
    return;
  }
  const t = it.data;
  node.className = 'item ' + t.dir + ' ' + t.status;
  node.append(el('div', 'ic', t.dir === 'in' ? '⬇️' : '⬆️'));
  const body = el('div', 'body');
  body.append(el('div', 'title', (t.rel ? t.rel + '/' : '') + t.name));
  if (t.status === 'active') {
    const bar = el('div', 'bar' + (t.size < 0 ? ' indet' : ''));
    const fill = el('div');
    if (t.size > 0) fill.style.width = Math.min(100, (t.done / t.size) * 100).toFixed(1) + '%';
    bar.append(fill);
    body.append(bar);
    let sub = fmtBytes(t.done) + ' / ' + fmtBytes(t.size);
    if (t.speed > 0) {
      sub += ' · ' + fmtBytes(t.speed) + '/s';
      if (t.size > 0) sub += ' · ' + fmtEta((t.size - t.done) / t.speed) + ' kaldı';
    } else if (t.size >= 0 && t.done === t.size && t.dir === 'out') {
      sub += ' · onay bekleniyor';
    }
    body.append(el('div', 'sub', sub));
  } else {
    const label = { done: t.dir === 'in' ? 'Alındı' : 'Gönderildi', failed: 'Başarısız', canceled: 'İptal edildi' }[t.status] || t.status;
    body.append(el('div', 'sub', fmtBytes(t.size >= 0 ? t.size : t.done) + ' · ' + label
      + (t.error ? ' · ' + t.error : '') + ' · ' + fmtTime(t.time)));
  }
  node.append(body);
  const acts = el('div', 'actions');
  if (t.status === 'active') {
    const c = el('button', 'btn ghost small', 'İptal');
    c.onclick = () => api('/api/cancel', { id: t.id }).catch((e) => toast(e.message, 'error'));
    acts.append(c);
  } else if (t.status === 'done' && t.dir === 'in' && t.path) {
    const o = el('button', 'btn ghost small', 'Aç');
    o.onclick = () => api('/api/open', { id: t.id }).catch((e) => toast(e.message, 'error'));
    const r = el('button', 'btn ghost small', 'Klasörde göster');
    r.onclick = () => api('/api/reveal', { id: t.id }).catch((e) => toast(e.message, 'error'));
    acts.append(o, r);
  }
  node.append(acts);
}

function addEventItem(ev) {
  if (ev.type === 'text') {
    state.items.set('text:' + ev.text.id, { key: 'text:' + ev.text.id, kind: 'text', time: ev.text.time, data: ev.text });
  } else if (ev.type === 'transfer') {
    state.items.set('transfer:' + ev.transfer.id, { key: 'transfer:' + ev.transfer.id, kind: 'transfer', time: ev.transfer.time, data: ev.transfer });
  }
}

let renderPending = false;
function scheduleRender() {
  if (renderPending) return;
  renderPending = true;
  requestAnimationFrame(() => { renderPending = false; renderItems(); });
}

function notify(title, body) {
  if (!document.hidden) return;
  state.unseen++;
  renderState();
  if (state.settings && state.settings.notify !== false && 'Notification' in window && Notification.permission === 'granted' && localStorage.getItem('fs-notify') === '1') {
    try { new Notification(title, { body, icon: '/icon.svg' }); } catch (_) { /* ignore */ }
  }
}
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) { state.unseen = 0; renderState(); }
});

// ---------- server events ----------
let es;
function connectEvents() {
  es = new EventSource('/api/events');
  es.onmessage = (m) => {
    const ev = JSON.parse(m.data);
    switch (ev.type) {
      case 'snapshot':
        $('overlay').classList.add('hidden');
        state.st = ev.state;
        state.settings = ev.settings;
        state.items.clear();
        for (const it of ev.items || []) addEventItem(it);
        $('aboutLine').textContent = `FastShare ${ev.version} · ${platformLabel[ev.platform] || ev.platform}`;
        renderState();
        renderItems();
        break;
      case 'state': {
        const prev = state.st;
        state.st = ev.state;
        renderState();
        if (prev && prev.status !== 'connected' && ev.state.status === 'connected') {
          toast('Bağlandı: ' + ev.state.peer.name);
          notify('FastShare', 'Bağlandı: ' + ev.state.peer.name);
          if (state.queue.length) pumpQueue();
        }
        break;
      }
      case 'settings':
        state.settings = ev.settings;
        scheduleRender();
        break;
      case 'text':
        addEventItem(ev);
        scheduleRender();
        if (ev.text.dir === 'in') notify('Yeni metin', ev.text.text.slice(0, 120));
        break;
      case 'transfer': {
        const prev = state.items.get('transfer:' + ev.transfer.id);
        addEventItem(ev);
        scheduleRender();
        if (ev.transfer.dir === 'in' && ev.transfer.status === 'done' && (!prev || prev.data.status !== 'done')) {
          notify('Dosya alındı', ev.transfer.name);
        }
        break;
      }
      case 'notice':
        toast(ev.notice.message, ev.notice.level);
        break;
      case 'quit':
        showOverlay('FastShare kapatıldı', 'Bu sekmeyi kapatabilirsiniz.');
        es.close();
        break;
    }
  };
  es.onerror = () => {
    if (es.readyState === EventSource.CLOSED) {
      showOverlay('Bağlantı kesildi', 'FastShare programı kapalı görünüyor. Programı yeniden çalıştırın.');
      setTimeout(connectEvents, 3000);
    }
  };
}

function showOverlay(title, text) {
  $('overlayTitle').textContent = title;
  $('overlayText').textContent = text;
  $('overlay').classList.remove('hidden');
}

// ---------- connection method ----------
for (const b of document.querySelectorAll('.seg-btn')) {
  b.onclick = () => {
    const mode = b.dataset.mode;
    if (!state.st || state.st.transport === mode) return;
    api('/api/transport', { transport: mode })
      .then((r) => {
        if (r.settings) state.settings = r.settings;
        toast(mode === 'bluetooth' ? 'Bluetooth modu seçildi' : 'Wi-Fi / İnternet modu seçildi');
      })
      .catch((e) => toast(e.message, 'error'));
  };
}
$('btnConnectPaired').onclick = () => api('/api/connect-paired').catch((e) => toast(e.message, 'error'));

// ---------- pairing ----------
$('btnGenerate').onclick = () => api('/api/generate').catch((e) => toast(e.message, 'error'));
const codeInput = $('codeInput');
codeInput.addEventListener('input', () => {
  const d = codeInput.value.replace(/\D/g, '').slice(0, 6);
  codeInput.value = d.length > 3 ? d.slice(0, 3) + ' ' + d.slice(3) : d;
  $('btnJoin').disabled = d.length !== 6;
});
$('joinForm').onsubmit = (e) => {
  e.preventDefault();
  const code = codeInput.value.replace(/\D/g, '');
  if (code.length !== 6) return;
  api('/api/join', { code }).then(() => { codeInput.value = ''; $('btnJoin').disabled = true; })
    .catch((err) => toast(err.message, 'error'));
};
$('btnCancelSearch').onclick = () => api('/api/stop');
$('btnDisconnect').onclick = () => api('/api/stop');
$('btnCopyCode').onclick = () => copyText(state.st && state.st.code, 'Kod kopyalandı');

// ---------- text ----------
async function copyText(text, msg = 'Panoya kopyalandı') {
  if (!text) return;
  try {
    await navigator.clipboard.writeText(text);
    toast(msg);
  } catch (_) {
    api('/api/copy', { text }).then(() => toast(msg)).catch((e) => toast('Kopyalanamadı: ' + e.message, 'error'));
  }
}
function sendText() {
  const t = $('textInput').value;
  if (!t.trim()) return;
  api('/api/text', { text: t }).then(() => { $('textInput').value = ''; }).catch((e) => toast(e.message, 'error'));
}
$('btnSendText').onclick = sendText;
$('textInput').addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); sendText(); }
});
$('btnPaste').onclick = async () => {
  try {
    const t = await navigator.clipboard.readText();
    if (t) $('textInput').value = t;
    $('textInput').focus();
  } catch (_) {
    toast('Pano okunamadı; Ctrl+V ile yapıştırın.', 'warn');
    $('textInput').focus();
  }
};

// ---------- files ----------
function enqueue(entries) {
  for (const e of entries) state.queue.push(e);
  updateQueueInfo();
  pumpQueue();
}
function updateQueueInfo() {
  const n = state.queue.length + (state.sending ? 1 : 0);
  $('queueInfo').textContent = n > 1 ? `${n} dosya gönderiliyor/sırada` : '';
}
async function pumpQueue() {
  if (state.sending) return;
  if (!state.st || state.st.status !== 'connected') {
    if (state.queue.length) toast('Bağlantı bekleniyor; dosyalar bağlanınca gönderilecek.', 'warn');
    return;
  }
  state.sending = true;
  while (state.queue.length && state.st.status === 'connected') {
    const { file, rel } = state.queue.shift();
    updateQueueInfo();
    const q = new URLSearchParams({ name: file.name, rel: rel || '', size: String(file.size) });
    try {
      const res = await fetch('/api/send?' + q, { method: 'POST', headers: { 'X-FastShare': '1' }, body: file });
      if (!res.ok) {
        const d = await res.json().catch(() => ({}));
        if (d.error && !/İptal/.test(d.error)) toast(file.name + ': ' + d.error, 'error');
      }
    } catch (e) {
      toast(file.name + ': ' + e.message, 'error');
    }
  }
  state.sending = false;
  updateQueueInfo();
}

$('btnFiles').onclick = () => $('fileInput').click();
$('btnFolder').onclick = () => $('folderInput').click();
$('fileInput').onchange = (e) => {
  enqueue([...e.target.files].map((file) => ({ file, rel: '' })));
  e.target.value = '';
};
$('folderInput').onchange = (e) => {
  enqueue([...e.target.files].map((file) => {
    const p = file.webkitRelativePath || file.name;
    return { file, rel: p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '' };
  }));
  e.target.value = '';
};

function readEntry(entry, path, out) {
  return new Promise((resolve) => {
    if (entry.isFile) {
      entry.file((file) => { out.push({ file, rel: path }); resolve(); }, () => resolve());
    } else if (entry.isDirectory) {
      const reader = entry.createReader();
      const sub = path ? path + '/' + entry.name : entry.name;
      const all = [];
      const readBatch = () => reader.readEntries(async (batch) => {
        if (!batch.length) {
          for (const c of all) await readEntry(c, sub, out);
          resolve();
        } else { all.push(...batch); readBatch(); }
      }, () => resolve());
      readBatch();
    } else resolve();
  });
}

const dz = $('dropZone');
['dragenter', 'dragover'].forEach((t) => document.addEventListener(t, (e) => {
  if (!state.st || state.st.status !== 'connected') return;
  e.preventDefault();
  dz.classList.add('over');
}));
['dragleave', 'drop'].forEach((t) => document.addEventListener(t, (e) => {
  if (t === 'dragleave' && e.relatedTarget) return;
  dz.classList.remove('over');
}));
document.addEventListener('drop', async (e) => {
  if (!state.st || state.st.status !== 'connected') return;
  e.preventDefault();
  const items = [...(e.dataTransfer.items || [])];
  const out = [];
  const entries = items.map((i) => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean);
  if (entries.length) {
    for (const en of entries) await readEntry(en, '', out);
  } else {
    for (const f of e.dataTransfer.files) out.push({ file: f, rel: '' });
  }
  if (out.length) enqueue(out);
});

// Paste a screenshot or files anywhere to send them.
document.addEventListener('paste', (e) => {
  if (!state.st || state.st.status !== 'connected') return;
  const active = document.activeElement;
  if (active && (active.tagName === 'TEXTAREA' || active.tagName === 'INPUT')) return;
  const files = [...(e.clipboardData.files || [])];
  if (files.length) {
    e.preventDefault();
    enqueue(files.map((f) => {
      const name = f.name === 'image.png' ? `ekran-${new Date().toISOString().replace(/[:.]/g, '-')}.png` : f.name;
      return { file: new File([f], name, { type: f.type }), rel: '' };
    }));
    return;
  }
  const t = e.clipboardData.getData('text');
  if (t) { e.preventDefault(); $('textInput').value = t; $('textInput').focus(); }
});

// ---------- activity ----------
$('btnClear').onclick = () => api('/api/clear');
$('btnOpenFolder').onclick = () => api('/api/open-folder').catch((e) => toast(e.message, 'error'));

// ---------- settings ----------
$('btnSettings').onclick = () => {
  const s = state.settings;
  if (!s) return;
  $('setName').value = s.deviceName;
  for (const r of document.querySelectorAll('input[name=recv]')) r.checked = r.value === s.receiveMode;
  $('recvUsbRow').classList.toggle('hidden', !s.portable);
  $('recvTransloc').classList.toggle('hidden', !s.translocated);
  $('setCustom').value = s.customDir || '';
  $('setAutoCopy').checked = s.autoCopy;
  $('setInternet').checked = s.internet;
  $('setNotify').checked = localStorage.getItem('fs-notify') === '1' && 'Notification' in window && Notification.permission === 'granted';
  $('recvNow').textContent = 'Şu anki klasör: ' + s.receiveDir;
  $('settingsDlg').showModal();
};
$('btnBrowse').onclick = async () => {
  try {
    const r = await api('/api/pick-folder');
    if (r.path) {
      $('setCustom').value = r.path;
      document.querySelector('input[name=recv][value=custom]').checked = true;
    }
  } catch (e) { toast(e.message, 'warn', 5000); }
};
$('setCustom').addEventListener('input', () => {
  document.querySelector('input[name=recv][value=custom]').checked = true;
});
$('setNotify').onchange = async (e) => {
  if (e.target.checked && 'Notification' in window && Notification.permission !== 'granted') {
    const p = await Notification.requestPermission();
    e.target.checked = p === 'granted';
  }
};
$('btnSaveSettings').onclick = async (e) => {
  e.preventDefault();
  const mode = (document.querySelector('input[name=recv]:checked') || {}).value || 'downloads';
  localStorage.setItem('fs-notify', $('setNotify').checked ? '1' : '0');
  try {
    const r = await api('/api/settings', {
      deviceName: $('setName').value,
      receiveMode: mode,
      customDir: $('setCustom').value,
      autoCopy: $('setAutoCopy').checked,
      internet: $('setInternet').checked,
    });
    state.settings = r.settings;
    $('settingsDlg').close();
    toast('Ayarlar kaydedildi');
  } catch (err) { toast(err.message, 'error'); }
};

$('btnQuit').onclick = () => {
  const busy = state.st && state.st.status !== 'idle';
  if (busy && !confirm('FastShare kapatılsın mı? Bağlantı sonlandırılacak.')) return;
  api('/api/quit').then(() => showOverlay('FastShare kapatıldı', 'Bu sekmeyi kapatabilirsiniz. USB belleği artık güvenle çıkarabilirsiniz.'));
};

connectEvents();
