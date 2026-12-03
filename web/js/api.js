// Truy cập máy host: trực tiếp (Android, trình duyệt mở từ host) hoặc qua máy chủ web trên NAS.

export const LS = {
  get(k, d) { try { const v = localStorage.getItem(k); return v == null ? d : JSON.parse(v); } catch { return d; } },
  set(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch {} },
  del(k) { try { localStorage.removeItem(k); } catch {} },
};

export const env = {
  mode: 'direct',      // 'direct' | 'nas'
  native: !!window.TailDeskNative, // chạy trong app Android/ChromeOS
  selfHost: null,      // khi trang được mở từ chính máy host
  pcClient: false,     // cửa sổ "Kết nối tới máy khác" của TailDesk trên PC
};

const uid = () => Math.random().toString(36).slice(2, 10);

export async function detectEnv() {
  if (env.native) return;
  try {
    const r = await fetch('nas/api/hosts', { cache: 'no-store' });
    if (r.ok && (r.headers.get('content-type') || '').includes('json')) { env.mode = 'nas'; return; }
  } catch {}
  try {
    const r = await fetch('api/info', { cache: 'no-store' });
    if (r.ok) {
      const j = await r.json();
      if (j.app === 'taildesk') env.pcClient = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);
      if (j.app === 'taildesk') env.selfHost = { address: location.hostname, port: +location.port || (location.protocol === 'https:' ? 443 : 80), hostId: j.id, name: j.name };
    }
  } catch {}
}

// ---------- Danh sách máy ----------
export async function listHosts() {
  if (env.mode === 'nas') {
    const r = await fetch('nas/api/hosts', { cache: 'no-store' });
    return r.ok ? (await r.json()).map(h => +h.port === 41990 ? { ...h, port: 4199 } : h) : [];
  }
  let hosts = LS.get('td.hosts', []);
  // Từ bản 1.4.0 máy tính dùng cổng 4199 (trước là 41990): máy đã lưu với cổng mặc định cũ được chuyển theo.
  if (hosts.some(h => +h.port === 41990)) { hosts = hosts.map(h => +h.port === 41990 ? { ...h, port: 4199 } : h); LS.set('td.hosts', hosts); }
  if (env.pcClient) return hosts; // trên PC không tự thêm chính máy này vào danh sách
  if (env.selfHost && !hosts.some(h => h.address === env.selfHost.address && +h.port === env.selfHost.port)) {
    hosts.unshift({ id: uid(), name: env.selfHost.name, address: env.selfHost.address, port: env.selfHost.port });
    LS.set('td.hosts', hosts);
  }
  return hosts;
}

export async function saveHost(h) {
  h = { ...h, port: +h.port || 4199, address: h.address.trim() };
  if (env.mode === 'nas') {
    const r = await fetch('nas/api/hosts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(h) });
    if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || 'Không lưu được');
    return r.json();
  }
  const hosts = LS.get('td.hosts', []);
  if (!h.id) h.id = uid();
  const i = hosts.findIndex(x => x.id === h.id);
  if (i >= 0) hosts[i] = { ...hosts[i], ...h }; else hosts.push(h);
  LS.set('td.hosts', hosts);
  return h;
}

export async function removeHost(h) {
  if (env.mode === 'nas') { await fetch('nas/api/hosts/' + encodeURIComponent(h.id), { method: 'DELETE' }); return; }
  LS.set('td.hosts', LS.get('td.hosts', []).filter(x => x.id !== h.id));
}

// ---------- Gọi API của host ----------
export function hostPart(a) { return a.includes(':') && !a.startsWith('[') ? `[${a}]` : a; }

// Trang web chạy HTTPS chỉ được gọi HTTPS (trình duyệt chặn http). Máy tính chạy TailDesk từ bản
// 1.2.4 nhận cả hai trên cùng một cổng. Ứng dụng Android không bị giới hạn này nên vẫn dùng http.
const secureWeb = () => !env.native && location.protocol === 'https:';
export const hostBase = h => `${secureWeb() ? 'https' : 'http'}://${hostPart(h.address)}:${h.port || 4199}`;

