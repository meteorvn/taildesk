// TailDesk – giao diện client (web, NAS, Android, Chromebook)
import * as api from './api.js';
import { einkDevice } from './input.js';
import { Session, decodableCodecs, slowCodecs, markSlowCodec, clearSlowCodecs, chroma444 } from './session.js';
import { InputController, KeyboardController } from './input.js';
import { GamepadBridge } from './gamepad.js';
import { FileXfer, bindPanel, dropEntries, filesOf, fmtSize, localClip, saveBlobAs } from './files.js';

const $ = s => document.querySelector(s);
const VERSION = '1.5.5';
const isTouch = matchMedia('(pointer: coarse)').matches || navigator.maxTouchPoints > 0;
document.body.classList.toggle('touch', isTouch);
if ((matchMedia('(any-pointer: fine)').matches && !/Android/.test(navigator.userAgent)) || window.TailDeskNative?.hasMouse?.()) document.body.classList.add('has-mouse');

// ---------- Cài đặt ----------
const DEFAULTS = {
  codec: 'auto', fps: 60, kbps: 20000, resolution: 'native', mode: 'gaming', audio: true,
  touchMode: 'touchpad', penMode: 'ink', touchpadSpeed: 1.4, scrollSpeed: 3, showStats: false,
  colorAccurate: false, autoFullscreen: isTouch, scrollWhenZoomed: false,
  autoKeyboard: 'off', keyMode: 'device', drawCursor: isTouch, smooth: 'auto', audioOut: 'both', micDefault: true, camQuality: 'mid', penTrail: true, gamepad: true, displayMode: 'ask', localZoom: true, edgeRelease: true, dragOut: true, lite: 'auto', autoAdapt: true, abr: true, direct: false,
};
const settings = { ...DEFAULTS, ...api.LS.get('td.settings', {}) };
const saveSettings = () => { api.LS.set('td.settings', settings); applyLite(); };
// Bản 1.4.3: bàn phím ảo mặc định KHÔNG tự hiện (bấm nút Bàn phím khi cần). Cài đặt cũ được chuyển một lần; muốn tự hiện thì bật lại trong Cài đặt.
// Bản 1.4.3: thử "truyền trực tiếp" mặc định TẮT. Khi Tailscale đã phải đi vòng thì đường này gần như luôn thất bại (cùng
// một lý do: NAT/tường lửa hai phía đều khó) mà lại làm mỗi lần kết nối chậm thêm 7 giây.
if (!api.LS.get('td.mig142', 0)) { api.LS.set('td.mig142', 1); if (settings.direct) { settings.direct = false; api.LS.set('td.settings', settings); } }
if (!api.LS.get('td.mig140', 0)) { api.LS.set('td.mig140', 1); if (settings.autoKeyboard !== 'off') { settings.autoKeyboard = 'off'; api.LS.set('td.settings', settings); } }
let netDiag = null; // kết luận chẩn đoán mạng của máy tính (khi Tailscale đi vòng)
const IS_DUAL = !!new URLSearchParams(location.search).get('dual'); // cửa sổ phụ (màn hình thêm) do cửa sổ chính mở
// Chế độ nhẹ: tắt hiệu ứng làm mờ/đổ bóng/chuyển động (tốn GPU khi chồng lên video) trên máy yếu như Chromebook ARM.
const weakDevice = /CrOS/.test(navigator.userAgent) && /aarch64|arm/i.test(navigator.userAgent) || (navigator.hardwareConcurrency || 8) <= 4;
const liteOn = () => settings.lite === 'on' || (settings.lite !== 'off' && weakDevice);
function applyLite() { document.body.classList.toggle('lite', liteOn()); }
// Mã của tab/cửa sổ này: kết nối lại từ đúng tab thì thay phiên cũ, tab khác thì chạy song song (xem handleSession trên host).
const TAB = (() => { const fresh = () => [...crypto.getRandomValues(new Uint8Array(6))].map(b => b.toString(16).padStart(2, '0')).join(''); try { if (new URLSearchParams(location.search).get('dual')) { const v = fresh(); sessionStorage.setItem('td.tab', v); return v; } /* cửa sổ mở bằng window.open thừa hưởng sessionStorage của cửa sổ gốc: phải đổi mã */ return sessionStorage.getItem('td.tab') || (() => { const v = [...crypto.getRandomValues(new Uint8Array(6))].map(b => b.toString(16).padStart(2, '0')).join(''); sessionStorage.setItem('td.tab', v); return v; })(); } catch { return Math.random().toString(16).slice(2, 14); } })();
// Chống xé hình: "auto" bật khi bitrate thấp (≤ 10 Mbps)
const smoothOn = (mode = settings.smooth, kbps = settings.kbps) => mode === 'on' || (mode === 'auto' && kbps <= 10000);
const cmpVer = (a, b) => { const x = String(a).split('.').map(Number), y = String(b).split('.').map(Number); for (let i = 0; i < 3; i++) if ((x[i] || 0) !== (y[i] || 0)) return (x[i] || 0) - (y[i] || 0); return 0; };
applyLite();
const AUDIO_OUT = [['client', '📱 Thiết bị này'], ['host', '🖥️ Máy tính'], ['both', 'Cả hai']];

// Độ phân giải thật của màn hình thiết bị (điểm ảnh vật lý, số chẵn; thiết bị cảm ứng tính theo chiều ngang).
function clientScreen() {
  const dpr = window.devicePixelRatio || 1;
  let w = Math.round(screen.width * dpr), h = Math.round(screen.height * dpr);
  if (isTouch && h > w) [w, h] = [h, w];
  return [w & ~1, h & ~1];
}

function resolutionLimit(r) {
  const dpr = window.devicePixelRatio || 1;
  switch (r) {
    case 'fit': {
      const a = Math.round(screen.width * dpr), b = Math.round(screen.height * dpr);
      return [Math.max(a, b), Math.min(a, b)];
    }
    case '2160': return [3840, 2160];
    case '1440': return [2560, 1440];
    case '1080': return [1920, 1080];
    case '720': return [1280, 720];
    default: return [0, 0];
  }
}

// ---------- Tiện ích giao diện ----------
function toast(msg, ms = 3200) {
  const t = $('#toast');
  t.textContent = msg; t.classList.remove('hidden');
  clearTimeout(toast.t); toast.t = setTimeout(() => t.classList.add('hidden'), ms);
}
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

let sheetClose = null;
function openSheet(html, onMount) {
  const sh = $('#sheet');
  sh.innerHTML = html;
  sh.classList.remove('hidden');
  $('#sheetBackdrop').classList.remove('hidden');
  return new Promise(resolve => {
    sheetClose = v => { sh.classList.add('hidden'); $('#sheetBackdrop').classList.add('hidden'); sh.innerHTML = ''; sheetClose = null; resolve(v); };
    onMount?.(sh, sheetClose);
    sh.querySelector('[autofocus]')?.focus();
  });
}
$('#sheetBackdrop').addEventListener('click', () => sheetClose?.(null));
const closeSheet = v => sheetClose?.(v);

function seg(name, options, value) {
  return `<div class="seg" data-seg="${name}">${options.map(([v, l]) => `<button type="button" data-v="${v}" class="${String(v) === String(value) ? 'on' : ''}">${l}</button>`).join('')}</div>`;
}
function bindSegs(root, onChange) {
  root.querySelectorAll('.seg').forEach(s => s.addEventListener('click', e => {
    const b = e.target.closest('button'); if (!b) return;
    s.querySelectorAll('button').forEach(x => x.classList.toggle('on', x === b));
    onChange(s.dataset.seg, b.dataset.v);
  }));
}
const fmtMbps = k => (k / 1000).toFixed(k < 10000 ? 1 : 0) + ' Mbps';

// ================= TRANG CHỦ =================
const PC_ICON = '<svg viewBox="0 0 24 24"><rect x="2.5" y="4" width="19" height="12.5" rx="2"/><path d="M8 20.5h8M12 16.5v4"/></svg>';

async function renderHome() {
  const list = $('#hostList');
  let hosts = [];
  try { hosts = await api.listHosts(); } catch (e) { toast(e.message); }
  if (!hosts.length) {
    list.innerHTML = `<div class="empty">Chưa có máy tính nào.<br><small>Cài <b>TailDesk Host</b> trên máy Windows, sau đó bấm “Thêm máy tính” và nhập địa chỉ hiện trong bảng điều khiển của máy đó.</small></div>`;
    return;
  }
  list.innerHTML = hosts.map(h => `
    <article class="host-card" data-id="${esc(h.id)}">
      <div class="hc-top">
        <div class="pc-icon">${PC_ICON}</div>
        <div style="min-width:0">
          <div class="hc-name"><span class="dot" data-dot></span>${esc(h.name || h.address)}</div>
          <div class="hc-addr">${esc(h.address)}:${h.port || 4199}</div>
        </div>
      </div>
      <div class="hc-meta" data-meta><span class="chip">Đang kiểm tra…</span></div>
      <div class="hc-actions">
        <button class="btn grow" data-act="connect">Kết nối</button>
        <button class="btn ghost hc-more" data-act="more" title="Tuỳ chọn">⋯</button>
      </div>
    </article>`).join('');
  list.querySelectorAll('.host-card').forEach(card => {
    const h = hosts.find(x => x.id === card.dataset.id);
    card.querySelector('[data-act=connect]').onclick = () => connect(h);
    card.querySelector('[data-act=more]').onclick = () => hostMenu(h);
    probeCard(h, card);
  });
}

async function probeCard(h, card) {
  const meta = card.querySelector('[data-meta]'), dot = card.querySelector('[data-dot]');
  try {
    const i = await api.info(h);
    dot.classList.add('on');
    const chips = [];
    const viaTs = /^100\.|\.ts\.net$|^fd7a:/i.test(h.address);
    chips.push(`<span class="chip">${viaTs ? 'Tailscale' : 'LAN'}</span>`);
    if (i.authorized) chips.push(`<span class="chip ok">${i.caller?.via === 'tailscale' ? 'Đã cho phép qua Tailscale' : 'Đã ghép nối'}</span>`);
    else chips.push(`<span class="chip warn">Cần mã ghép nối</span>`);
    if (i.busy) chips.push(`<span class="chip warn">Đang có người dùng</span>`);
    if (i.codecs?.length) chips.push(`<span class="chip">${i.codecs.map(c => c.toUpperCase()).join(' · ')}</span>`);
    if (i.monitors?.length > 1) chips.push(`<span class="chip">${i.monitors.length} màn hình</span>`);
    if (i.version && cmpVer(i.version, VERSION) > 0) chips.push(`<span class="chip warn" title="Máy tính đang chạy bản ${esc(i.version)}">Bản ở thiết bị này cũ hơn máy tính (${VERSION} < ${esc(i.version)})</span>`);
    meta.innerHTML = chips.join('');
    if (i.name && i.name !== h.name && !h.customName) { h.name = i.name; card.querySelector('.hc-name').lastChild.textContent = i.name; api.saveHost(h).catch(() => {}); }
  } catch (e) {
    meta.innerHTML = `<span class="chip off" title="${esc(e.message)}">Không trực tuyến</span>`;
  }
}

async function hostMenu(h) {
  const act = await openSheet(`
    <h2>${esc(h.name || h.address)}</h2><p class="sub">${esc(h.address)}:${h.port || 4199}</p>
    <div class="menu-list">
      <button data-v="edit">✏️ Sửa tên / địa chỉ</button>
      <button data-v="pair">🔑 Ghép nối lại bằng mã PIN</button>
      <button data-v="forget">🧹 Quên quyền truy cập trên thiết bị này</button>
      ${needsHttps() ? '<button data-v="https">🔒 Mở bản HTTPS (để dùng camera, micro)</button>' : ''}
      <button data-v="remove" class="danger">🗑️ Xoá khỏi danh sách</button>
    </div>`, (sh, close) => sh.querySelectorAll('[data-v]').forEach(b => b.onclick = () => close(b.dataset.v)));
  if (act === 'edit') editHost(h);
  if (act === 'https') httpsSheet(h, null, 'Mở bản HTTPS');
  if (act === 'pair') { api.forgetToken(h); if (await pairDialog(h)) toast('Đã ghép nối'); renderHome(); }
  if (act === 'forget') { api.forgetToken(h); toast('Đã xoá mã truy cập đã lưu'); renderHome(); }
  if (act === 'remove') { await api.removeHost(h); renderHome(); }
}

async function editHost(h = {}) {
  const res = await openSheet(`
    <h2>${h.id ? 'Sửa máy tính' : 'Thêm máy tính'}</h2>
    <p class="sub">Địa chỉ hiện trong bảng điều khiển TailDesk trên máy Windows.</p>
    <form id="hostForm">
      <div class="field"><label>Địa chỉ IP hoặc tên máy</label>
        <input type="text" name="address" required autofocus inputmode="url" placeholder="192.168.1.20 hoặc may-ban.tail1234.ts.net" value="${esc(h.address || '')}">
        <div class="hint">Trong nhà: dùng IP mạng LAN. Ở ngoài: dùng IP 100.x.x.x hoặc tên máy Tailscale (cần bật Tailscale trên thiết bị này).</div></div>
      <div class="row2">
        <div class="field"><label>Tên hiển thị (tuỳ chọn)</label><input type="text" name="name" value="${esc(h.customName ? h.name : '')}" placeholder="Tự lấy từ máy"></div>
        <div class="field"><label>Cổng</label><input type="number" name="port" value="${h.port || 4199}" min="1" max="65535"></div>
      </div>
      <div id="formErr"></div>
      <div class="sheet-actions"><button type="button" class="btn ghost" data-cancel>Huỷ</button><button class="btn" type="submit">Lưu</button></div>
    </form>`, (sh, close) => {
    sh.querySelector('[data-cancel]').onclick = () => close(null);
    sh.querySelector('#hostForm').onsubmit = async e => {
      e.preventDefault();
      const f = new FormData(e.target);
      const nh = { ...h, address: f.get('address').trim(), port: +f.get('port') || 4199 };
      const nm = f.get('name').trim();
      if (nm) { nh.name = nm; nh.customName = true; } else { nh.customName = false; }
      const btn = e.target.querySelector('[type=submit]'); btn.disabled = true; btn.textContent = 'Đang kiểm tra…';
      try {
        const i = await api.info(nh);
        if (api.env.pcClient && i.id === api.env.selfHost?.hostId) {
          sh.querySelector('#formErr').innerHTML = '<div class="err">Đây là địa chỉ của chính máy này. Hãy nhập địa chỉ của máy tính khác đang chạy TailDesk.</div>';
          btn.disabled = false; btn.textContent = 'Lưu';
          return;
        }
        if (!nm) nh.name = i.name;
      }
      catch (err) { if (!nh.name) nh.name = nh.address; toast('Chưa kết nối được – vẫn lưu lại. ' + err.message, 4500); }
      try { close(await api.saveHost(nh)); } catch (err) { sh.querySelector('#formErr').innerHTML = `<div class="err">${esc(err.message)}</div>`; btn.disabled = false; btn.textContent = 'Lưu'; }
    };
  });
  if (res) renderHome();
}

async function pairDialog(h, info) {
  return openSheet(`
    <h2>Ghép nối với ${esc(info?.name || h.name || h.address)}</h2>
    <p class="sub">Mở <b>TailDesk</b> trên máy tính (biểu tượng ở góc phải thanh Taskbar) và nhập mã 6 số đang hiện.
    ${info?.tailscaleAuto ? '<br>Hoặc đăng nhập Tailscale trên thiết bị này bằng <b>cùng tài khoản</b> với máy tính để vào thẳng, không cần mã.' : ''}</p>
    <form id="pairForm">
      <div class="field"><input type="text" class="pin-input" name="pin" inputmode="numeric" autocomplete="one-time-code" maxlength="7" required autofocus placeholder="••••••"></div>
      <div class="field"><label>Tên thiết bị này</label><input type="text" name="name" value="${esc(api.deviceName())}"></div>
      <div id="pairErr"></div>
      <div class="sheet-actions"><button type="button" class="btn ghost" data-cancel>Huỷ</button><button class="btn" type="submit">Ghép nối</button></div>
    </form>`, (sh, close) => {
    sh.querySelector('[data-cancel]').onclick = () => close(false);
    sh.querySelector('#pairForm').onsubmit = async e => {
      e.preventDefault();
      const f = new FormData(e.target);
      const btn = e.target.querySelector('[type=submit]'); btn.disabled = true;
      try {
        api.LS.set('td.devname', f.get('name').trim());
        await api.pair(h, f.get('pin').replace(/\D/g, ''), f.get('name').trim());
        close(true);
      } catch (err) {
        sh.querySelector('#pairErr').innerHTML = `<div class="err">${esc(err.message)}</div>`;
        btn.disabled = false;
      }
    };
  });
}

