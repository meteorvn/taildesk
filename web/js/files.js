// Truyền file giữa thiết bị này và máy tính, qua kênh "file" của phiên (xem host/files.go).
// Ba cách dùng: thả file vào cửa sổ TailDesk, Ctrl+V file đã chép trên thiết bị, và hộp thoại Truyền file.

const CHUNK = 32 << 10;     // mỗi gói dữ liệu 32 KB
const HIGH = 4 << 20;       // hàng chờ gửi quá 4 MB thì tạm dừng đọc file
const READ = 1 << 20;       // đọc file từ đĩa mỗi lần 1 MB

export const fmtSize = n => n < 0 ? '' : n < 1024 ? `${n} B` : n < 1 << 20 ? `${(n / 1024).toFixed(0)} KB` : n < 1 << 30 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${(n / (1 << 30)).toFixed(2)} GB`;

export class FileXfer extends EventTarget {
  constructor(session, base) {
    super();
    this.session = session;
    this.base = base;           // địa chỉ máy tính, để tạo link tải khi kéo file ra ngoài
    this.seq = 1;
    this.wait = new Map();      // rid/b → {resolve, reject}
    this.downs = new Map();     // id → lượt tải về
    this.items = [];            // danh sách lượt truyền để hiện tiến độ
    session.addEventListener('filemsg', e => this.onMsg(e.detail));
    session.onFileChunk = d => this.onChunk(d);
  }
  get dc() { return this.session.filedc; }
  get ready() { return this.dc?.readyState === 'open'; }
  changed() { this.dispatchEvent(new Event('change')); }
  ctrl(m) { this.dc.send(JSON.stringify(m)); }

  async drain() {
    const dc = this.dc;
    while (dc.readyState === 'open' && dc.bufferedAmount > HIGH) {
      await new Promise(r => {
        const f = () => { dc.removeEventListener('bufferedamountlow', f); clearTimeout(t); r(); };
        const t = setTimeout(f, 400);
        dc.addEventListener('bufferedamountlow', f);
      });
    }
    if (dc.readyState !== 'open') throw new Error('Mất kết nối');
  }

  expect(key, ms = 20000) {
    return new Promise((resolve, reject) => {
      const t = setTimeout(() => { this.wait.delete(key); reject(new Error('Máy tính không trả lời (bản TailDesk trên máy tính có thể đã cũ)')); }, ms);
      this.wait.set(key, { resolve: v => { clearTimeout(t); resolve(v); }, reject: e => { clearTimeout(t); reject(e); } });
    });
  }
  settle(key, v, err) {
    const w = this.wait.get(key);
    if (!w) return;
    this.wait.delete(key);
    err ? w.reject(new Error(err)) : w.resolve(v);
  }

  onMsg(m) {
    switch (m.op) {
      case 'batchok': return this.settle('b' + m.b, m);
      case 'done': return this.settle('d' + m.b, m);
      case 'listing': case 'urlok': return this.settle('r' + m.rid, m);
      case 'saved': return;
      case 'meta': return this.downs.get(m.id)?.meta(m);
      case 'end': return this.downs.get(m.id)?.end(m);
      case 'clipchg': return this.dispatchEvent(new Event('clipchg'));
      case 'clipfiles': return this.dispatchEvent(new CustomEvent('clipfiles', { detail: m.files }));
      case 'clipimg': { // máy tính vừa chép một hình → nhận các gói rồi báo cho ứng dụng đặt vào clipboard của thiết bị
        if (this.imgId) this.downs.delete(this.imgId);
        const id = this.imgId = m.id, chunks = [];
        this.downs.set(id, {
          meta() {}, chunk: d => chunks.push(d), fail: () => this.downs.delete(id),
          end: () => { this.downs.delete(id); this.dispatchEvent(new CustomEvent('clipimage', { detail: new Blob(chunks, { type: 'image/png' }) })); },
        });
        return;
      }
      case 'cliptext': return this.dispatchEvent(new CustomEvent('cliptext', { detail: m.text }));
      case 'err':
        if (m.b != null) { this.settle('b' + m.b, null, m.msg); this.settle('d' + m.b, null, m.msg); }
        if (m.rid != null) this.settle('r' + m.rid, null, m.msg);
        if (m.id != null) {
          const d = this.downs.get(m.id);
          if (d) d.fail(m.msg);
          else for (const it of this.items) if (it.ids?.has(m.id)) { it.errors = (it.errors || 0) + 1; it.lastErr = m.msg; this.changed(); }
        }
    }
  }

  // ---------- Duyệt thư mục trên máy tính ----------
  async list(path) {
    const rid = this.seq++;
    const p = this.expect('r' + rid, 15000);
    this.ctrl({ op: 'list', rid, path });
    return p;
  }
  // Link tải trực tiếp từ máy tính (dùng khi kéo file ra màn hình của thiết bị).
  async url(path) {
    const rid = this.seq++;
    const p = this.expect('r' + rid, 8000);
    this.ctrl({ op: 'url', rid, path });
    const r = await p;
    return this.base + r.url;
  }

  // ---------- Gửi file lên máy tính ----------
  // entries: [{ file, rel }] (rel: đường dẫn tương đối, có thư mục con nếu gửi cả thư mục)
  // dest: 'drop' (thả vào chỗ con trỏ), 'clip' (dán bằng Ctrl+V), 'dir' (lưu vào thư mục `dir`)
  async send(entries, dest, dir = '') {
    if (!this.ready) throw new Error('Máy tính chưa sẵn sàng nhận file');
    if (!entries.length) return null;
    const b = this.seq++;
    const total = entries.reduce((s, e) => s + e.file.size, 0);
    const it = { up: true, name: entries.length === 1 ? entries[0].rel : `${entries.length} file`, total, done: 0, state: 'run', ids: new Set() };
    it.cancel = () => { it.state = 'cancel'; for (const id of it.ids) try { this.ctrl({ op: 'cancel', id }); } catch {} this.changed(); };
    this.items.push(it); this.changed();
    try {
      const ok = this.expect('b' + b);
      this.ctrl({ op: 'batch', b, dest, dir });
      it.target = (await ok).target;
      for (const { file, rel } of entries) {
        if (it.state !== 'run') break;
        const id = this.seq++;
        it.ids.add(id);
        this.ctrl({ op: 'put', b, id, name: rel, size: file.size });
        for (let off = 0; off < file.size && it.state === 'run'; off += READ) {
          const buf = new Uint8Array(await file.slice(off, off + READ).arrayBuffer());
          for (let i = 0; i < buf.length; i += CHUNK) {
            await this.drain();
            const part = buf.subarray(i, i + CHUNK);
            const pkt = new Uint8Array(4 + part.length);
            new DataView(pkt.buffer).setUint32(0, id);
            pkt.set(part, 4);
            this.dc.send(pkt);
            it.done += part.length;
          }
          this.changed();
        }
        if (it.state !== 'run') break;
        this.ctrl({ op: 'end', id });
      }
      if (it.state !== 'run') return null;
      const done = this.expect('d' + b, 120000);
      this.ctrl({ op: 'batchend', b });
      const r = await done;
      it.state = r.ok ? 'ok' : 'err';
      it.msg = r.msg;
      this.changed();
      return r;
    } catch (e) {
      if (it.state === 'run') { it.state = 'err'; it.msg = e.message; this.changed(); }
      throw e;
    }
  }

  // ---------- Tải file từ máy tính về ----------
  // Gọi ngay trong lúc người dùng bấm (để trình duyệt cho mở hộp thoại lưu file khi file lớn).
  // sinkOverride: nơi ghi khác mặc định (vd clipboard của máy này – xem localClip).
  download(entry, sinkOverride) {
    const id = this.seq++;
    const it = { up: false, name: entry.name + (entry.dir ? '.zip' : ''), total: entry.dir ? -1 : entry.size, done: 0, state: 'run' };
    this.items.push(it); this.changed();
    const sinkP = sinkOverride ? Promise.resolve(sinkOverride) : pickSink(it.name, it.total);
    const chunks = [];
    let sink = null, queue = Promise.resolve(), resolve, reject;
    const finished = new Promise((a, b) => { resolve = a; reject = b; });
    const d = {
      meta: m => { it.name = m.name; if (m.size >= 0) it.total = m.size; this.changed(); },
      chunk: data => {
        it.done += data.byteLength;
        if (sink) queue = queue.then(() => sink.write(data));
        else chunks.push(data);
        if (it.done % (1 << 20) < data.byteLength) this.changed(); // cập nhật tiến độ mỗi ~1 MB
      },
      end: async () => {
        this.downs.delete(id);
        try {
          await queue;
          if (sink) await sink.close();
          else saveBlob(new Blob(chunks), it.name);
          it.state = 'ok'; it.msg = sink?.where || 'Đã tải về';
          this.changed(); resolve(it);
        } catch (e) { d.fail(e.message); }
      },
      fail: msg => { this.downs.delete(id); it.state = 'err'; it.msg = msg; sink?.abort?.(); this.changed(); reject(new Error(msg)); },
    };
    it.cancel = () => { try { this.ctrl({ op: 'cancel', id }); } catch {} this.downs.delete(id); it.state = 'cancel'; sink?.abort?.(); this.changed(); };
    sinkP.then(s => {
      if (s === false) { it.state = 'cancel'; this.changed(); return reject(new Error('Đã huỷ')); }
      sink = s;
      // Dữ liệu đến trước khi chọn xong chỗ lưu → ghi bù.
      if (sink) for (const c of chunks.splice(0)) queue = queue.then(() => sink.write(c));
      this.downs.set(id, d);
      this.ctrl({ op: 'get', id, path: entry.path });
    });
    return finished;
  }
  // Nhận các file/thư mục vừa được chép (Ctrl+C) trên máy tính rồi đặt vào clipboard của máy này (chỉ khi localClip.ok).
  async toLocalClipboard(files) {
    const b = await localClip.begin();
    try {
      const used = new Set(), unzip = [];
      for (const f of files) {
        const base = f.name + (f.dir ? '.zip' : '');
        let name = base, k = 2;
        while (used.has(name.toLowerCase())) name = base.replace(/(\.[^.]*)?$/, ` (${k++})$1`);
        used.add(name.toLowerCase());
        if (f.dir) unzip.push(name); // thư mục tới ở dạng .zip → máy này giải nén lại thành thư mục
        await this.download(f, localClip.sink(b, name));
      }
      return await localClip.commit(b, unzip);
    } catch (e) { localClip.abort(b); throw e; }
  }
  onChunk(data) {
    const id = new DataView(data).getUint32(0);
    this.downs.get(id)?.chunk(data.slice(4));
  }

  active() { return this.items.some(i => i.state === 'run'); }
  clearDone() { this.items = this.items.filter(i => i.state === 'run'); this.changed(); }
  stopAll() { for (const i of this.items) if (i.state === 'run') i.cancel?.(); }
}

// Nơi lưu file tải về:
//  - ứng dụng Android: ghi vào thư mục Tải xuống qua cầu nối của ứng dụng
//  - Chrome trên máy tính, file lớn: hộp thoại chọn chỗ lưu, ghi thẳng ra đĩa (không giữ cả file trong bộ nhớ)
//  - còn lại: gom trong bộ nhớ rồi tải xuống như file bình thường (trả về null)
async function pickSink(name, size) {
  const nat = window.TailDeskNative;
  if (nat?.saveBegin) {
    const h = nat.saveBegin(name);
    if (!h) return null;
    const sink = {
      where: 'Đã lưu vào Tải xuống',
      write: async data => { if (!nat.saveChunk(h, b64(new Uint8Array(data)))) throw new Error('Không ghi được file (bộ nhớ đầy?)'); },
      close: async () => { const p = nat.saveEnd(h); if (!p) throw new Error('Không lưu được file'); sink.where = 'Đã lưu vào ' + p; },
      abort: () => nat.saveAbort?.(h),
    };
    return sink;
  }
  if (window.showSaveFilePicker && size > 200 << 20) {
    try {
      const fh = await window.showSaveFilePicker({ suggestedName: name });
      const w = await fh.createWritable();
      return { where: 'Đã lưu ' + fh.name, write: d => w.write(d), close: () => w.close(), abort: () => w.abort?.() };
    } catch (e) {
      if (e?.name === 'AbortError') return false;
    }
  }
  return null;
}

function b64(u8) {
  let s = '';
  for (let i = 0; i < u8.length; i += 0x8000) s += String.fromCharCode.apply(null, u8.subarray(i, i + 0x8000));
  return btoa(s);
}

function saveBlob(blob, name) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  document.body.appendChild(a);
  a.click();
  setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 60000);
}

// Lưu một khối dữ liệu đã có sẵn (vd hình nhận từ clipboard của máy tính) thành file trên thiết bị.
export async function saveBlobAs(blob, name) {
  const sink = await pickSink(name, blob.size);
  if (sink === false) return '';
  if (!sink) { saveBlob(blob, name); return 'Đã tải về'; }
  const buf = await blob.arrayBuffer();
  for (let i = 0; i < buf.byteLength; i += 512 << 10) await sink.write(buf.slice(i, i + (512 << 10)));
  await sink.close();
  return sink.where;
}

// Lấy danh sách file (kể cả trong thư mục) từ một lần thả. Phải gọi ngay trong sự kiện drop.
export function dropEntries(dt) {
  const roots = [...(dt.items || [])].filter(i => i.kind === 'file').map(i => i.webkitGetAsEntry?.()).filter(Boolean);
  const plain = [...(dt.files || [])];
  return (async () => {
    if (!roots.length) return plain.map(f => ({ file: f, rel: f.name }));
    const out = [];
    const walk = async (en, prefix) => {
      if (en.isFile) {
        const f = await new Promise((res, rej) => en.file(res, rej)).catch(() => null);
        if (f) out.push({ file: f, rel: prefix + f.name });
      } else if (en.isDirectory) {
        const rd = en.createReader();
        let batch;
        do {
          batch = await new Promise((res, rej) => rd.readEntries(res, rej)).catch(() => []);
          for (const c of batch) await walk(c, prefix + en.name + '/');
        } while (batch.length);
      }
    };
    for (const r of roots) await walk(r, '');
    return out;
  })();
}

export const filesOf = list => [...list].map(f => ({ file: f, rel: f.webkitRelativePath || f.name }));

// ---------- Bảng tiến độ ----------
export function bindPanel(xfer, el) {
  let hideT = 0;
  const render = () => {
    const items = xfer.items.slice(-6);
    if (!items.length) { el.classList.add('hidden'); return; }
    el.classList.remove('hidden');
    el.innerHTML = items.map((it, i) => {
      const pct = it.total > 0 ? Math.min(100, it.done / it.total * 100) : (it.state === 'ok' ? 100 : 0);
      const status = it.state === 'run' ? (it.total > 0 ? `${Math.floor(pct)}% · ${fmtSize(it.done)} / ${fmtSize(it.total)}` : fmtSize(it.done))
        : it.state === 'ok' ? (it.msg || 'Xong') : it.state === 'cancel' ? 'Đã huỷ' : 'Lỗi: ' + (it.msg || '');
      return `<div class="xf-item ${it.state}">
        <div class="xf-row"><span class="xf-dir">${it.up ? '⬆' : '⬇'}</span><span class="xf-name" title="${esc(it.name)}">${esc(it.name)}</span>
        ${it.state === 'run' ? `<button class="xf-x" data-i="${xfer.items.length - items.length + i}" title="Huỷ">✕</button>` : ''}</div>
        <div class="xf-bar"><i style="width:${pct}%"></i></div><div class="xf-st">${esc(status)}${it.errors ? ` · ${it.errors} file lỗi` : ''}</div></div>`;
    }).join('');
    clearTimeout(hideT);
    if (!xfer.active()) hideT = setTimeout(() => { if (!xfer.active()) xfer.clearDone(); }, 6000);
  };
  el.onclick = e => { const b = e.target.closest('[data-i]'); if (b) xfer.items[+b.dataset.i]?.cancel?.(); };
  xfer.addEventListener('change', () => { if (!render.q) { render.q = true; requestAnimationFrame(() => { render.q = false; render(); }); } });
  render();
}

const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

// Clipboard file của chính máy này. Chỉ có khi trang được mở từ TailDesk đang chạy trên máy này (cửa sổ "Kết nối tới máy
// khác" trên Windows): trình duyệt không cho trang web đặt file vào clipboard, nên trang nhờ TailDesk tại chỗ làm việc đó.
export const localClip = {
  ok: false,
  async probe() {
    if (!/^(127\.0\.0\.1|localhost|\[::1\])$/.test(location.hostname)) return false;
    try { const r = await fetch('/api/admin/clip/caps'); this.ok = r.ok && !!(await r.json()).files; } catch {}
    return this.ok;
  },
  async post(path, body) {
    const r = await fetch('/api/admin/clip/' + path, { method: 'POST', body });
    if (!r.ok) throw new Error((await r.text()).trim() || 'Lỗi ' + r.status);
    return r.json();
  },
  async begin() { return (await this.post('begin')).b; },
  sink(b, name) {
    let buf = [], n = 0, created = false;
    const flush = async force => {
      if (!n && !(force && !created)) return; // file rỗng vẫn phải được tạo
      const body = new Blob(buf); buf = []; n = 0; created = true;
      await this.post(`chunk?b=${b}&name=${encodeURIComponent(name)}`, body);
    };
    return { where: 'Đã nhận', write: async d => { buf.push(d); n += d.byteLength; if (n >= 2 << 20) await flush(); }, close: () => flush(true), abort() {} };
  },
  commit(b, unzip) { return this.post('commit?b=' + b, JSON.stringify({ unzip })); },
  abort(b) { return this.post('abort?b=' + b).catch(() => {}); },
};