// Đường tới máy host. Bản web trên NAS thử gọi THẲNG từ trình duyệt trước (giống app Android),
// vì NAS thường không tự đi được tới địa chỉ Tailscale 100.x; không được thì mới nhờ NAS chuyển tiếp.
const route = {}; // h.id → 'direct' | 'proxy' (đường đã chạy được)
function routes(h) {
  const direct = ['direct', hostBase(h)];
  if (env.mode !== 'nas') return [direct];
  const proxy = ['proxy', `proxy/${encodeURIComponent(h.id)}`];
  return route[h.id] === 'proxy' ? [proxy, direct] : [direct, proxy];
}
export const routeOf = h => route[h.id] || '';

const tokKey = h => 'td.tok.' + (LS.get('td.hid.' + h.id, '') || h.id);
export const getToken = h => LS.get(tokKey(h), '');
export const setToken = (h, t) => LS.set(tokKey(h), t);
export const forgetToken = h => LS.del(tokKey(h));

export async function call(h, path, { method = 'GET', body, timeout = 6000 } = {}) {
  const list = routes(h);
  let last;
  for (let i = 0; i < list.length; i++) {
    const [name, base] = list[i];
    // Chưa biết đường nào chạy: thử đường đầu nhanh thôi để còn kịp thử đường kia.
    const tmo = list.length > 1 && !route[h.id] && i === 0 ? Math.min(timeout, 2500) : timeout;
    try {
      const j = await callVia(h, base, path, { method, body, timeout: tmo });
      route[h.id] = name;
      return j;
    } catch (e) {
      last = e;
      if (!e.offline) { route[h.id] = name; throw e; } // máy có trả lời (ví dụ sai mã PIN) → không thử đường khác
    }
  }
  delete route[h.id];
  if (secureWeb()) last.message += env.mode === 'nas'
    ? ' Trang đang chạy HTTPS: hãy nhập máy tính bằng tên Tailscale (…ts.net) đã có chứng chỉ, hoặc bằng địa chỉ LAN mà NAS tới được.'
    : ' Trang đang chạy HTTPS: máy tính kia cần TailDesk 1.2.4 trở lên và nên nhập bằng tên Tailscale (…ts.net).';
  throw last;
}

async function callVia(h, base, path, { method, body, timeout }) {
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), timeout);
  const headers = {};
  const tok = getToken(h);
  if (tok) headers.Authorization = 'Bearer ' + tok;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  try {
    const r = await fetch(base + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: ctl.signal, cache: 'no-store' });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) { const e = new Error(j.error || `Lỗi ${r.status}`); e.status = r.status; e.offline = r.status === 502 || r.status === 504; throw e; }
    return j;
  } catch (e) {
    if (e.name === 'AbortError') { const x = new Error('Máy không phản hồi. Kiểm tra máy đã bật, TailDesk đang chạy và cùng mạng/Tailscale.'); x.offline = true; throw x; }
    if (e instanceof TypeError) { const x = new Error('Không kết nối được tới máy này.'); x.offline = true; throw x; }
    throw e;
  } finally { clearTimeout(t); }
}

export async function info(h) {
  const j = await call(h, '/api/info', { timeout: 3500 });
  if (j.id) {
    // Nhớ ID thật của host để token gắn với máy, không phụ thuộc địa chỉ.
    const oldKey = tokKey(h);
    LS.set('td.hid.' + h.id, j.id);
    const newKey = tokKey(h);
    if (oldKey !== newKey && LS.get(oldKey, '') && !LS.get(newKey, '')) LS.set(newKey, LS.get(oldKey, ''));
  }
  return j;
}

export async function pair(h, pin, name) {
  const j = await call(h, '/api/pair', { method: 'POST', body: { pin, name } });
  if (j.hostId) LS.set('td.hid.' + h.id, j.hostId);
  setToken(h, j.token);
  return j;
}

export function deviceName() {
  const saved = LS.get('td.devname', '');
  if (saved) return saved;
  const ua = navigator.userAgent;
  let n = /CrOS/.test(ua) ? 'Chromebook' : /Android/.test(ua) ? 'Android' : /iPad|iPhone/.test(ua) ? 'iPad/iPhone' : /Windows/.test(ua) ? 'Máy Windows' : /Mac/.test(ua) ? 'Mac' : 'Trình duyệt';
  const m = ua.match(/Android [\d.]+; ([^;)]+)/);
  if (m && !/K$/.test(m[1])) n = m[1].trim();
  return n + (env.mode === 'nas' ? ' (web NAS)' : '');
}