// ---------- Bản web bảo mật (HTTPS) ----------
// Trình duyệt chỉ cho trang web dùng camera, micro, clipboard khi trang chạy HTTPS (hoặc localhost).
const needsHttps = () => !api.env.native && !window.isSecureContext;

async function copyText(t) {
  try { await navigator.clipboard.writeText(t); return true; } catch {}
  try { // trang http không có navigator.clipboard → dùng cách cũ
    const ta = document.createElement('textarea'); ta.value = t; ta.style.cssText = 'position:fixed;opacity:0';
    document.body.appendChild(ta); ta.select(); const ok = document.execCommand('copy'); ta.remove(); return ok;
  } catch { return false; }
}

function httpsLinks(h, inf) {
  const port = h.port || 4199, name = inf?.https?.name || '', out = [];
  if (name) out.push({ url: `https://${name}:${port}/?https=1`, label: `${name}:${port}`, note: 'Qua Tailscale · không có cảnh báo' });
  if (h.address.toLowerCase() !== name.toLowerCase()) out.push({ url: `https://${api.hostPart(h.address)}:${port}/?https=1`, label: `${h.address}:${port}`, note: 'Trình duyệt cảnh báo lần đầu: chọn “Nâng cao” → “Tiếp tục truy cập”' });
  return out;
}

async function httpsSheet(h, inf, title) {
  if (!inf && h) { try { inf = await api.info(h); } catch {} }
  const links = h && inf?.https ? httpsLinks(h, inf) : [];
  const FLAG = 'chrome://flags/#unsafely-treat-insecure-origin-as-secure';
  await openSheet(`
    <h2>${esc(title)}</h2>
    <p class="sub">Trình duyệt chỉ cho trang web dùng camera, micro và clipboard khi địa chỉ bắt đầu bằng <b>https://</b>. Trang này đang chạy http://. Chọn một trong các cách dưới đây.</p>
    <div class="help">
      <h3>Cách 1 · Mở bản HTTPS của máy tính</h3>
      ${links.length ? `<div class="menu-list">${links.map(l => `<a href="${esc(l.url)}"><b>https://${esc(l.label)}</b><small>${l.note}</small></a>`).join('')}</div>
        <p>Trang mới do chính máy tính phục vụ. Bấm “Kết nối” ở đó rồi bật camera hoặc micro.${session ? ' Phiên đang chạy sẽ ngắt.' : ''}
        ${inf.https.name ? '' : 'Muốn không còn cảnh báo: bật <b>HTTPS Certificates</b> trong trang quản trị Tailscale (mục DNS), rồi bật “Dùng chứng chỉ HTTPS của Tailscale” trong TailDesk trên máy tính.'}</p>`
      : `<p>${inf ? 'Máy tính đang chạy TailDesk bản cũ, chưa có HTTPS. Hãy cập nhật TailDesk trên máy tính lên bản 1.2.4 trở lên.' : 'Chưa liên lạc được với máy tính để lấy địa chỉ HTTPS.'}</p>`}
      <h3>Cách 2 · Cho phép riêng trang này trong Chrome</h3>
      <ul><li>Mở thẻ mới, nhập <b>${FLAG}</b></li>
      <li>Dán <b>${esc(location.origin)}</b> vào ô, chọn <b>Enabled</b>, rồi bấm <b>Relaunch</b></li></ul>
      <div class="sheet-actions" style="justify-content:flex-start;margin-top:8px"><button class="btn ghost mini" data-copy="${FLAG}">Chép địa chỉ cài đặt</button><button class="btn ghost mini" data-copy="${esc(location.origin)}">Chép địa chỉ trang này</button></div>
      <h3>Cách 3 · Dùng ứng dụng TailDesk</h3>
      <p>Ứng dụng Android (chạy được trên Chromebook) và ứng dụng Windows dùng được camera, micro mà không cần HTTPS.</p>
    </div>
    <div class="sheet-actions"><button class="btn" data-close>Đóng</button></div>`, (sh, close) => {
    sh.querySelector('[data-close]').onclick = () => close();
    sh.querySelectorAll('[data-copy]').forEach(b => b.onclick = async () => toast(await copyText(b.dataset.copy) ? 'Đã chép ' + b.dataset.copy : b.dataset.copy, 4000));
    sh.querySelectorAll('a[href]').forEach(a => a.addEventListener('click', () => { if (session) endSession(); })); // ngắt gọn phiên cũ trước khi rời trang
  });
}

// ---------- Tự hiện bàn phím ảo ----------
// Cài đặt cũ lưu dạng bật/tắt → đổi sang ba mức.
const autoKbSetting = () => settings.autoKeyboard === true ? 'auto' : settings.autoKeyboard === false ? 'off' : (settings.autoKeyboard || 'auto');
let physicalKb = false; // đã thấy phím từ bàn phím thật trong lần mở này
const autoKb = () => isTouch && (autoKbSetting() === 'on' || (autoKbSetting() === 'auto' && !physicalKb));
const hostKnowsFocus = () => !!hello?.caps?.focus; // máy tính báo chính xác khi đang ở ô nhập chữ
// Máy tính báo vị trí ô đang gõ khi cần tự hiện bàn phím, hoặc khi bàn phím ảo đang mở (để đưa khung nhìn tới chỗ đang gõ).
function sendKbdWatch() { session?.send(['kbd', { watch: autoKb() || !!keyboard?.isOpen() }]); }

// ---------- Cài bản web thành ứng dụng (PWA) ----------
let installEvt = null;
const isInstalled = () => matchMedia('(display-mode: standalone)').matches || matchMedia('(display-mode: fullscreen)').matches || navigator.standalone === true;
function setupInstall() {
  if (api.env.native || api.env.pcClient || isInstalled()) return; // đã là ứng dụng rồi
  const btn = $('#btnInstall');
  btn.classList.remove('hidden');
  // Chrome gửi sự kiện này khi trang đủ điều kiện cài (https có chứng chỉ tin cậy). Giữ lại để bấm nút là cài luôn.
  window.addEventListener('beforeinstallprompt', e => { e.preventDefault(); installEvt = e; btn.classList.add('ready'); });
  window.addEventListener('appinstalled', () => { installEvt = null; btn.classList.add('hidden'); toast('Đã cài TailDesk. Mở từ màn hình chính hoặc danh sách ứng dụng.', 5000); });
  btn.onclick = async () => {
    if (!installEvt) return installSheet();
    installEvt.prompt();
    const r = await installEvt.userChoice.catch(() => null);
    installEvt = null;
    if (r?.outcome === 'accepted') btn.classList.add('hidden');
  };
}
function installSheet() {
  const trusted = location.protocol === 'https:' && !!navigator.serviceWorker?.controller;
  openSheet(`
    <h2>Cài TailDesk thành ứng dụng</h2>
    <div class="help">
      <h3>Cách 1 · Cài từ menu của Chrome (dùng được ngay)</h3>
      <ul><li>Bấm nút <b>⋮</b> ở góc trên bên phải Chrome.</li>
      <li>Chọn <b>Truyền, lưu và chia sẻ</b> (Cast, save and share) → <b>Cài đặt trang dưới dạng ứng dụng</b> (Install page as app).</li>
      <li>Chrome bản cũ: chọn <b>Tạo lối tắt</b> (Create shortcut) và đánh dấu <b>Mở dưới dạng cửa sổ</b>.</li></ul>
      <h3>Cách 2 · Để Chrome tự cho cài bằng một lần bấm</h3>
      <p>${trusted ? 'Trang này đã đủ điều kiện. Nếu nút cài chưa hoạt động, hãy tải lại trang rồi bấm lại.' : 'Chrome chỉ cho cài bằng một lần bấm khi trang chạy <b>https://</b> với chứng chỉ được tin cậy. Trên máy tính, bật “Dùng chứng chỉ HTTPS của Tailscale” trong bảng điều khiển TailDesk, rồi mở <b>https://tên-máy.ts.net:4199</b> và bấm lại nút này.'}</p>
      <h3>Cách 3 · Chromebook, Android</h3>
      <p>Cài ứng dụng TailDesk (file APK): đầy đủ tính năng, không cần HTTPS.</p>
    </div>
    <div class="sheet-actions"><button class="btn" data-close>Đóng</button></div>`, (sh, close) => { sh.querySelector('[data-close]').onclick = () => close(); });
}

// ---------- Cài đặt chung ----------
async function settingsSheet() {
  const { list, hw } = await decodableCodecs('auto');
  const codecLabel = k => ({ h264: 'H.264', h265: 'H.265', av1: 'AV1', av1s: 'AV1 phần mềm (kiểu CRD)', vp9: 'VP9 (kiểu CRD)', vp8: 'VP8 (kiểu CRD)' }[k] + (hw[k] ? ' ⚡' : ''));
  const codecOpts = list.flatMap(k => k === 'av1' ? ['av1', 'av1s'] : [k]);
  const slow = slowCodecs();
  await openSheet(`
    <h2>Cài đặt</h2>
    <p class="sub">Áp dụng cho lần kết nối tiếp theo. ⚡ = thiết bị này giải mã bằng phần cứng.</p>
    <div class="field"><label>Codec video</label>${seg('codec', [['auto', 'Tự động'], ...codecOpts.map(k => [k, codecLabel(k)])], settings.codec)}
      <div class="hint">Tự động: ưu tiên codec giải mã phần cứng; nếu thiết bị giải mã quá chậm (vd Duet 5 giữ lại vài khung khi giải mã phần cứng) thì tự chuyển sang codec giải mã bằng phần mềm, trước hết là AV1. <b>AV1 phần mềm (kiểu CRD)</b>: máy tính mã hoá bằng CPU đúng như Chrome Remote Desktop – chữ nét ngay cả khi bitrate thấp, hợp làm việc văn phòng/lập trình; tốn CPU máy tính hơn. Bật thêm “Màu chuẩn xác tuyệt đối” để nhận hình đủ màu 4:4:4.${slow.length ? ` Đã ghi nhận giải mã chậm: ${slow.map(k => k.toUpperCase()).join(', ')} <button class="link" type="button" id="resetSlow">Đo lại</button>` : ''}</div></div>
    <div class="field"><label>Mục đích</label>${seg('mode', [['gaming', '🎮 Chơi game'], ['balanced', 'Cân bằng'], ['graphics', '🎨 Đồ hoạ']], settings.mode)}
      <div class="hint">Chơi game: trễ thấp nhất. Đồ hoạ: chữ và màu sắc nét hơn, trễ cao hơn một chút.</div></div>
    <div class="row2">
      <div class="field"><label>Khung hình/giây</label>${seg('fps', [[30, '30'], [60, '60'], [90, '90'], [120, '120']], settings.fps)}</div>
      <div class="field"><label>Độ phân giải</label><select name="resolution">
        ${[['native', 'Gốc của màn hình'], ['fit', 'Vừa màn hình thiết bị này'], ['2160', 'Tối đa 4K'], ['1440', 'Tối đa 1440p'], ['1080', 'Tối đa 1080p'], ['720', 'Tối đa 720p']].map(([v, l]) => `<option value="${v}" ${settings.resolution === v ? 'selected' : ''}>${l}</option>`).join('')}
      </select></div>
    </div>
    <div class="field"><label>Bitrate</label><div class="range-row"><input type="range" name="kbps" min="2000" max="150000" step="1000" value="${settings.kbps}"><output>${fmtMbps(settings.kbps)}</output></div>
      <div class="hint">Gợi ý: Wi‑Fi 5 GHz 20–50 Mbps · cáp LAN 50–150 Mbps · Tailscale qua Internet 5–15 Mbps.</div></div>
    <div class="field"><label>Khi kết nối</label>${seg('displayMode', [['ask', 'Hỏi mỗi lần'], ['clone', 'Xem màn hình PC'], ['extend', 'Thêm màn hình phụ'], ['only', 'Chỉ màn hình ảo']], settings.displayMode)}
      <div class="hint">Thêm màn hình phụ: máy tính tạo một màn hình ảo đúng độ phân giải của thiết bị này và gỡ đi khi ngắt kết nối. Cần cài mục “Màn hình ảo” trên máy tính.</div></div>
    <div class="field"><label>Cảm ứng điều khiển như</label>${seg('touchMode', [['touchpad', 'Touchpad laptop'], ['touch', 'Màn hình cảm ứng']], settings.touchMode)}</div>
    <div class="field"><label>Bút stylus</label>${seg('penMode', [['ink', 'Bút (lực nhấn, nghiêng)'], ['mouse', 'Như chuột']], settings.penMode)}
      <div class="hint">“Bút” dùng Windows Ink: có lực nhấn cho Photoshop, Krita, Clip Studio, OneNote…</div></div>
    <label class="switch"><span>Chuột rời khung ở mép màn hình<small>Ở chế độ game (khoá chuột), đẩy con trỏ ra khỏi mép màn hình máy tính sẽ tự thả chuột để bạn sang cửa sổ/màn hình khác của thiết bị này.</small></span><input type="checkbox" name="edgeRelease" ${settings.edgeRelease !== false ? 'checked' : ''}></label>
    <label class="switch"><span>Kéo thả sang cửa sổ/màn hình khác<small>Đang giữ nút chuột mà kéo ra ngoài khung, con trỏ trên máy tính đi tiếp sang màn hình bên cạnh (dùng khi mở 2 cửa sổ cho 2 màn hình).</small></span><input type="checkbox" name="dragOut" ${settings.dragOut !== false ? 'checked' : ''}></label>
    <div class="field"><label>Chế độ nhẹ (máy yếu, Chromebook ARM)</label>${seg('lite', [['auto', 'Tự động'], ['on', 'Bật'], ['off', 'Tắt']], settings.lite)}
      <div class="hint">Tắt hiệu ứng làm mờ, đổ bóng và chuyển động để dành sức cho việc giải mã hình. Tự động: bật trên Chromebook ARM và máy ít nhân.</div></div>
    <label class="switch"><span>Tự chỉnh bitrate theo mạng<small>Bitrate đã chọn là mức tối đa. Khi mạng nghẽn (mất gói, trễ tăng), máy tính tự hạ bitrate – kèm khung hình/giây và độ phân giải nếu cần – rồi tăng lại khi mạng thông thoáng. Nên bật khi dùng qua Internet.</small></span><input type="checkbox" name="abr" ${settings.abr !== false ? 'checked' : ''}></label>
    <label class="switch"><span>Thử truyền trực tiếp khi Tailscale phải đi vòng<small>Thử gửi hình/tiếng thẳng qua Internet ngoài Tailscale (bắt tay vẫn qua Tailscale). Thường KHÔNG thông: Tailscale đi vòng nghĩa là mạng hai phía đều chặn kiểu nối thẳng này, và mỗi lần thử làm kết nối chậm thêm 7 giây. Cách hiệu quả là mở cổng UDP 41641 trên router của máy tính (xem Thông số khi đang đi vòng).</small></span><input type="checkbox" name="direct" ${settings.direct !== false ? 'checked' : ''}></label>
    <label class="switch"><span>Tự giảm tải khi thiết bị giải mã không kịp<small>Nếu hình giật vì thiết bị này xử lý chưa kịp, tự hạ dần độ phân giải rồi số khung hình/giây. Không áp dụng khi nghẽn ở máy tính hay mạng.</small></span><input type="checkbox" name="autoAdapt" ${settings.autoAdapt !== false ? 'checked' : ''}></label>
    <label class="switch"><span>Vệt bút tức thời<small>Vẽ ngay nét bút tại chỗ trong lúc chờ nét thật từ máy tính về. Tắt nếu thấy vướng mắt.</small></span><input type="checkbox" name="penTrail" ${settings.penTrail !== false ? 'checked' : ''}></label>
    <div class="field"><label>Kiểu vệt bút</label>${seg('penTrailStyle', [['auto', 'Tự động'], ['fade', 'Mờ dần (màn hình thường)'], ['eink', 'Nét đậm, giữ lâu (e-ink)']], settings.penTrailStyle || 'auto')}
      <div class="hint">Màn hình mực điện tử (Onyx Boox…) đổi hình chậm và không hiện được nét mờ: kiểu e-ink vẽ nét đậm, không làm mờ, giữ nét cho tới khi nét thật kịp về rồi mới xoá. Tự động: nhận ra máy e-ink${einkDevice() ? ' – <b>máy này là e-ink</b>' : ''}.</div></div>
    <div class="field"><label>Giữ vệt bút (kiểu e-ink)</label>${seg('penTrailHold', [['auto', 'Tự động'], ['600', '0,6 giây'], ['1200', '1,2 giây'], ['2500', '2,5 giây']], String(settings.penTrailHold || 'auto'))}
      <div class="hint">Vệt biến mất trước khi nét thật hiện → tăng lên. Vệt nằm đè lên nét thật quá lâu → giảm xuống.</div></div>
    <div class="field"><label>Màu vệt bút (kiểu e-ink)</label>${seg('penTrailColor', [['#000000', 'Đen'], ['#1d4ed8', 'Xanh'], ['#dc2626', 'Đỏ'], ['#ffffff', 'Trắng']], settings.penTrailColor || '#000000')}</div>
    <div class="field"><label>Tốc độ con trỏ (Touchpad)</label><div class="range-row"><input type="range" name="touchpadSpeed" min="0.5" max="3" step="0.1" value="${settings.touchpadSpeed}"><output>${settings.touchpadSpeed}×</output></div></div>
    <div class="field"><label>Âm thanh phát ở</label>${seg('audioOut', AUDIO_OUT, settings.audioOut)}
      <div class="hint">“Thiết bị này”: tắt tiếng loa máy tính trong lúc điều khiển. “Máy tính”: không truyền âm thanh.</div></div>
    <div class="field"><label>Chống xé/vỡ hình khi mạng yếu</label>${seg('smooth', [['auto', 'Tự động'], ['on', 'Bật'], ['off', 'Tắt']], settings.smooth)}
      <div class="hint">Tự động: khi bitrate ≤ 10 Mbps, máy tính mã hoá chống vỡ khối, độ trễ gần như không đổi. Bật: thêm bộ đệm khoảng 80 ms để hình đều khi Wi‑Fi chập chờn, nhưng trễ hơn.</div></div>
    <label class="switch"><span>Dùng tay cầm chơi game<small>Tay cầm nối với thiết bị này sẽ thành tay cầm Xbox trên máy tính</small></span><input type="checkbox" name="gamepad" ${settings.gamepad ? 'checked' : ''}></label>
    <label class="switch"><span>Màu chuẩn xác tuyệt đối<small>Chuyển màu BT.709 bằng CPU. Dùng khi chỉnh màu ảnh/video; tốn CPU hơn. Với AV1/VP9 mã hoá bằng CPU (kiểu CRD): gửi hình đủ màu 4:4:4 – chữ màu và nét mảnh sắc nhất, thiết bị tốn CPU giải mã gấp đôi.</small></span><input type="checkbox" name="colorAccurate" ${settings.colorAccurate ? 'checked' : ''}></label>
    <div class="field"><label>Tự hiện bàn phím ảo khi vào ô nhập chữ</label>${seg('autoKeyboard', [['auto', 'Tự động'], ['on', 'Luôn bật'], ['off', 'Tắt']], autoKbSetting())}
      <div class="hint">“Tự động”: ngừng tự hiện khi thấy thiết bị có bàn phím thật (bàn phím rời, Chromebook).</div></div>
    <div class="field"><label>Bàn phím ảo gửi sang máy tính</label>${seg('keyMode', [['device', 'Chữ (bộ gõ của thiết bị)'], ['host', 'Phím (bộ gõ của máy tính)']], settings.keyMode)}
      <div class="hint">“Phím”: gửi đúng từng phím như bàn phím thật, để Unikey/EVKey trên máy tính ghép dấu. Khi dùng, hãy để bàn phím của thiết bị ở tiếng Anh. Bàn phím thật luôn gửi phím trực tiếp.</div></div>
    <label class="switch"><span>Hiện con trỏ thật của máy tính trong hình<small>Nên bật khi dùng làm màn hình phụ. Tắt để con trỏ phản hồi nhanh hơn khi dùng chuột.</small></span><input type="checkbox" name="drawCursor" ${settings.drawCursor ? 'checked' : ''}></label>
    <label class="switch"><span>Tự toàn màn hình khi kết nối</span><input type="checkbox" name="autoFullscreen" ${settings.autoFullscreen ? 'checked' : ''}></label>
    <label class="switch"><span>Hiện thông số kết nối</span><input type="checkbox" name="showStats" ${settings.showStats ? 'checked' : ''}></label>
    <div class="field" style="margin-top:12px"><label>Tên thiết bị này</label><input type="text" name="devname" value="${esc(api.deviceName())}"></div>
    <div class="sheet-actions"><button class="btn ghost" data-reset>Mặc định</button><button class="btn" data-close>Xong</button></div>`,
  (sh, close) => {
    const rs = sh.querySelector('#resetSlow');
    if (rs) rs.onclick = () => { clearSlowCodecs(); rs.parentElement.lastChild.remove?.(); rs.replaceWith('Đã xoá – lần kết nối sau sẽ đo lại.'); };
    bindSegs(sh, (k, v) => { settings[k] = isNaN(+v) ? v : +v; saveSettings(); if (k === 'autoKeyboard') sendKbdWatch(); });
    sh.querySelectorAll('input[type=range]').forEach(r => r.oninput = () => {
      settings[r.name] = +r.value; saveSettings();
      r.nextElementSibling.textContent = r.name === 'kbps' ? fmtMbps(+r.value) : r.value + '×';
    });
    sh.querySelectorAll('input[type=checkbox]').forEach(c => c.onchange = () => { settings[c.name] = c.checked; saveSettings(); });
    sh.querySelector('select[name=resolution]').onchange = e => { settings.resolution = e.target.value; saveSettings(); };
    sh.querySelector('input[name=devname]').onchange = e => api.LS.set('td.devname', e.target.value.trim());
    sh.querySelector('[data-close]').onclick = () => close();
    sh.querySelector('[data-reset]').onclick = () => { Object.assign(settings, DEFAULTS); saveSettings(); close(); settingsSheet(); };
  });
}

function helpSheet() {
  openSheet(`
    <h2>Hướng dẫn nhanh</h2>
    <div class="help">
      <h3>Kết nối lần đầu</h3>
      <ul><li>Cài <b>TailDesk Host</b> trên máy Windows.</li>
      <li>Bấm “Thêm máy tính”, nhập IP LAN (vd 192.168.1.20) hoặc IP/tên Tailscale của máy.</li>
      <li>Nhập mã 6 số hiện trên máy tính – hoặc đăng nhập Tailscale cùng tài khoản để vào thẳng.</li></ul>
      <h3>Chế độ Touchpad</h3>
      <ul><li>Kéo 1 ngón: di chuột · Chạm: nhấp trái · Chạm 2 ngón hoặc giữ yên 1 ngón: nhấp phải</li>
      <li>Nút “Zoom” trên thanh công cụ: chọn chụm/kéo hai ngón tác động lên khung nhìn của thiết bị này hay gửi sang máy tính</li>
      <li>Chạm đúp rồi giữ: kéo thả · Kéo 2 ngón: cuộn · Chụm/mở 2 ngón: phóng to</li>
      <li>Chạm 3 ngón: hiện/ẩn thanh công cụ</li></ul>
      <h3>Chế độ Màn hình cảm ứng</h3>
      <ul><li>Nút tròn nổi ở cạnh màn hình: chạm để mở menu, giữ và kéo để đổi chỗ</li>
      <li>Chạm đúng chỗ để nhấp · Giữ 0,5 giây: nhấp phải · Kéo 1 ngón: kéo thả</li>
      <li>Khi đang phóng to, kéo 2 ngón để di chuyển khung nhìn</li>
      <li>Tắt nút “Zoom: máy này”: mọi thao tác chạm (nhiều ngón, vuốt, chụm, giữ lâu) được gửi nguyên sang máy tính, như thể máy tính có màn hình cảm ứng</li></ul>
      <h3>Bút stylus</h3>
      <ul><li>Lực nhấn, độ nghiêng, đầu tẩy và nút bên được gửi tới Windows Ink. Khi đang dùng bút, chạm bằng tay bị bỏ qua.</li></ul>
      <h3>Âm thanh, micro, camera</h3>
      <ul><li>Nút “Âm thanh, camera” trên thanh công cụ: chọn tiếng phát ở đâu, và máy tính dùng micro, camera của nó hay của thiết bị này.</li>
      <li>Dùng micro của thiết bị: máy tính cần cài “Micro ảo” (VB-CABLE). Dùng camera của thiết bị: máy tính cần cài “Camera ảo”, rồi chọn camera “DirectShow Softcam” trong ứng dụng.</li></ul>
      <h3>Camera, micro trên bản web</h3>
      <ul><li>Trình duyệt chỉ cho dùng camera, micro khi trang chạy <b>https://</b>. Máy tính chạy TailDesk có sẵn bản HTTPS ở cùng địa chỉ và cổng: <b>https://địa-chỉ-máy:4199</b>.</li>
      <li>Mở bằng địa chỉ IP thì trình duyệt cảnh báo một lần. Muốn không bị cảnh báo: bật <b>HTTPS Certificates</b> trong Tailscale và bật “Dùng chứng chỉ HTTPS của Tailscale” trong TailDesk trên máy tính, rồi mở bằng tên máy (…ts.net).</li>
      <li>Ứng dụng Android và ứng dụng Windows không cần bước này.</li></ul>
      <h3>Bàn phím & chuột thật</h3>
      <ul><li><b>Ctrl+Alt+Shift+M</b> thanh công cụ · <b>+S</b> thông số · <b>+Z</b> khoá/thả chuột cho game · <b>+Q</b> ngắt kết nối</li>
      <li>Trong game bắn súng, bật “Chế độ game” để khoá chuột (di chuyển tương đối, không bị lệch).</li>
      <li>Bật “Toàn màn hình” để phím Windows, Alt+Tab, Esc được gửi sang máy đang điều khiển. Giữ Esc để thoát toàn màn hình.</li></ul>
    </div>
    <div class="sheet-actions"><button class="btn" data-close>Đã hiểu</button></div>`, (sh, close) => sh.querySelector('[data-close]').onclick = () => close());
}

// ================= PHIÊN ĐIỀU KHIỂN =================
let session = null, input = null, keyboard = null, hello = null, wakeLock = null, tbTimer = null, pads = null, xfer = null;
let curHost = null, curInfo = null; // máy đang kết nối và thông tin của nó
const media = { cam: false, mic: false, facing: 'user', status: null, render: null, told: {} };

function setConn(title, detail = '', show = true) {
  $('#connecting').classList.toggle('hidden', !show);
  $('#connTitle').textContent = title;
  $('#connDetail').textContent = detail;
}

function showView(name) {
  $('#home').classList.toggle('hidden', name !== 'home');
  $('#stream').classList.toggle('hidden', name !== 'stream');
  window.TailDeskNative?.setStreaming?.(name === 'stream');
}

let lastConn = { display: 'clone' }; // cách đang kết nối (để mở cửa sổ màn hình thứ hai giống hệt)
async function connect(h, opts = {}) {
  if (session) return;
  showView('stream');
  setConn(`Đang kết nối tới ${h.name || h.address}…`, `${h.address}:${h.port || 4199}`);
  if (settings.autoFullscreen) enterFullscreen();
  let inf;
  try { inf = await api.info(h); }
  catch (e) { return endSession(e.message); }
  if (!inf.authorized) {
    const ok = await pairDialog(h, inf);
    if (!ok) return endSession();
    try { inf = await api.info(h); } catch (e) { return endSession(e.message); }
    if (!inf.authorized) return endSession('Ghép nối chưa thành công');
  }
  curHost = h; curInfo = inf;
  if (inf.busy && inf.multi) {
    toast(`Máy đang có ${inf.sessions || 1} phiên khác – phiên này chạy song song`, 2500);
  } else if (inf.busy) {
    const go = await openSheet(`<h2>Máy đang được điều khiển</h2><p class="sub">Một thiết bị khác đang kết nối tới ${esc(inf.name)}. Tiếp tục sẽ ngắt kết nối của thiết bị đó.</p>
      <div class="sheet-actions"><button class="btn ghost" data-v="0">Huỷ</button><button class="btn" data-v="1">Tiếp tục</button></div>`,
    (sh, close) => sh.querySelectorAll('[data-v]').forEach(b => b.onclick = () => close(b.dataset.v === '1')));
    if (!go) return endSession();
  }
  if (inf.version && cmpVer(inf.version, VERSION) > 0) toast(`Thiết bị này đang dùng bản ${VERSION}, máy tính là bản ${inf.version}. Hãy cập nhật để có đủ tính năng mới.`, 5000);
  if (!inf.codecs?.length) return endSession('Máy host chưa sẵn sàng bộ mã hoá video. Mở TailDesk trên máy tính để kiểm tra.');

  // Xem màn hình có sẵn của PC, hay thêm một màn hình phụ ảo đúng độ phân giải của thiết bị này?
  let display = 'clone';
  if (opts.display) display = inf.virtualDisplay || opts.display === 'clone' ? opts.display : 'clone';
  else if (inf.virtualDisplay) {
    display = settings.displayMode;
    if (display === 'ask') {
      display = await openSheet(`<h2>Kết nối tới ${esc(inf.name)}</h2><p class="sub">Bạn muốn dùng thiết bị này thế nào?</p>
        <div class="menu-list">
          <button data-v="clone">🖥️ <span><b>Xem màn hình của máy tính</b><br><small style="color:var(--muted)">Thấy và điều khiển đúng màn hình đang có</small></span></button>
          <button data-v="only">🔒 <span><b>Chỉ dùng màn hình ảo</b><br><small style="color:var(--muted)">Tắt màn hình thật của máy tính trong lúc điều khiển, tự bật lại khi ngắt kết nối</small></span></button>
          <button data-v="extend">➕ <span><b>Thêm màn hình phụ</b><br><small style="color:var(--muted)">Thiết bị này thành màn hình mở rộng ${clientScreen().join('×')}, tự gỡ khi ngắt kết nối</small></span></button>
          ${canOpenWindow() ? `<button data-v="dual">🖥️🖥️ <span><b>Dùng 2 màn hình ảo</b><br><small style="color:var(--muted)">Thiết bị có 2 màn hình: mở thêm một cửa sổ cho màn hình thứ hai. Tắt màn hình thật, chỉ dùng 2 màn hình ảo</small></span></button>` : ''}
        </div>
        <label class="switch" style="margin-top:10px"><span>Nhớ lựa chọn này</span><input type="checkbox" id="rememberDisp"></label>`,
      (sh, close) => sh.querySelectorAll('[data-v]').forEach(b => b.onclick = () => {
        if (sh.querySelector('#rememberDisp').checked) { settings.displayMode = b.dataset.v; saveSettings(); }
        close(b.dataset.v);
      }));
      if (!display) return endSession();
      if (display === 'dual') { display = 'only'; opts.dual = true; openSecondScreen({ host: h, display: 'only' }); }
    }
  } else if (settings.displayMode === 'extend' || settings.displayMode === 'only') {
    toast('Máy tính chưa cài màn hình ảo nên sẽ xem màn hình có sẵn. Chạy lại bộ cài TailDesk và chọn mục “Màn hình ảo”.', 5000);
  }
  const [clientW, clientH] = clientScreen();
  const [maxW, maxH] = display !== 'clone' ? [0, 0] : resolutionLimit(settings.resolution);
  const video = $('#video');
  const audio = !opts.second; // luôn mở đường tiếng (đổi nơi phát giữa phiên không phải kết nối lại); cửa sổ màn hình thêm thì không, kẻo tiếng phát hai lần
  const audioEl = $('#audio');
  video.muted = true; audioEl.muted = settings.audioOut === 'host' || !!opts.second;
  lastConn = { display, monitor: opts.monitor };
  // Tailscale tới máy này đang phải đi vòng qua máy chủ trung chuyển → thử gửi hình/tiếng thẳng qua Internet (việc bắt tay vẫn
  // đi trong Tailscale). Lần gần đây đã thử mà không được thì bỏ qua trong 6 giờ để khỏi mất thời gian chờ.
  const dfail = api.LS.get('td.directFail', {});
  const tryDirect = !opts.noDirect && settings.direct !== false && !!inf.net?.direct && Date.now() - (dfail[hostKey(h)] || 0) > 6 * 3600e3;
  const directFailed = why => {
    dfail[hostKey(h)] = Date.now(); api.LS.set('td.directFail', dfail);
    console.warn('TailDesk: đường trực tiếp không dùng được –', why);
    setTimeout(() => connect(h, { ...opts, noDirect: true, display: opts.display || display }), 300);
  };
  if (inf.net?.path === 'ts-relay' && !tryDirect && !opts.second)
    toast(`Tailscale tới máy này đang đi vòng qua máy chủ trung chuyển${inf.net.relay ? ' (' + inf.net.relay + ')' : ''}. TailDesk đang thúc Tailscale nối thẳng và sẽ tự hạ bitrate cho vừa đường truyền.` + (inf.net.advice ? ' ' + inf.net.advice : ''), 9000);
  netDiag = null;
  const mySession = session = new Session(h, { ...settings, direct: tryDirect, audio, smooth: smoothOn(), buffer: settings.smooth === 'on', maxW, maxH, display, clientW, clientH, tab: TAB, monitor: opts.monitor ?? settings.monitor });
  setConn(`Đang kết nối tới ${inf.name}…`, 'Đang thiết lập luồng video');
  xfer = new FileXfer(session, api.hostBase(h));
  bindPanel(xfer, $('#xferPanel'));
  window.__xfer = xfer; // để kiểm thử tự động
  xfer.addEventListener('clipfiles', e => hostCopiedFiles(e.detail));
  xfer.addEventListener('clipimage', e => hostCopiedImage(e.detail));
  xfer.addEventListener('clipchg', hostCopied);
  clipState.reset();
  xfer.addEventListener('cliptext', e => hostCopiedText(e.detail));

  input = new InputController({
    stage: $('#stage'), viewport: $('#viewport'), video, cursorEl: $('#cursor'), hint: $('#gestureHint'), settings,
    send: a => session?.send(a), onToggleToolbar: () => toggleToolbar(),
  });
  input.lastInputType = isTouch ? 'touch' : 'mouse';
  input.getLatency = () => session?.stats?.latencyMs;
  input.onLockChange = locked => $('#tbLock').classList.toggle('on', locked);
  // Chạm vào ô nhập chữ trên máy tính (con trỏ hình chữ I) → tự hiện bàn phím
  input.onTap = () => {
    if (!autoKb()) return;
    // Máy tính bản mới báo chính xác ô nhập → chỉ dựa vào đó. Bản cũ: đoán thêm qua con trỏ chuột hình chữ I.
    setTimeout(() => { if (input && keyboard && (input.caret.active || (!hostKnowsFocus() && input.hostCursorIsText()))) keyboard.showSoft(true); }, 400);
  };
  keyboard = new KeyboardController({
    ime: $('#imeInput'), keybar: $('#keybar'), row1: $('#kbRow1'), rowF: $('#kbRowF'), send: a => session?.send(a),
    shortcuts: {
      KeyM: () => toggleToolbar(), KeyS: () => toggleStats(), KeyQ: () => userExit(), KeyF: () => toggleFullscreen(),
      KeyZ: () => (input.locked ? input.unlockPointer() : input.lockPointer()),
    },
  });
  keyboard.onVisibility = () => { requestAnimationFrame(updateInset); sendKbdWatch(); };
  keyboard.hostIme = () => settings.keyMode === 'host';
  keyboard.onToggleIme = () => {
    settings.keyMode = settings.keyMode === 'host' ? 'device' : 'host'; saveSettings();
    toast(settings.keyMode === 'host' ? 'Gửi từng phím: bộ gõ trên máy tính sẽ ghép dấu. Hãy để bàn phím của thiết bị ở tiếng Anh.' : 'Gửi chữ đã gõ xong: dùng bộ gõ của thiết bị.', 4500);
  };
  keyboard.onCopyKey = () => hostCopied();
  keyboard.onPasteKey = () => {
    if (!session) return false;
    clearTimeout(pasteWait);
    // Trình duyệt không tạo sự kiện dán (không có quyền, clipboard trống…) → gửi Ctrl+V như cũ để dán clipboard của máy tính.
    pasteWait = setTimeout(() => { pasteWait = 0; pasteLate = performance.now(); session?.send(['k', 'KeyV', 1]); session?.send(['k', 'KeyV', 0]); }, 300);
    return true;
  };
  keyboard.physical = physicalKb;
  keyboard.onPhysical = () => {
    physicalKb = true;
    if (autoKbSetting() !== 'auto' || !isTouch) return;
    if (keyboard.autoShown) keyboard.hideSoft();
    sendKbdWatch();
    toast('Đã thấy bàn phím thật: ngừng tự hiện bàn phím ảo. Đổi lại trong Cài đặt nếu cần.', 4500);
  };

  session.addEventListener('open', () => {
    setConn('', '', false);
    input.attach(); keyboard.attach();
    $('#stream').focus();
    input.setMode(settings.touchMode);
    if (isTouch) toast('Chạm nút tròn ☰ ở cạnh màn hình để mở menu (giữ và kéo để đổi chỗ)', 3500);
    requestWakeLock();
    if (settings.gamepad && GamepadBridge.supported()) {
      pads = new GamepadBridge(a => session?.send(a), (g, on) => toast(on ? `🎮 Đã nhận tay cầm: ${g.id.replace(/\(.*\)/, '').trim() || 'Tay cầm'} → Xbox 360 trên máy tính` : '🎮 Tay cầm đã ngắt', 3000));
      pads.start();
    }
  });
  session.addEventListener('rumble', e => pads?.rumble(e.detail));
  session.addEventListener('mediainfo', e => onMediaInfo(e.detail));
  // Máy tính đã chẩn đoán vì sao Tailscale phải đi vòng: báo một lần mỗi phiên, giữ lại để hiện trong Thông số.
  session.addEventListener('netdiag', e => {
    netDiag = e.detail || null;
    if (netDiag && !opts.second) toast(`Vẫn đi vòng qua máy chủ trung chuyển${netDiag.relay ? ' ' + netDiag.relay : ''}. ${netDiag.verdict}. ${netDiag.advice}`, 15000);
  });
  session.addEventListener('media', e => onMediaStatus(e.detail));
  session.addEventListener('hello', e => onHello(e.detail));
  session.addEventListener('cur', e => input.onCursor(e.detail));
  let prevCaret = false;
  session.addEventListener('caret', e => {
    const active = !!e.detail[0];
    input.onCaret(e.detail);
    if (keyboard) {
      if (autoKb() && active && !prevCaret && performance.now() - input.lastTapTime < 2500) keyboard.showSoft(true);
      if (!active && keyboard.autoShown) keyboard.hideSoft();
    }
    prevCaret = active;
  });
  session.addEventListener('shape', e => input.onShape(e.detail));
  session.addEventListener('stats', e => { session.hostStats = e.detail; });
  session.addEventListener('clientstats', () => { renderStats(); decodeWatch(); autoAdapt(); });
  session.addEventListener('clip', e => onClip(e.detail));
  session.addEventListener('needunmute', () => {
    toast('Chạm vào màn hình để bật âm thanh', 4000);
    $('#stage').addEventListener('pointerdown', () => { audioEl.play().catch(() => {}); }, { once: true, capture: true });
  });
  session.addEventListener('bye', e => endSession(e.detail));
  session.addEventListener('state', e => {
    if (e.detail === 'disconnected') setConn('Mạng chập chờn…', 'Đang thử kết nối lại', true);
    if (e.detail === 'connected') setConn('', '', false);
  });
  session.addEventListener('closed', e => endSession(e.detail));

  try {
    const res = await session.start(video, audioEl);
    setConn(`Đang kết nối tới ${inf.name}…`, `Codec ${res.codec.toUpperCase()} · ${res.direct ? 'đang thử đường truyền trực tiếp' : 'đang chờ hình đầu tiên'}`);
    const direct = tryDirect && !!res.direct; // máy tính có nhận lời thử đường trực tiếp không
    if (direct) {
      // Đường trực tiếp không thông sau 7 giây (bộ định tuyến hai bên không cho xuyên qua) → quay về Tailscale.
      setTimeout(() => {
        if (session !== mySession || mySession.closed || mySession.pc?.connectionState === 'connected') return;
        mySession.close(''); directFailed('hết thời gian chờ');
      }, 7000);
      mySession.addEventListener('open', () => toast('Đang truyền trực tiếp qua Internet (không qua máy chủ trung chuyển của Tailscale).', 5000), { once: true });
    }
    video.addEventListener('playing', () => setConn('', '', false), { once: true });
    // Chỉ xét đúng phiên này: nếu bạn đã ngắt và kết nối lại trong lúc chờ thì phiên mới không được bị đóng nhầm.
    setTimeout(() => {
      if (session !== mySession || mySession.closed || mySession.pc?.connectionState === 'connected') return;
      if (direct) return; // đã có hẹn giờ riêng ở trên
      if (!opts.retry) { // lần đầu: thử lại một lần trước khi báo lỗi (đường truyền đôi khi cần thêm một lượt)
        mySession.close('');
        setTimeout(() => connect(h, { ...opts, retry: true, display: opts.display || (display !== 'clone' ? display : 'clone') }), 400);
        return;
      }
      mySession.close(inf.udpOk === false
        ? 'Cổng UDP 4198 trên máy host đang bị chương trình khác giữ. Khởi động lại TailDesk trên máy đó rồi thử lại.'
        : 'Không thiết lập được kết nối trực tiếp. Kiểm tra tường lửa/cổng UDP 4198 trên máy host.');
    }, 15000);
  } catch (e) {
    if (tryDirect && session === mySession) { mySession.close(''); return directFailed(e.message); }
    endSession(e.status === 415 ? 'Thiết bị này và máy tính không có codec chung. Thử chọn H.264 trong Cài đặt.' : e.message);
  }
}

// ---------- Cửa sổ màn hình thứ hai (mỗi cửa sổ một phiên, một màn hình) ----------
const canOpenWindow = () => !api.env.native && typeof window.open === 'function';
async function openSecondScreen({ host = curHost, display = lastConn.display } = {}) {
  if (!host) return;
  const n = hello?.monitors?.length || curInfo?.monitors?.length || 1;
  // Xem màn hình có sẵn: cửa sổ thứ hai xem màn hình kế tiếp. Màn hình ảo: mỗi cửa sổ tự tạo màn hình ảo của mình.
  const mon = display === 'clone' ? ((hello?.current ?? 0) + 1) % Math.max(n, 1) : -1;
  const url = `${location.origin}${location.pathname}?dual=1&host=${encodeURIComponent(host.id)}&display=${display}&mon=${mon}`;
  let feat = 'popup=yes,width=1280,height=720';
  try { // đặt cửa sổ lên màn hình còn lại của thiết bị (cần cho phép "quản lý cửa sổ" một lần)
    if (window.getScreenDetails) {
      const d = await window.getScreenDetails();
      const other = d.screens.find(s => s !== d.currentScreen);
      if (other) feat = `popup=yes,fullscreen=yes,left=${other.availLeft},top=${other.availTop},width=${other.availWidth},height=${other.availHeight}`;
    }
  } catch {}
  const w = window.open(url, '_blank', feat);
  if (!w) toast('Trình duyệt chặn cửa sổ mới. Cho phép cửa sổ bật lên (pop-up) cho trang này rồi bấm “Màn hình 2” trên thanh công cụ.', 7000);
  else toast('Đã mở cửa sổ màn hình mới. Bấm vào cửa sổ đó một lần để nó tự chuyển sang toàn màn hình.', 5000);
}

// Thêm một màn hình: máy tính tạo thêm một màn hình ảo (chế độ mở rộng) và cửa sổ mới hiện màn hình đó, đặt sẵn lên
// màn hình thứ hai của thiết bị nếu có. Máy tính chưa cài màn hình ảo thì cửa sổ mới xem màn hình có sẵn kế tiếp.
async function addScreen() {
  if (!session || !curHost) return;
  if (!curInfo?.virtualDisplay) {
    toast('Máy tính chưa cài “Màn hình ảo” nên cửa sổ mới sẽ xem màn hình có sẵn kế tiếp. Chạy lại bộ cài TailDesk và chọn mục “Màn hình ảo” để thêm được màn hình mới.', 6000);
    return openSecondScreen({ display: 'clone' });
  }
  const max = hello?.vdMax || curInfo?.vdMax || 1, used = Math.max(hello?.vdCount || 0, peersOf(curHost).filter(p => p.virtual).length + (hello?.virtual ? 1 : 0));
  if (used >= max) return toast(`Máy tính này nên dùng tối đa ${max} màn hình ảo cùng lúc (tính theo card đồ hoạ). Thu hồi bớt một màn hình trước khi thêm.`, 6000);
  await openSecondScreen({ display: 'extend' });
  setTimeout(() => session?.send(['hi']), 4000); // cập nhật số màn hình ảo đang dùng
}
// Thu hồi màn hình ảo thêm gần nhất (cửa sổ của nó tự đóng, máy tính gỡ màn hình ảo đó).
function revokeScreen() {
  const extra = peersOf(curHost).filter(p => p.dual).sort((a, b) => b.since - a.since);
  if (!extra.length) return;
  bc?.postMessage({ t: 'close', tab: extra[0].tab });
  toast('Đã thu hồi màn hình thêm gần nhất', 2500);
  setTimeout(() => session?.send(['hi']), 2500);
}

function onHello(h) {
  hello = h;
  input.setMonitor(h.monitors?.[h.current]);
  input.hostTouch = !!h.touch;
  input.rel1 = !!h.caps?.rel1;
  input.sendFast = h.caps?.fast ? a => session?.sendFast(a) : null;
  session.hostAbr = !!h.caps?.abr;
  announce(); updateScreenButtons();
  // Máy tính chạy quyền thường: báo một lần mỗi ngày vì sẽ không điều khiển được cửa sổ quyền quản trị, UAC, màn hình khoá.
  if (h.priv === 'user' && Date.now() - api.LS.get('td.privWarn', 0) > 864e5) {
    api.LS.set('td.privWarn', Date.now());
    toast('TailDesk trên máy tính đang chạy quyền thường: chuột/phím sẽ không tác dụng trên cửa sổ quyền quản trị, hộp thoại xin quyền và màn hình khoá. Chạy lại bộ cài trên máy tính và chọn “Dịch vụ TailDesk”.', 9000);
  }
  sendKbdWatch();
  updateZoomMode();
  const g = $('#monGroup');
  g.innerHTML = '';
  if ((h.monitors?.length || 0) > 1) {
    h.monitors.forEach((m, i) => {
      const b = document.createElement('button');
      b.className = 'mon-btn' + (i === h.current ? ' on' : '');
      b.title = `${m.name} – ${m.w}×${m.h}${m.primary ? ' (chính)' : ''} · ${m.gpu}`;
      b.innerHTML = `${i + 1}${m.primary ? '<small>★</small>' : ''}`;
      b.onclick = () => { session.send(['mon', i]); input.resetView(); toast(`Đang chuyển sang ${m.name}…`, 1500); };
      g.appendChild(b);
    });
    g.nextElementSibling.classList.remove('hidden');
  } else g.nextElementSibling.classList.add('hidden');
  $('#tbMode span').textContent = settings.touchMode === 'touchpad' ? 'Touchpad' : 'Cảm ứng';
  // Khoá hướng ngang trên điện thoại nếu màn hình máy tính nằm ngang.
  const m = h.monitors?.[h.current];
  if (m && isTouch) {
    const land = m.w >= m.h;
    if (window.TailDeskNative?.setLandscape) window.TailDeskNative.setLandscape(String(land));
    else screen.orientation?.lock?.(land ? 'landscape' : 'portrait').catch(() => {});
  }
  renderStats();
}

// Giải mã chậm bất thường (vd Lenovo Duet 5: bộ giải mã phần cứng H.265/H.264 giữ lại vài khung → ~70 ms mỗi khung):
// ghi nhận codec đó là "chậm trên thiết bị này" rồi kết nối lại bằng codec kế tiếp – thường là VP9 kiểu Chrome Remote Desktop,
// được trình duyệt giải mã bằng phần mềm và trả khung ngay. Chỉ khi codec để Tự động.
let dw = { sess: null, n: 0, s: [], done: false };
async function decodeWatch() {
  if (!session || settings.codec !== 'auto' || document.hidden || IS_DUAL) return;
  if (dw.sess !== session) dw = { sess: session, n: 0, s: [], done: false };
  const c = session.stats || {};
  if (dw.done || !(c.decodeMs > 0) || !(c.fps > 5)) return;
  if (++dw.n <= 4) return; // bỏ vài giây đầu (bộ giải mã đang khởi động)
  dw.s.push(c.decodeMs); if (dw.s.length > 6) dw.s.shift();
  if (dw.s.length < 6) return;
  const med = [...dw.s].sort((x, y) => x - y)[3];
  if (med < 25) { if (dw.n > 30) dw.done = true; return; }
  dw.done = true;
  const cur = hello?.codec || '';
  const { list: before, hw } = await decodableCodecs('auto');
  markSlowCodec(cur, med);
  // Bộ giải mã phần cứng chậm là do đường ống phần cứng của thiết bị (giữ lại vài khung), codec phần cứng nào cũng dính
  // → ghi nhận hết một lượt để nhảy thẳng sang codec giải mã bằng phần mềm (AV1 trước, như Chrome Remote Desktop).
  if (c.hw || hw[cur]) for (const k of before) if (hw[k] && k !== cur) markSlowCodec(k, med + 1);
  switchCodec(cur, `Thiết bị này giải mã ${codecName(cur)} mất khoảng ${Math.round(med)} ms mỗi khung`);
}
const codecName = k => ({ h264: 'H.264', h265: 'H.265', av1: 'AV1', vp9: 'VP9 (kiểu Chrome Remote Desktop)', vp8: 'VP8 (kiểu Chrome Remote Desktop)' }[k] || k);
let swGuard = 0;
async function switchCodec(cur, why, h = curHost, o = { ...lastConn }) {
  const slow = slowCodecs();
  const { list } = await decodableCodecs('auto');
  const next = list.find(k => k !== cur && !slow.includes(k) && curInfo?.codecs?.includes(k));
  if (!next) return toast(`${why} và không còn codec nào khác nhanh hơn.`, 7000);
  toast(`${why} – chuyển sang ${codecName(next)}…`, 6000);
  if (!h) return;
  endSession();
  setTimeout(() => connect(h, o), 500);
  // Codec mới không lên hình sau 15 giây (máy tính không mã hoá được, thiết bị không giải mã được…) → bỏ nó, thử codec kế.
  clearTimeout(swGuard);
  const t0 = performance.now();
  swGuard = setTimeout(() => {
    const v = $('#video');
    if (curHost !== h) return;                                                                      // đã sang máy khác
    if (session) {
      if (hello && hello.codec !== next) return;                                                    // máy tính đã chọn codec khác
      if (v.readyState >= 2 && v.getVideoPlaybackQuality?.().totalVideoFrames > 0) return;          // đã lên hình
    } else if (!lastEnd.reason || lastEnd.t < t0 + 600) return;                                     // người dùng tự ngắt
    markSlowCodec(next, 9999);
    switchCodec(next, `${codecName(next)} không lên hình`, h, o);
  }, 15000);
}

// Tự giảm tải: chỉ khi thiết bị này giải mã/hiển thị không kịp (giải mã chậm hoặc rớt khung dù mạng không mất gói).
// Hạ dần độ phân giải (tối đa 3 bước), sau đó hạ khung hình xuống 30. Thay đổi chỉ áp dụng cho phiên này, không ghi đè cài đặt.
let adapt = { bad: 0, steps: 0, last: 0, sess: null };
function autoAdapt() {
  if (!session || settings.autoAdapt === false || document.hidden) return;
  if (adapt.sess !== session) adapt = { bad: 0, steps: 0, last: performance.now(), sess: session };
  const c = session.stats || {};
  if (!c.fps || c.loss > 1.5) { adapt.bad = 0; return; }
  const target = +(session.curFps || hello?.fps || settings.fps) || 60;
  const frameMs = 1000 / target;
  const slow = c.decodeMs > frameMs * 0.8 || (c.dropped > 0 && c.dropped / Math.max(c.fps + c.dropped, 1) > 0.08) || (c.fps < target * 0.7 && c.hw === false);
  adapt.bad = slow ? adapt.bad + 1 : Math.max(0, adapt.bad - 1);
  if (adapt.bad < 5 || performance.now() - adapt.last < 8000 || adapt.steps >= 4) return;
  adapt.bad = 0; adapt.last = performance.now(); adapt.steps++;
  let fps = target, maxH = c.h || hello?.height || 1080, maxW = 0, what;
  if (adapt.steps <= 3 && maxH > 540) { maxH = Math.max(540, Math.round(maxH * 0.75 / 2) * 2); maxW = Math.round(maxH * ((c.w || 16) / (c.h || 9)) / 2) * 2; what = `${maxW}×${maxH}`; }
  else if (target > 30) { fps = 30; maxH = c.h; maxW = c.w; what = '30 khung/giây'; }
  else return;
  session.curFps = fps;
  session.send(['q', { fps, kbps: hello?.kbps || settings.kbps, mode: hello?.mode || settings.mode, maxW, maxH, colorAccurate: settings.colorAccurate, drawCursor: settings.drawCursor, smooth: smoothOn(), zeroDelay: settings.smooth !== 'on', audioOut: settings.audioOut }]);
  toast(`Thiết bị này giải mã chưa kịp, đã tự giảm xuống ${what} để hình mượt. (Tắt trong Cài đặt nếu không muốn)`, 5000);
}

const PATHS = {
  lan: () => 'LAN', ts: () => 'Tailscale', 'ts-direct': () => 'Tailscale (nối thẳng)',
  'ts-relay': h => `Tailscale qua máy chủ trung chuyển${h.relay ? ' ' + h.relay : ''} của Tailscale (chậm)`,
  'ts-peer': h => `Tailscale qua trạm trung chuyển riêng${h.relay ? ' ' + h.relay : ''} (peer relay)`, direct: () => 'trực tiếp qua Internet',
};
function renderStats() {
  const box = $('#statsBox');
  box.classList.toggle('hidden', !settings.showStats);
  if (!settings.showStats || !session) return;
  const c = session.stats || {}, hs = session.hostStats || {};
  const f = (v, d = 0) => v == null || isNaN(v) ? '–' : (+v).toFixed(d);
  box.textContent = [
    `${(c.codec || '').toUpperCase()}${hello?.c444 ? ' 4:4:4' : ''} ${c.w || '?'}×${c.h || '?'} · ${f(c.fps)} fps`,
    `Bitrate ${f((c.kbps || 0) / 1000, 1)} Mbps · mất gói ${f(c.loss, 1)}%` + (hello?.abr ? ` · tự chỉnh ${f((hello.nowKbps || 0) / 1000, 1)}/${f((hello.kbps || 0) / 1000, 0)} Mbps` : ''),
    `Mạng ${PATHS[hello?.path]?.(hello) || c.net || '?'} · RTT ${f(c.rttMs, 1)} ms`,
    ...(hello?.path === 'ts-relay' && netDiag ? [`Lý do: ${netDiag.verdict}`] : []),
    `Giải mã ${f(c.decodeMs, 1)} ms${c.hw ? ' (phần cứng)' : c.hw === false ? ' (phần mềm)' : ''} · đệm ${f(c.jitterMs, 1)} ms`,
    `Độ trễ ước tính ≈ ${f(c.latencyMs)} ms`,
    `Host: ${hs.encoder || hello?.encoder || '?'} · ${f(hs.fps)} fps`,
    `Điều khiển: ${session.dc?.readyState === 'open' ? 'kênh mở' : 'KÊNH CHƯA MỞ'} · đã gửi ${session.sent || 0} lệnh · máy tính nhận ${hs.inputs ?? '?'}`,
  ].join('\n');
}
function toggleStats() { settings.showStats = !settings.showStats; saveSettings(); $('#tbStats').classList.toggle('on', settings.showStats); renderStats(); }

// ---------- Các cửa sổ TailDesk khác của thiết bị này (mỗi cửa sổ một màn hình) ----------
const hostKey = h => h ? `${h.address}:${h.port || 4199}` : '';
const bc = 'BroadcastChannel' in window ? new BroadcastChannel('taildesk') : null;
const peers = new Map(); // mã cửa sổ → {host, virtual, dual, at, since}
function announce() {
  if (!bc || !session || !curHost) return;
  bc.postMessage({ t: 'here', tab: TAB, host: hostKey(curHost), virtual: !!hello?.virtual, dual: IS_DUAL, since: session.since ||= Date.now() });
}
setInterval(() => { announce(); for (const [k, v] of peers) if (Date.now() - v.at > 5000) { peers.delete(k); updateScreenButtons(); } }, 1500);
const peersOf = h => [...peers.entries()].filter(([, v]) => v.host === hostKey(h)).map(([tab, v]) => ({ tab, ...v }));
if (bc) bc.onmessage = e => {
  const m = e.data || {};
  if (m.t === 'here' && m.tab !== TAB) { const isNew = !peers.has(m.tab); peers.set(m.tab, { ...m, at: Date.now() }); if (isNew) updateScreenButtons(); }
  else if (m.t === 'gone') { peers.delete(m.tab); updateScreenButtons(); }
  else if (m.t === 'close' && session && (m.tab ? m.tab === TAB : m.host === hostKey(curHost) && m.from !== TAB)) {
    endSession();
    if (IS_DUAL) window.close();
  }
};
// Nút "Thêm màn hình" / "Thu hồi màn hình" trên thanh công cụ.
function updateScreenButtons() {
  const extra = peersOf(curHost).filter(p => p.dual);
  $('#tbDualOff')?.classList.toggle('hidden', !session || IS_DUAL || !extra.length);
  const b = $('#tbDual');
  if (b) { b.classList.toggle('hidden', IS_DUAL || !canOpenWindow()); b.querySelector('span').textContent = extra.length ? `Thêm màn hình (${extra.length + 1})` : 'Thêm màn hình'; }
}
// Người dùng bấm Ngắt: nếu còn cửa sổ khác đang điều khiển cùng máy đó thì hỏi có ngắt tất cả không.
async function userExit() {
  const others = session ? peersOf(curHost) : [];
  if (!others.length) return endSession();
  const host = hostKey(curHost);
  const v = await openSheet(`<h2>Ngắt kết nối</h2><p class="sub">Thiết bị này còn ${others.length} cửa sổ khác đang điều khiển ${esc(curInfo?.name || curHost?.name || 'máy này')}.</p>
    <div class="sheet-actions" style="flex-wrap:wrap"><button class="btn ghost" data-v="">Huỷ</button><button class="btn ghost" data-v="one">Chỉ cửa sổ này</button><button class="btn danger" data-v="all">Ngắt tất cả</button></div>`,
  (sh, close) => sh.querySelectorAll('[data-v]').forEach(b => b.onclick = () => close(b.dataset.v)));
  if (!v) return;
  if (v === 'all') bc?.postMessage({ t: 'close', host, from: TAB });
  endSession();
  if (IS_DUAL) window.close();
}

function endSession(reason) {
  if (endSession.busy) return;
  endSession.busy = true;
  try { doEndSession(reason); } finally { endSession.busy = false; }
}
let lastEnd = { reason: '', t: 0 };
function doEndSession(reason) {
  lastEnd = { reason: reason || '', t: performance.now() };
  if (sheetClose) closeSheet(null);
  xfer?.stopAll(); xfer = null;
  $('#hostClip').classList.add('hidden'); $('#dropZone').classList.add('hidden');
  setTimeout(() => { if (!xfer) $('#xferPanel').classList.add('hidden'); }, 4000);
  if (session && !session.closed) session.close(reason);
  if (session) bc?.postMessage({ t: 'gone', tab: TAB });
  session = null;
  input?.detach(); keyboard?.detach(); keyboard?.hideSoft();
  pads?.stop(); pads = null;
  media.cam = media.mic = false; media.status = null; media.told = {}; updateMediaButtons();
  input = null; keyboard = null; hello = null;
  const v = $('#video'); v.srcObject = null;
  $('#audio').srcObject = null;
  $('#toolbar').classList.add('hidden');
  $('#statsBox').classList.add('hidden');
  $('#cursor').style.display = 'none';
  $('#viewport').style.transform = '';
  wakeLock?.release?.().catch(() => {}); wakeLock = null;
  if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
  screen.orientation?.unlock?.();
  window.TailDeskNative?.setLandscape?.(null);
  showView('home');
  if (reason) toast(reason, 5000);
  renderHome();
}

// ---------- Bàn phím ảo: đẩy khung hình lên thay vì thu nhỏ ----------
let nativeIme = null; // chiều cao bàn phím do app Android báo (px CSS)
let vkInset = 0; // chiều cao bàn phím ảo do trình duyệt báo (VirtualKeyboard API)
function vvInset() {
  const vv = window.visualViewport;
  return Math.max(vkInset, vv ? Math.max(0, Math.round(window.innerHeight - vv.height - vv.offsetTop)) : 0);
}
if (navigator.virtualKeyboard && !api.env.native) {
  // Bảo trình duyệt đừng tự co trang khi bàn phím mở; TailDesk tự đẩy khung hình tới chỗ đang gõ.
  try {
    navigator.virtualKeyboard.overlaysContent = true;
    navigator.virtualKeyboard.addEventListener('geometrychange', e => { vkInset = Math.round(e.target.boundingRect.height); updateInset(); });
  } catch {}
}
function updateInset() {
  if (!input) return;
  const kbOpen = keyboard?.isOpen();
  const ime = kbOpen ? (nativeIme ?? vvInset()) : 0;
  $('#keybar').style.bottom = ime + 'px';
  input.setBottomInset(kbOpen ? ime + $('#keybar').offsetHeight : 0);
}
window.tdIme = px => {
  const was = nativeIme || 0;
  nativeIme = px;
  // Người dùng tự đóng bàn phím (nút Back/mũi tên xuống) → ẩn luôn thanh phím
  if (was > 0 && px === 0 && keyboard?.isOpen()) keyboard.hideSoft();
  updateInset();
};
window.visualViewport?.addEventListener('resize', () => { if (nativeIme == null) updateInset(); });

// ---------- Nút nổi (FAB): chạm = mở menu, giữ-kéo = di chuyển ----------
(() => {
  const fab = $('#fab');
  const pos = api.LS.get('td.fab', null);
  const place = (x, y) => {
    const W = window.innerWidth, H = window.innerHeight;
    x = Math.min(Math.max(x, 0.02), 0.98); y = Math.min(Math.max(y, 0.04), 0.96);
    fab.style.left = (x * W - 23) + 'px'; fab.style.top = (y * H - 23) + 'px'; fab.style.right = 'auto';
    fab.dataset.x = x; fab.dataset.y = y;
  };
  if (pos) place(pos.x, pos.y);
  window.addEventListener('resize', () => { if (fab.dataset.x) place(+fab.dataset.x, +fab.dataset.y); });
  let st = null;
  fab.addEventListener('pointerdown', e => { e.preventDefault(); e.stopPropagation(); fab.setPointerCapture(e.pointerId); st = { x: e.clientX, y: e.clientY, drag: false }; });
  fab.addEventListener('pointermove', e => {
    if (!st) return;
    if (!st.drag && Math.hypot(e.clientX - st.x, e.clientY - st.y) > 8) { st.drag = true; fab.classList.add('dragging'); }
    if (st.drag) place(e.clientX / window.innerWidth, e.clientY / window.innerHeight);
  });
  fab.addEventListener('pointerup', e => {
    e.stopPropagation();
    if (st?.drag) api.LS.set('td.fab', { x: +fab.dataset.x, y: +fab.dataset.y });
    else toggleToolbar();
    fab.classList.remove('dragging'); st = null;
  });
})();

$('#tbZoomIn').onclick = () => { const z = input?.zoomBy(1.5); if (z) $('#tbZoomLbl').textContent = z.toFixed(1) + '×'; };
$('#tbZoomOut').onclick = () => { const z = input?.zoomBy(1 / 1.5); if (z) $('#tbZoomLbl').textContent = z <= 1 ? 'Phóng to' : z.toFixed(1) + '×'; };

// ---------- Thanh công cụ ----------
function toggleToolbar(force) {
  const tb = $('#toolbar');
  const show = force ?? tb.classList.contains('hidden');
  tb.classList.toggle('hidden', !show);
  $('#toolHandle').classList.toggle('hidden', show);
  clearTimeout(tbTimer);
  if (show) tbTimer = setTimeout(() => toggleToolbar(false), 6000);
}
$('#toolHandle').addEventListener('click', () => toggleToolbar(true));
$('#toolbar').addEventListener('pointerdown', () => { clearTimeout(tbTimer); tbTimer = setTimeout(() => toggleToolbar(false), 6000); });
$('#stage').addEventListener('pointerdown', () => { if (!$('#toolbar').classList.contains('hidden')) toggleToolbar(false); }, true);

$('#tbExit').onclick = () => userExit();
$('#tbStats').onclick = () => toggleStats();
$('#tbFull').onclick = () => toggleFullscreen();
$('#tbKeyboard').onclick = () => { toggleToolbar(false); keyboard?.toggleSoft(); };
$('#tbLock').onclick = () => { toggleToolbar(false); input?.locked ? input.unlockPointer() : input?.lockPointer(); };
$('#tbMode').onclick = () => {
  settings.touchMode = settings.touchMode === 'touchpad' ? 'touch' : 'touchpad'; saveSettings();
  input?.setMode(settings.touchMode);
  $('#tbMode span').textContent = settings.touchMode === 'touchpad' ? 'Touchpad' : 'Cảm ứng';
  updateZoomMode();
  if (settings.localZoom === false) input?.showHint(zoomModeInfo()[1], 2400);
};
// Nút này quyết định thao tác nhiều ngón tác động lên đâu:
//  - bật: phóng to/dời khung nhìn trên thiết bị này;
//  - tắt + Touchpad: gửi phóng to và cuộn sang máy tính;
//  - tắt + Màn hình cảm ứng: gửi nguyên mọi thao tác chạm sang máy tính (như máy tính có màn hình cảm ứng).
function zoomModeInfo() {
  if (settings.localZoom !== false) return ['Zoom: máy này', 'Chụm/kéo hai ngón: phóng to và dời khung nhìn trên thiết bị này'];
  if (settings.touchMode === 'touch' && input?.hostTouch && !input.hostTouchFailed) return ['Chạm: máy tính', 'Mọi thao tác chạm được gửi sang máy tính như màn hình cảm ứng thật'];
  return ['Zoom: máy tính', 'Chụm/kéo hai ngón: phóng to và cuộn trên máy tính'];
}
function updateZoomMode() {
  $('#tbZoomMode').classList.toggle('on', settings.localZoom !== false);
  $('#tbZoomMode span').textContent = zoomModeInfo()[0];
}
$('#tbZoomMode').onclick = () => {
  input?.cancelDirectTouches();
  settings.localZoom = settings.localZoom === false; saveSettings(); updateZoomMode();
  input?.showHint(zoomModeInfo()[1], 2400);
};
updateZoomMode();
$('#tbQuality').onclick = () => qualitySheet();

// ---------- Âm thanh & camera: dùng thiết bị của máy tính hay của thiết bị này ----------
function updateMediaButtons() { $('#tbMedia').classList.toggle('on', media.cam || media.mic); }
const hostHasMediaMenu = () => !!hello?.caps?.mediaMenu; // máy tính từ bản 1.2.5: nhận lệnh bật/tắt và báo trạng thái
function sendMediaState() { session?.send(['media', { cam: media.cam, mic: media.mic, micDefault: settings.micDefault !== false }]); }

function setAudioOut(v) {
  settings.audioOut = v; saveSettings();
  $('#audio').muted = v === 'host';
  if (v !== 'host') $('#audio').play().catch(() => {});
  if (hostHasMediaMenu()) session?.send(['aout', v]);
  else session?.send(['q', { fps: hello?.fps || settings.fps, kbps: hello?.kbps || settings.kbps, mode: hello?.mode || settings.mode, maxW: 0, maxH: 0, colorAccurate: settings.colorAccurate, drawCursor: settings.drawCursor, smooth: smoothOn(), zeroDelay: settings.smooth !== 'on', audioOut: v }]);
}

// Bật/tắt camera hoặc micro của thiết bị này. Trả về true nếu đã đổi được.
async function setClientMedia(kind, want, facing) {
  if (!session) return false;
  if (want && needsHttps() && !navigator.mediaDevices?.getUserMedia) {
    closeSheet(null); toggleToolbar(false);
    httpsSheet(curHost, curInfo, (kind === 'cam' ? 'Camera' : 'Micro') + ' cần trang HTTPS');
    return false;
  }
  let ok = true;
  try {
    if (kind === 'cam') { await session.setCamera(want, facing || media.facing, settings.camQuality); if (facing) media.facing = facing; }
    else await session.setMic(want);
    media[kind] = want;
    delete media.told[kind];
  } catch (e) {
    ok = false;
    const what = kind === 'cam' ? 'camera' : 'micro';
    toast(e.name === 'NotAllowedError' ? `Bạn chưa cho phép dùng ${what}. Hãy cho phép trong cài đặt của trình duyệt hoặc của ứng dụng.` : e.name === 'NotFoundError' || e.name === 'OverconstrainedError' ? `Thiết bị này không có ${what} phù hợp` : e.name === 'NotReadableError' ? `Một ứng dụng khác đang dùng ${what} của thiết bị này` : e.message, 5000);
  }
  sendMediaState(); updateMediaButtons(); media.render?.();
  return ok;
}

// Diễn giải trạng thái do máy tính báo về thành một dòng dễ hiểu. Trả về [kiểu, nội dung]; kiểu: '' | 'ok' | 'warn'.
function camLine() {
  if (!media.cam) return ['', 'Ứng dụng trên máy tính đang dùng camera của chính máy tính.'];
  const pick = 'Trong ứng dụng trên máy tính, chọn camera “DirectShow Softcam”.';
  const c = media.status?.cam;
  if (!hostHasMediaMenu() || !c) return ['', 'Đang gửi hình sang máy tính. ' + pick];
  if (c.err) return ['warn', 'Máy tính chưa dùng được camera này: ' + c.err];
  if (!c.track) return c.waited > 6 ? ['warn', 'Máy tính chưa nhận được hình từ thiết bị này. Hãy tắt rồi bật lại; nếu vẫn vậy thì ngắt và kết nối lại.'] : ['', 'Đang gửi hình sang máy tính…'];
  if (c.fps < 1) return c.waited > 10 ? ['warn', 'Máy tính nhận được dữ liệu nhưng chưa giải mã ra hình. Hãy tắt rồi bật lại.'] : ['', 'Máy tính đang chuẩn bị hình…'];
  return ['ok', `Máy tính đang nhận hình (${Math.round(c.fps)} hình/giây). ` + (c.inUse ? 'Có ứng dụng trên máy tính đang dùng camera này.' : pick) + (c.note ? ' Lưu ý: ' + c.note + '.' : '')];
}
function micLine() {
  if (!media.mic) return ['', 'Ứng dụng trên máy tính đang dùng micro của chính máy tính.'];
  const pick = 'Trong ứng dụng trên máy tính, chọn micro “CABLE Output”.';
  const m = media.status?.mic;
  if (!hostHasMediaMenu() || !m) return ['', 'Đang gửi tiếng sang máy tính. ' + pick];
  if (m.err) return ['warn', 'Máy tính chưa dùng được micro này: ' + m.err];
  if (!m.track) return m.waited > 6 ? ['warn', 'Máy tính chưa nhận được tiếng từ thiết bị này. Hãy tắt rồi bật lại; nếu vẫn vậy thì ngắt và kết nối lại.'] : ['', 'Đang gửi tiếng sang máy tính…'];
  if (!m.flow && m.waited > 8) return ['warn', 'Máy tính chưa nhận được tiếng. Hãy tắt rồi bật lại.'];
  if (m.default) return ['ok', `Máy tính đang nhận tiếng. Micro mặc định của Windows hiện là “${m.default}”, nên ứng dụng dùng micro mặc định sẽ nghe được ngay.`];
  if (m.defaultErr) return ['warn', `Máy tính đang nhận tiếng, nhưng không đổi được micro mặc định (${m.defaultErr}). ${pick}`];
  return ['ok', 'Máy tính đang nhận tiếng. ' + pick];
}

function onMediaStatus(st) {
  media.status = st;
  media.render?.();
  if (media.render) return; // đang mở menu: trạng thái đã hiện ngay trong đó
  for (const [kind, line, icon] of [['cam', camLine(), '📷'], ['mic', micLine(), '🎤']]) {
    if (!media[kind] || !line[0] || media.told[kind] === line[0]) continue;
    media.told[kind] = line[0]; // mỗi lần đổi trạng thái chỉ báo một lần
    toast(`${icon} ${line[1]}`, line[0] === 'warn' ? 7000 : 4500);
  }
}

function mediaSheet() {
  toggleToolbar(false);
  const camVal = () => media.cam ? media.facing : 'off';
  openSheet(`
    <h2>Âm thanh & camera</h2>
    <p class="sub">Chọn dùng loa, micro, camera của máy tính hay của thiết bị này. Đổi được ngay trong lúc đang kết nối.</p>
    <div class="field"><label>🔊 Tiếng của máy tính phát ra ở</label>${seg('audioOut', AUDIO_OUT, settings.audioOut)}</div>
    <div class="field"><label>🎤 Máy tính dùng micro của</label>${seg('mic', [['off', '🖥️ Máy tính'], ['on', '📱 Thiết bị này']], media.mic ? 'on' : 'off')}
      <div class="media-line" id="micLine"></div></div>
    <label class="switch"><span>Tự đặt làm micro mặc định của Windows<small>Ứng dụng trên máy tính nghe được ngay, không phải chọn lại micro. Khi tắt hoặc ngắt kết nối, micro cũ được trả lại.</small></span><input type="checkbox" id="micDefault" ${settings.micDefault !== false ? 'checked' : ''}></label>
    <div class="field" style="margin-top:14px"><label>📷 Máy tính dùng camera của (thiết bị này: camera trước hoặc sau)</label>${seg('cam', [['off', '🖥️ Máy tính'], ['user', '📱 Trước'], ['environment', '📱 Sau']], camVal())}
      <div class="media-line" id="camLine"></div></div>
    <div class="field"><label>Hình camera gửi sang máy tính</label>${seg('camQ', [['low', 'Mượt (360p)'], ['mid', 'Vừa (540p)'], ['high', 'Nét (720p)']], settings.camQuality)}
      <div class="hint">Hình càng nhỏ thì càng ít trễ. Nếu camera bị chậm, chọn “Mượt”.</div></div>
    <div class="sheet-actions"><button class="btn" data-close>Xong</button></div>`,
  (sh, close) => {
    const setSeg = (name, v) => sh.querySelectorAll(`[data-seg=${name}] button`).forEach(b => b.classList.toggle('on', b.dataset.v === v));
    const render = media.render = () => {
      if (!sh.querySelector('#camLine')) { media.render = null; return; } // menu đã đóng
      for (const [id, [cls, text]] of [['#camLine', camLine()], ['#micLine', micLine()]]) {
        const el = sh.querySelector(id);
        el.className = 'media-line ' + cls;
        el.textContent = (cls === 'ok' ? '✓ ' : cls === 'warn' ? '⚠ ' : '') + text;
      }
      setSeg('cam', camVal()); setSeg('mic', media.mic ? 'on' : 'off');
    };
    bindSegs(sh, async (k, v) => {
      if (k === 'audioOut') return setAudioOut(v);
      if (k === 'camQ') { settings.camQuality = v; saveSettings(); if (media.cam) await setClientMedia('cam', true); return; }
      if (k === 'mic') await setClientMedia('mic', v === 'on');
      if (k === 'cam') await setClientMedia('cam', v !== 'off', v === 'off' ? null : v);
      render();
    });
    sh.querySelector('#micDefault').onchange = e => { settings.micDefault = e.target.checked; saveSettings(); sendMediaState(); };
    sh.querySelector('[data-close]').onclick = () => close();
    render();
  }).then(() => { media.render = null; });
}

function onMediaInfo(m) {
  // Camera/micro: máy tính bản mới báo qua "media" (hiện trong menu Âm thanh & camera); bản cũ chỉ có thông báo này.
  if (!hostHasMediaMenu()) {
    if (m.camera) toast(m.camera === 'ok' ? '📷 Camera đang được dùng làm camera ảo “DirectShow Softcam” trên máy tính' : 'Camera ảo: ' + m.camera, 4500);
    if (m.mic) toast(m.mic.startsWith('ok:') ? '🎤 Micro đang phát vào máy tính. Trong ứng dụng, chọn micro “CABLE Output”.' : 'Micro ảo: ' + m.mic, 5000);
  }
  if (m.note) toast(m.note, 6000);
  if (m.gamepad && m.gamepad !== 'ok') toast('Tay cầm: ' + m.gamepad, 5000);
  if (m.touch) { // máy tính không nhận chạm trực tiếp → quay về điều khiển bằng chuột giả lập
    if (input) { input.cancelDirectTouches(); input.hostTouchFailed = true; }
    updateZoomMode();
    toast(m.touch + '. Thao tác chạm sẽ được chuyển thành chuột như trước.', 6000);
  }
  if (m.display?.startsWith('only:')) toast(`🔒 Đang dùng màn hình ảo ${m.display.slice(5)}. Màn hình thật của máy tính đã tắt và sẽ bật lại khi ngắt kết nối.`, 6000);
  else if (m.display) toast(m.display.startsWith('ok:') ? `➕ Đã thêm màn hình phụ ${m.display.slice(3)}. Kéo cửa sổ trên máy tính sang màn hình này để dùng.` : 'Không thêm được màn hình phụ, đang xem màn hình có sẵn. ' + m.display, 6000);
}
$('#tbMedia').onclick = () => mediaSheet();
$('#tbDual').onclick = () => { toggleToolbar(false); addScreen(); };
$('#tbDualOff').onclick = () => { toggleToolbar(false); revokeScreen(); };
$('#tbClip').onclick = () => clipSheet();
$('#tbFiles').onclick = () => fileSheet();
$('#btnCancelConn').onclick = () => endSession();

function qualitySheet() {
  toggleToolbar(false);
  const s = { fps: hello?.fps || settings.fps, kbps: hello?.kbps || settings.kbps, mode: hello?.mode || settings.mode, resolution: settings.resolution, colorAccurate: settings.colorAccurate, drawCursor: settings.drawCursor, smooth: settings.smooth };
  const apply = () => {
    const [maxW, maxH] = resolutionLimit(s.resolution);
    const smooth = smoothOn(s.smooth, +s.kbps);
    const buffer = s.smooth === 'on';
    session?.send(['q', { fps: +s.fps, kbps: +s.kbps, mode: s.mode, maxW, maxH, colorAccurate: s.colorAccurate, drawCursor: s.drawCursor, smooth, zeroDelay: !buffer, audioOut: settings.audioOut }]);
    session?.applySmooth(buffer);
    const reChroma = hello?.crd && !!s.colorAccurate !== !!hello.c444 && chroma444().includes(hello.codec);
    Object.assign(settings, { fps: +s.fps, kbps: +s.kbps, mode: s.mode, resolution: s.resolution, colorAccurate: s.colorAccurate, drawCursor: s.drawCursor, smooth: s.smooth }); saveSettings();
    input?.renderCursor();
    if (reChroma) { // dạng màu 4:2:0 ↔ 4:4:4 được chốt lúc bắt tay → kết nối lại
      toast(s.colorAccurate ? 'Kết nối lại để nhận hình 4:4:4…' : 'Kết nối lại để về 4:2:0…', 2500);
      const h = curHost, o = { ...lastConn };
      if (sheetClose) closeSheet(null);
      endSession();
      setTimeout(() => connect(h, o), 500);
      return;
    }
    toast('Đang áp dụng…', 1500);
  };
  openSheet(`
    <h2>Chất lượng hình</h2><p class="sub">Đang dùng ${esc((hello?.codec || '').toUpperCase())}${hello?.c444 ? ' 4:4:4' : ''} · ${esc(hello?.encoder || '')} · ${hello?.width}×${hello?.height}</p>
    <div class="field"><label>Mục đích</label>${seg('mode', [['gaming', '🎮 Chơi game'], ['balanced', 'Cân bằng'], ['graphics', '🎨 Đồ hoạ']], s.mode)}</div>
    <div class="field"><label>Khung hình/giây</label>${seg('fps', [[30, '30'], [60, '60'], [90, '90'], [120, '120'], [144, '144']], s.fps)}</div>
    <div class="field"><label>Độ phân giải</label>${seg('resolution', [['native', 'Gốc'], ['fit', 'Vừa máy này'], ['1440', '1440p'], ['1080', '1080p'], ['720', '720p']], s.resolution)}</div>
    <div class="field"><label>Bitrate</label><div class="range-row"><input type="range" min="2000" max="150000" step="1000" value="${s.kbps}"><output>${fmtMbps(s.kbps)}</output></div></div>
    <label class="switch"><span>Màu chuẩn xác tuyệt đối<small>Dùng khi chỉnh màu; tốn CPU hơn. Với AV1/VP9 mã hoá bằng CPU: hình đủ màu 4:4:4, chữ màu nét nhất${hello?.c444 ? ' (đang bật)' : ''}</small></span><input type="checkbox" data-k="colorAccurate" ${s.colorAccurate ? 'checked' : ''}></label>
    <label class="switch"><span>Hiện con trỏ thật của máy tính trong hình<small>Nên bật khi dùng làm màn hình phụ</small></span><input type="checkbox" data-k="drawCursor" ${s.drawCursor ? 'checked' : ''}></label>
    <div class="field" style="margin-top:10px"><label>Chống xé/vỡ hình</label>${seg('smooth', [['auto', 'Tự động'], ['on', 'Bật'], ['off', 'Tắt']], s.smooth)}</div>
    <div class="sheet-actions"><button class="btn ghost" data-close>Đóng</button><button class="btn" data-apply>Áp dụng</button></div>`,
  (sh, close) => {
    bindSegs(sh, (k, v) => { s[k] = v; });
    const r = sh.querySelector('input[type=range]');
    r.oninput = () => { s.kbps = +r.value; r.nextElementSibling.textContent = fmtMbps(s.kbps); };
    sh.querySelectorAll('input[data-k]').forEach(c => c.onchange = e => { s[c.dataset.k] = e.target.checked; });
    sh.querySelector('[data-close]').onclick = () => close();
    sh.querySelector('[data-apply]').onclick = () => { apply(); close(); };
  });
}

let clipWaiting = null;
function clipSheet() {
  toggleToolbar(false);
  openSheet(`
    <h2>Clipboard</h2><p class="sub">Chép văn bản qua lại giữa thiết bị này và máy tính.</p>
    <div class="field"><textarea id="clipText" rows="5" placeholder="Dán văn bản cần gửi vào đây"></textarea></div>
    <div class="sheet-actions">
      <button class="btn subtle" data-get>⬇ Lấy từ máy tính</button>
      <button class="btn" data-send>⬆ Gửi sang máy tính</button>
    </div>
    <div class="sheet-actions" style="margin-top:8px"><button class="btn ghost" data-close>Đóng</button></div>`,
  async (sh, close) => {
    const ta = sh.querySelector('#clipText');
    try { const t = await navigator.clipboard.readText(); if (t) ta.value = t; } catch {}
    sh.querySelector('[data-send]').onclick = () => { session?.send(['clip', ta.value]); toast('Đã gửi – nhấn Ctrl+V trên máy tính để dán'); close(); };
    sh.querySelector('[data-get]').onclick = () => { clipWaiting = ta; session?.send(['clipget']); };
    sh.querySelector('[data-close]').onclick = () => close();
  });
}
async function onClip(text) {
  if (clipWaiting) { clipWaiting.value = text; clipWaiting = null; }
  try { await navigator.clipboard.writeText(text); toast('Đã chép nội dung từ máy tính vào clipboard'); } catch {}
}

// ---------- Truyền file ----------
localClip.probe(); // trang mở từ TailDesk trên chính máy này → đặt được file vào clipboard của máy
// 1) Thả file/thư mục vào cửa sổ → đặt đúng chỗ con trỏ trên máy tính. 2) Ctrl+V file đã chép trên thiết bị → dán vào máy tính.
// 3) Hộp thoại Truyền file: duyệt thư mục trên máy tính, gửi lên, tải về. Chép (Ctrl+C) file trên máy tính → hiện khay để tải về
//    hoặc kéo thẳng ra màn hình của thiết bị.
let pasteWait = 0, pasteLate = 0;
const filesReady = () => {
  if (!xfer?.ready) { toast(hello && !hello.files ? 'Máy tính đang chạy TailDesk bản cũ – cập nhật lên 1.5.0 để truyền file' : 'Chưa kết nối xong, thử lại sau giây lát'); return false; }
  return true;
};
const sendResult = r => { if (r) toast(r.ok ? r.msg : 'Không gửi được: ' + r.msg, 5000); };
const sendFail = e => toast('Không gửi được: ' + e.message, 5000);

// Sự kiện dán (Ctrl+V trong cửa sổ TailDesk) – lấy thứ đang nằm trong clipboard của thiết bị:
//   file/thư mục chép từ trình quản lý file → gửi lên, máy tính đặt vào clipboard dạng file rồi dán
//   chữ → đồng bộ clipboard của máy tính rồi dán
//   hình (chụp màn hình, "Copy image"…) → gửi lên, máy tính đặt vào clipboard dạng HÌNH rồi dán
// Trình duyệt đưa hình trong clipboard tới dưới dạng một file image/png tên "image.png" vừa được tạo. Chép ô Excel thì có cả
// chữ lẫn hình như vậy → ưu tiên chữ.
const isClipImage = f => /^image\//.test(f.type) && /^image\.\w+$/.test(f.name) && Date.now() - f.lastModified < 15000;

// Bên nào chép SAU thì Ctrl+V dán thứ của bên đó. Trình duyệt không báo khi clipboard của thiết bị đổi, nên suy ra:
//   - máy tính báo clipboard của nó vừa đổi (hoặc người dùng vừa bấm Ctrl+C/Ctrl+X trong phiên) → máy tính mới hơn;
//   - cửa sổ TailDesk mất quyền nhập (người dùng sang ứng dụng khác trên thiết bị, có thể đã chép gì đó) → không chắc nữa,
//     khi đó so nội dung: thứ đã gửi lên rồi, thứ vừa nhận từ máy tính, hay thứ đã thấy từ trước thì không gửi lại.
// Khi máy tính mới hơn, Ctrl+V chỉ là phím Ctrl+V: clipboard của máy tính được giữ nguyên vẹn (định dạng, hình gốc, file).
const clipState = {
  hostNewer: false, pushed: '', stale: new Set(), hostText: null, hostImg: '',
  reset() { this.hostNewer = false; this.pushed = ''; this.stale.clear(); this.hostText = null; this.hostImg = ''; },
};
function hostCopied() { clipState.hostNewer = true; clipState.pushed = ''; }
window.addEventListener('blur', () => { clipState.hostNewer = false; });
// Dấu nhận biết một hình: kích thước + màu thu nhỏ 8×8 (PNG bị trình duyệt nén lại nên không so byte được).
async function imageSig(blob) {
  try {
    const bm = await createImageBitmap(blob), c = new OffscreenCanvas(8, 8), x = c.getContext('2d');
    x.drawImage(bm, 0, 0, 8, 8);
    return `${bm.width}x${bm.height}:${[...x.getImageData(0, 0, 8, 8).data].map(v => v >> 3).join('')}`;
  } catch { return ''; }
}
const sendCtrlV = fromKey => {
  if (fromKey) { session.send(['k', 'KeyV', 1]); session.send(['k', 'KeyV', 0]); }
  else { session.send(['k', 'ControlLeft', 1]); session.send(['k', 'KeyV', 1]); session.send(['k', 'KeyV', 0]); session.send(['k', 'ControlLeft', 0]); }
};
document.addEventListener('paste', async e => {
  if (!session || !$('#sheet').classList.contains('hidden')) return;
  const fromKey = !!pasteWait;
  if (!fromKey && performance.now() - pasteLate < 1500) { e.preventDefault(); return; } // đã gửi Ctrl+V thay rồi
  // Linux/ChromeOS: bấm nút giữa chuột làm trình duyệt "dán vùng chọn" → không phải người dùng muốn dán, bỏ qua
  // (nếu không, giữ nút giữa để Pan trong AutoCAD sẽ thành lệnh dán).
  if (!fromKey && input && (input.held & 4 || performance.now() - (input.midAt || 0) < 1000)) { e.preventDefault(); return; }
  clearTimeout(pasteWait); pasteWait = 0;
  e.preventDefault();
  const files = [...(e.clipboardData?.files || [])];
  const t = e.clipboardData?.getData('text/plain');
  const shot = files.length === 1 && isClipImage(files[0]) ? files[0] : null;
  const realFiles = files.length && !shot ? filesOf(files) : null;
  const cs = clipState;
  let sig = realFiles ? 'f:' + files.map(f => `${f.name}/${f.size}/${f.lastModified}`).join('|') : t ? 't:' + t : shot ? 'i:' + await imageSig(shot) : '';
  // Clipboard của thiết bị không có gì mới so với máy tính → chỉ bấm Ctrl+V, máy tính dán thứ nó đang giữ.
  const fromHost = (t && !realFiles && t === cs.hostText) || (shot && !t && sig === 'i:' + cs.hostImg);
  if (!sig || cs.hostNewer || fromHost || sig === cs.pushed || cs.stale.has(sig)) {
    if (sig && cs.hostNewer) cs.stale.add(sig);
    return sendCtrlV(fromKey);
  }
  if (realFiles) {
    if (!filesReady()) return;
    cs.pushed = sig;
    toast(`Đang gửi ${files.length} file sang máy tính để dán…`, 2500);
    xfer.send(realFiles, 'clip').then(sendResult, err => { cs.pushed = ''; sendFail(err); });
    return;
  }
  if (t) {
    cs.pushed = sig;
    session.send(['clip', t]);
    return sendCtrlV(fromKey);
  }
  if (!filesReady()) return;
  if (!hello?.clipImg) return toast('Máy tính đang chạy TailDesk bản cũ – cập nhật lên 1.5.2 để dán hình', 5000);
  cs.pushed = sig;
  xfer.send([{ file: shot, rel: 'image.png' }], 'img').then(r => { if (r && !r.ok) { cs.pushed = ''; sendResult(r); } }, err => { cs.pushed = ''; sendFail(err); });
}, true);

// Chữ vừa chép trên máy tính → chép luôn vào clipboard của thiết bị (khi cửa sổ TailDesk đang được dùng).
async function hostCopiedText(text) {
  hostCopied(); clipState.hostText = text;
  if (!document.hasFocus() || settings.clipSync === false) return;
  try { await navigator.clipboard.writeText(text); } catch {}
}

// Hình vừa chép trên máy tính (chụp màn hình, "Copy image"…) → đặt vào clipboard của thiết bị. Không đặt được (cửa sổ không
// được chọn, trình duyệt không cho) thì hiện khay để bấm chép hoặc tải về.
async function hostCopiedImage(blob) {
  hostCopied(); clipState.hostImg = await imageSig(blob);
  if (settings.clipSync === false || !blob.size) return;
  const write = () => navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
  try {
    if (!document.hasFocus() || !window.ClipboardItem) throw 0;
    await write();
    toast('Đã chép hình từ máy tính – bấm Ctrl+V trên thiết bị này để dán', 3000);
  } catch { showHostImage(blob, window.ClipboardItem ? write : null); }
}
function showHostImage(blob, write) {
  const el = $('#hostClip'), url = URL.createObjectURL(blob);
  el.innerHTML = `<header><b>Máy tính vừa chép một hình</b><button class="xf-x" data-close title="Ẩn">✕</button></header>
    <img class="hc-thumb" src="${url}" alt="">
    <div class="sheet-actions" style="margin-top:8px">${write ? '<button class="mini-btn" data-copy>Chép vào clipboard</button>' : ''}<button class="mini-btn" data-save>Tải về</button></div>`;
  el.classList.remove('hidden');
  el.onclick = async e => {
    if (e.target.closest('[data-close]')) return el.classList.add('hidden');
    if (e.target.closest('[data-copy]')) {
      try { await write(); toast('Đã chép hình – bấm Ctrl+V để dán'); el.classList.add('hidden'); } catch (err) { toast('Trình duyệt không cho chép hình: ' + (err?.message || err)); }
    }
    if (e.target.closest('[data-save]')) {
      el.classList.add('hidden');
      saveBlobAs(blob, 'hinh-tu-may-tinh.png').then(w => w && toast(w), err => toast('Không lưu được hình: ' + err.message));
    }
  };
  clearTimeout(showHostClip.t);
  showHostClip.t = setTimeout(() => { if (!el.matches(':hover')) el.classList.add('hidden'); }, 30000);
}

// File/thư mục vừa chép trên máy tính. Thiết bị nào cũng hiện khay để tải về. Riêng cửa sổ TailDesk trên Windows (localClip)
// còn đặt được thẳng vào clipboard của máy này để Ctrl+V như bình thường: tự làm khi tổng dung lượng nhỏ, lớn hơn thì chờ
// người dùng bấm (để không tự tải hàng trăm MB chỉ vì ai đó chép file trên máy tính).
const AUTO_CLIP_BYTES = 30 << 20;
let localSetKey = '', localJob = 0;
const clipKey = files => files.map(f => `${f.name}:${f.dir ? 'd' : f.size}`).join('|');
function hostCopiedFiles(files) {
  hostCopied();
  if (localClip.ok && clipKey(files) === localSetKey) return; // chính các file TailDesk vừa đặt vào clipboard máy này
  showHostClip(files);
  if (!localClip.ok || settings.clipSync === false) return;
  if (files.every(f => !f.dir) && files.reduce((s, f) => s + f.size, 0) <= AUTO_CLIP_BYTES) copyToLocalClipboard(files);
}
async function copyToLocalClipboard(files) {
  if (!filesReady()) return;
  const job = ++localJob, el = $('#hostClip'), note = t => { const n = el.querySelector('.hc-state'); if (n && job === localJob) n.textContent = t; };
  note('Đang chép vào clipboard của máy này…');
  try {
    await xfer.toLocalClipboard(files);
    if (job !== localJob) return;
    localSetKey = clipKey(files);
    note('Đã nằm trong clipboard của máy này – bấm Ctrl+V để dán.');
    toast(`Đã chép ${files.length > 1 ? files.length + ' mục' : files[0].name} từ máy tính – bấm Ctrl+V trên máy này để dán`, 4500);
  } catch (e) {
    note('Không chép được vào clipboard: ' + e.message);
    if (e.message !== 'Đã huỷ') toast('Không chép được vào clipboard: ' + e.message, 5000);
  }
}

// Thả file vào màn hình điều khiển.
{
  const stage = $('#stream'), zone = $('#dropZone');
  let depth = 0;
  const hasFiles = e => [...(e.dataTransfer?.types || [])].includes('Files') && !dragOut;
  stage.addEventListener('dragenter', e => { if (!session || !hasFiles(e)) return; e.preventDefault(); depth++; zone.classList.remove('hidden'); });
  stage.addEventListener('dragover', e => {
    if (!session || !hasFiles(e)) return;
    e.preventDefault(); e.dataTransfer.dropEffect = 'copy';
    if (input && !input.locked) { const p = input.toNorm(e.clientX, e.clientY); input.moveAbs(p.x, p.y); } // con trỏ trên máy tính đi theo
  });
  stage.addEventListener('dragleave', () => { if (--depth <= 0) { depth = 0; zone.classList.add('hidden'); } });
  stage.addEventListener('drop', e => {
    if (!session || !hasFiles(e)) return;
    e.preventDefault(); depth = 0; zone.classList.add('hidden');
    if (!filesReady()) return;
    if (input && !input.locked) { const p = input.toNorm(e.clientX, e.clientY); input.moveAbs(p.x, p.y); }
    const list = dropEntries(e.dataTransfer);
    list.then(async entries => {
      if (!entries.length) return toast('Không đọc được file vừa thả');
      await new Promise(r => setTimeout(r, 120)); // chờ con trỏ trên máy tính tới đúng chỗ thả
      return xfer.send(entries, 'drop');
    }).then(sendResult, sendFail);
  });
}

// Kéo file từ TailDesk ra màn hình/thư mục của thiết bị (Chrome trên máy tính): trình duyệt tự tải file về chỗ thả.
let dragOut = false;
function makeDraggable(el, entry) {
  el.draggable = true;
  const prep = () => { if (!entry.url && !entry.urlP && xfer?.ready) entry.urlP = xfer.url(entry.path).then(u => (entry.url = u)).catch(() => {}); };
  el.addEventListener('pointerenter', prep);
  el.addEventListener('dragstart', e => {
    prep();
    if (!entry.url) { e.preventDefault(); toast('Đang chuẩn bị file, kéo lại lần nữa'); return; }
    dragOut = true;
    const name = entry.name + (entry.dir ? '.zip' : '');
    e.dataTransfer.effectAllowed = 'copy';
    e.dataTransfer.setData('DownloadURL', `application/octet-stream:${name}:${entry.url}`);
    e.dataTransfer.setData('text/uri-list', entry.url);
  });
  el.addEventListener('dragend', () => { dragOut = false; });
}

// "C:\\Users\\a" → [["C:", "C:\\"], ["Users", "C:\\Users"], ["a", "C:\\Users\\a"]]
function crumbsOf(p) {
  if (!p) return [];
  const sep = p.includes('\\') ? '\\' : '/', abs = p.startsWith('/');
  let acc = abs ? '/' : '';
  return p.split(/[\\/]+/).filter(Boolean).map((s, i) => {
    acc = i === 0 && !abs ? s + sep : acc.endsWith(sep) ? acc + s : acc + sep + s;
    return [s, acc];
  });
}

const fileIcon = e => e.dir ? '📁' : /\.(png|jpe?g|gif|webp|bmp|heic)$/i.test(e.name) ? '🖼' : /\.(mp4|mkv|mov|avi|webm)$/i.test(e.name) ? '🎞' : /\.(zip|rar|7z)$/i.test(e.name) ? '🗜' : '📄';

function showHostClip(files) {
  const el = $('#hostClip');
  if (!files?.length) return el.classList.add('hidden');
  el.innerHTML = `<header><b>Máy tính vừa chép ${files.length > 1 ? files.length + ' mục' : '1 mục'}</b>
      ${localClip.ok ? '<button class="mini-btn" data-clipall title="Đặt vào clipboard của máy này để Ctrl+V">Chép vào clipboard</button>' : ''}${files.length > 1 ? '<button class="mini-btn" data-all>Tải tất cả</button>' : ''}<button class="xf-x" data-close title="Ẩn">✕</button></header>
    <div class="hc-files">${files.slice(0, 8).map((f, i) => `<div class="hc-file" data-i="${i}"><span>${fileIcon(f)} ${esc(f.name)}</span><small>${f.dir ? 'thư mục → .zip' : fmtSize(f.size)}</small><button class="mini-btn" data-get="${i}">Tải về</button></div>`).join('')}</div>
    ${files.length > 8 ? `<div class="hc-note">và ${files.length - 8} mục khác (bấm Tải tất cả)</div>` : ''}
    <div class="hc-note hc-state">${window.TailDeskNative ? 'File được lưu vào thư mục Tải xuống.' : localClip.ok ? 'Bấm “Chép vào clipboard” rồi Ctrl+V trên máy này, hoặc Tải về.' : 'Bấm Tải về, hoặc kéo tên file ra màn hình/thư mục của thiết bị này. (Trình duyệt không cho trang web đặt file vào clipboard của thiết bị.)'}</div>`;
  el.classList.remove('hidden');
  el.querySelectorAll('.hc-file').forEach(r => { if (!window.TailDeskNative) makeDraggable(r, files[+r.dataset.i]); });
  const get = f => xfer?.download(f).then(it => toast(`${it.name}: ${it.msg}`), e => e.message !== 'Đã huỷ' && toast('Không tải được: ' + e.message, 5000));
  el.onclick = e => {
    if (e.target.closest('[data-close]')) return el.classList.add('hidden');
    if (e.target.closest('[data-clipall]')) return copyToLocalClipboard(files);
    const g = e.target.closest('[data-get]');
    if (g) { if (filesReady()) get(files[+g.dataset.get]); return; }
    if (e.target.closest('[data-all]') && filesReady()) { files.forEach(get); el.classList.add('hidden'); }
  };
  clearTimeout(showHostClip.t);
  showHostClip.t = setTimeout(() => { if (!el.matches(':hover')) el.classList.add('hidden'); }, 30000);
}

function fileSheet() {
  toggleToolbar(false);
  if (!filesReady()) return;
  const key = 'td.fileDir.' + (curHost ? hostKey(curHost) : '');
  let cur = api.LS.get(key, '');
  openSheet(`
    <h2>Truyền file</h2>
    <p class="sub">Gửi file lên thư mục đang mở trên máy tính, hoặc tải file/thư mục (nén .zip) về thiết bị này. Có thể thả file vào danh sách để gửi.</p>
    <div class="fx-crumbs" id="fxCrumbs"></div>
    <div class="fx-list" id="fxList"><div class="fx-empty">Đang tải…</div></div>
    <input type="file" id="fxPick" multiple hidden><input type="file" id="fxPickDir" webkitdirectory multiple hidden>
    <div class="sheet-actions" style="margin-top:10px">
      <button class="btn subtle" data-up>⬆ Gửi file vào đây</button>
      <button class="btn subtle mouse-only" data-updir>⬆ Gửi cả thư mục</button>
      <button class="btn ghost" data-close>Đóng</button>
    </div>`,
  (sh, close) => {
    const list = sh.querySelector('#fxList'), crumbs = sh.querySelector('#fxCrumbs');
    const load = async path => {
      list.innerHTML = '<div class="fx-empty">Đang tải…</div>';
      let r;
      try { r = await xfer.list(path); } catch (e) {
        if (path) { cur = ''; api.LS.set(key, ''); return load(''); }
        list.innerHTML = `<div class="fx-empty">${esc(e.message)}</div>`; return;
      }
      cur = r.path; api.LS.set(key, cur);
      crumbs.innerHTML = `<button data-p="">Máy tính</button>` + crumbsOf(cur).map(([n, p]) => `<span>›</span><button data-p="${esc(p)}">${esc(n)}</button>`).join('');
      const ents = r.entries || [];
      list.innerHTML = ents.length ? ents.map((e, i) => `<div class="fx-row ${e.dir ? 'dir' : ''}" data-i="${i}">
          <span class="fx-i">${fileIcon(e)}</span><span class="fx-n" ${e.dir ? `data-open="${i}"` : ''} title="${esc(e.path)}">${esc(e.name)}</span>
          <small>${e.dir ? '' : fmtSize(e.size)}</small>${cur ? `<button class="mini-btn" data-dl="${i}" title="${e.dir ? 'Tải cả thư mục (nén .zip)' : 'Tải về'}">⬇</button>` : ''}</div>`).join('')
        : '<div class="fx-empty">Thư mục trống</div>';
      list.querySelectorAll('.fx-row').forEach(row => { if (cur && !window.TailDeskNative) makeDraggable(row, ents[+row.dataset.i]); });
      list.onclick = e => {
        const o = e.target.closest('[data-open]'); if (o) return load(ents[+o.dataset.open].path);
        const d = e.target.closest('[data-dl]');
        if (d) xfer.download(ents[+d.dataset.dl]).then(it => toast(`${it.name}: ${it.msg}`), e => e.message !== 'Đã huỷ' && toast('Không tải được: ' + e.message, 5000));
      };
      list.ondblclick = e => { const row = e.target.closest('.fx-row.dir'); if (row) load(ents[+row.dataset.i].path); };
      sh.querySelector('[data-up]').disabled = sh.querySelector('[data-updir]').disabled = !cur;
    };
    crumbs.onclick = e => { const b = e.target.closest('[data-p]'); if (b) load(b.dataset.p); };
    const upload = entries => {
      if (!cur) return toast('Mở một thư mục trên máy tính trước');
      if (!entries.length) return;
      const dir = cur;
      xfer.send(entries, 'dir', dir).then(r => { sendResult(r); if (sheetClose && cur === dir) load(dir); }, sendFail);
    };
    const pick = sh.querySelector('#fxPick'), pickDir = sh.querySelector('#fxPickDir');
    sh.querySelector('[data-up]').onclick = () => pick.click();
    sh.querySelector('[data-updir]').onclick = () => pickDir.click();
    pick.onchange = () => { upload(filesOf(pick.files)); pick.value = ''; };
    pickDir.onchange = () => { upload(filesOf(pickDir.files)); pickDir.value = ''; };
    list.addEventListener('dragover', e => { if (dragOut || ![...e.dataTransfer.types].includes('Files')) return; e.preventDefault(); e.stopPropagation(); list.classList.add('drag'); });
    list.addEventListener('dragleave', () => list.classList.remove('drag'));
    list.addEventListener('drop', e => {
      if (dragOut || ![...e.dataTransfer.types].includes('Files')) return;
      e.preventDefault(); e.stopPropagation(); list.classList.remove('drag');
      dropEntries(e.dataTransfer).then(upload);
    });
    sh.querySelector('[data-close]').onclick = () => close();
    load(cur);
  });
}

// ---------- Toàn màn hình, giữ màn hình sáng ----------
// Khoá phím (Keyboard Lock) để Esc, Alt+Tab, Win… đi sang máy tính thay vì thoát toàn màn hình. Chỉ hoạt động khi đang toàn màn hình
// và có thể bị mất khi trình duyệt đổi trạng thái, nên đặt lại mỗi lần vào toàn màn hình và mỗi lần chạm/bấm phím nếu chưa có.
let kbLocked = false, kbWarned = false, kbHinted = false;
async function lockKeys() {
  if (!document.fullscreenElement || window.TailDeskNative) return;
  try {
    await navigator.keyboard.lock();
    kbLocked = true;
    if (!kbHinted) { kbHinted = true; toast('Toàn màn hình: phím Esc được gửi sang máy tính. Thoát toàn màn hình bằng Ctrl+Alt+Shift+F (hoặc giữ Esc 2 giây).', 6500); }
  } catch {
    kbLocked = false;
    if (!kbWarned) { kbWarned = true; toast('Trình duyệt không cho giữ phím Esc nên Esc sẽ thoát toàn màn hình. Hãy dùng F11 (hoặc phím toàn màn hình của Chromebook) để toàn màn hình thay cho nút này.', 8000); }
  }
}
async function enterFullscreen() {
  if (window.TailDeskNative) return; // app Android tự toàn màn hình
  try {
    if (!document.fullscreenElement) await document.documentElement.requestFullscreen({ navigationUI: 'hide' });
  } catch {}
  await lockKeys();
}
function toggleFullscreen() { document.fullscreenElement ? document.exitFullscreen().catch(() => {}) : enterFullscreen(); }
document.addEventListener('fullscreenchange', () => {
  $('#tbFull').classList.toggle('on', !!document.fullscreenElement);
  setTimeout(() => input?.applyView(), 100);
  if (document.fullscreenElement) lockKeys(); else { kbLocked = false; try { navigator.keyboard?.unlock?.(); } catch {} }
});
for (const ev of ['pointerdown', 'keydown']) window.addEventListener(ev, () => { if (document.fullscreenElement && !kbLocked && kbHinted !== null) lockKeys(); }, true);
async function requestWakeLock() { try { wakeLock = await navigator.wakeLock?.request('screen'); } catch {} }
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && session) requestWakeLock();
  if (document.visibilityState === 'hidden') { keyboard?.releaseAll(); session?.send(['release']); }
});

// ---------- Cầu nối với app Android ----------
window.tdBack = () => {
  if (sheetClose) { closeSheet(null); return true; }
  if (keyboard && !$('#keybar').classList.contains('hidden')) { keyboard.hideSoft(); return true; }
  if (session) { toggleToolbar(true); return true; }
  return false;
};
window.tdNativeRel = (dx, dy) => input?.nativeRel(dx, dy);
window.tdNativeButton = (b, down) => session?.send(['b', b, down ? 1 : 0]);
window.tdNativeWheel = (dx, dy) => session?.send(['w', Math.round(dx), Math.round(dy)]);
window.tdNativeKey = (code, down) => session?.send(['k', code, down ? 1 : 0]);
window.tdNativeCaptureLost = () => { if (input) { input.locked = false; input.renderCursor(); $('#tbLock').classList.remove('on'); } };

// ================= KHỞI ĐỘNG =================
$('#btnAdd').onclick = () => editHost();
$('#btnSettings').onclick = () => settingsSheet();
$('#btnHelp').onclick = e => { e.preventDefault(); helpSheet(); };
$('#verLabel').textContent = 'TailDesk ' + VERSION;
$('#tbStats').classList.toggle('on', settings.showStats);

(async () => {
  await api.detectEnv();
  $('#envLabel').textContent = api.env.native ? 'Ứng dụng Android / Chromebook' : api.env.mode === 'nas' ? 'Bản web trên NAS' : api.env.pcClient ? 'Ứng dụng Windows · kết nối tới máy khác' : api.env.selfHost ? 'Mở trực tiếp từ máy tính' : 'Bản web';
  if (api.env.pcClient) document.title = 'TailDesk – Kết nối tới máy khác';
  renderHome();
  // Liên kết nhanh: ?add=ip[:port]&name=… (dùng từ bảng điều khiển của host)
  const q = new URLSearchParams(location.search);
  if (location.protocol === 'https:' && !api.env.native) $('#envLabel').textContent += ' · HTTPS';
  if (q.get('https')) {
    history.replaceState(null, '', location.pathname);
    toast('Đang ở bản HTTPS. Bấm “Kết nối”, sau đó mở “Âm thanh, camera” trên thanh công cụ.', 6000);
  }
  if (q.get('dual')) { // cửa sổ màn hình thứ hai: tự kết nối tới cùng máy với cách đã chọn ở cửa sổ đầu
    const hid = q.get('host'), disp = q.get('display') || 'clone', mon = +q.get('mon');
    history.replaceState(null, '', location.pathname);
    try {
      const h = (await api.listHosts()).find(x => x.id === hid);
      if (h) connect(h, { display: disp, monitor: mon >= 0 ? mon : undefined, second: true });
      // Cửa sổ màn hình thêm: tự vào toàn màn hình ở lần bấm/gõ phím đầu tiên (trình duyệt chỉ cho phép khi có thao tác của người dùng).
      const goFull = () => { if (!document.fullscreenElement) enterFullscreen(); };
      goFull();
      for (const ev of ['pointerdown', 'keydown']) window.addEventListener(ev, goFull, { once: true, capture: true });
    } catch {}
  }
  if (q.get('add')) {
    const [addr, port] = q.get('add').split(/:(?=\d+$)/);
    history.replaceState(null, '', location.pathname);
    editHost({ address: addr, port: +port || 4199, name: q.get('name') || '' });
  }
  if ('serviceWorker' in navigator && isSecureContext && !api.env.native) navigator.serviceWorker.register('sw.js').catch(() => {});
  setupInstall();
})();
