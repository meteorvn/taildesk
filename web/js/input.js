// Điều khiển: chuột, bàn phím, cảm ứng (Touchpad / Màn hình cảm ứng), bút stylus, con trỏ đồng bộ.

const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
const now = () => performance.now();
// Máy dùng màn hình mực điện tử (Onyx Boox, Kindle, Bigme, Meebook, Supernote…): đổi hình chậm, không hiện được nét mờ.
export const einkDevice = () => {
  try { if (matchMedia('(update: slow)').matches) return true; } catch {}
  return /\b(ONYX|BOOX|Nova ?\d|NoteAir|Note ?Air|MaxLumi|Poke ?\d|Leaf ?\d|Palma|TabUltra|Tab ?Ultra|GoColor|Kindle|Bigme|Meebook|Likebook|Supernote|reMarkable|InkPad|PocketBook|Hisense A\d)/i.test(navigator.userAgent);
};

// Hình con trỏ Windows chuẩn (vẽ lại bằng SVG) cho các con trỏ hệ thống.
const svgCursor = (body, hx, hy, w = 24, h = 24) => ({
  png: 'data:image/svg+xml;utf8,' + encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}">${body}</svg>`), hx, hy, w, h,
});
const ARROW = '<path d="M2 1v17l4.2-4.1 2.9 6.6 2.6-1.1-2.9-6.5H15z" fill="#fff" stroke="#000" stroke-width="1.2" stroke-linejoin="round"/>';
export const BUILTIN = {
  default: svgCursor(ARROW, 2, 1),
  text: svgCursor('<path d="M8 3h3m3 0h-3m0 0v18m-3 0h3m3 0h-3" stroke="#fff" stroke-width="3.5" fill="none"/><path d="M8 3h3m3 0h-3m0 0v18m-3 0h3m3 0h-3" stroke="#000" stroke-width="1.4" fill="none"/>', 11, 12),
  pointer: svgCursor('<path d="M8 2.5c1 0 1.8.8 1.8 1.8v6.3l1-.2c.9 0 1.6.6 1.7 1.4.5-.5 1.2-.6 1.9-.4.6.3 1 .8 1.1 1.4.6-.3 1.3-.3 1.9.1.6.4.9 1 .9 1.7v3.6c0 2.6-2.1 4.7-4.7 4.7h-2.2c-1.6 0-3-.8-3.9-2.1L3.6 14c-.5-.8-.3-1.8.5-2.3.7-.4 1.6-.3 2.1.3l.9 1V4.3c0-1 .8-1.8 1.8-1.8z" fill="#fff" stroke="#000" stroke-width="1.2"/>', 8, 2),
  crosshair: svgCursor('<path d="M12 2v20M2 12h20" stroke="#fff" stroke-width="3"/><path d="M12 2v20M2 12h20" stroke="#000" stroke-width="1.2"/>', 12, 12),
  move: svgCursor('<path d="M12 2l3 3h-2v6h6V9l3 3-3 3v-2h-6v6h2l-3 3-3-3h2v-6H5v2l-3-3 3-3v2h6V5H9z" fill="#fff" stroke="#000"/>', 12, 12),
  'ew-resize': svgCursor('<path d="M2 12l5-5v3h10V7l5 5-5 5v-3H7v3z" fill="#fff" stroke="#000"/>', 12, 12),
  'ns-resize': svgCursor('<path d="M12 2l5 5h-3v10h3l-5 5-5-5h3V7H7z" fill="#fff" stroke="#000"/>', 12, 12),
  'nwse-resize': svgCursor('<path d="M4 4h7l-2.5 2.5 9 9L20 13v7h-7l2.5-2.5-9-9L4 11z" fill="#fff" stroke="#000"/>', 12, 12),
  'nesw-resize': svgCursor('<path d="M20 4v7l-2.5-2.5-9 9L11 20H4v-7l2.5 2.5 9-9L13 4z" fill="#fff" stroke="#000"/>', 12, 12),
  wait: svgCursor('<circle cx="12" cy="12" r="8" fill="none" stroke="#000" stroke-width="4"/><circle cx="12" cy="12" r="8" fill="none" stroke="#4f8cff" stroke-width="2.4" stroke-dasharray="30 20"/>', 12, 12),
  'not-allowed': svgCursor('<circle cx="12" cy="12" r="8" fill="#fff" stroke="#c00" stroke-width="3"/><path d="M6.5 6.5l11 11" stroke="#c00" stroke-width="3"/>', 12, 12),
  help: svgCursor(ARROW + '<text x="15" y="22" font-size="11" font-weight="bold" fill="#fff" stroke="#000" stroke-width=".6">?</text>', 2, 1),
};
BUILTIN.progress = BUILTIN.wait;

export class InputController {
  constructor({ stage, viewport, video, cursorEl, hint, settings, send, onToggleToolbar }) {
    Object.assign(this, { stage, viewport, video, cursorEl, hint, settings, send, onToggleToolbar });
    this.mode = settings.touchMode || 'touchpad'; // touchpad | touch
    this.mon = { w: 1920, h: 1080 };
    this.zoom = 1; this.tx = 0; this.ty = 0;
    this.host = { x: 0.5, y: 0.5, visible: true, id: '' };
    this.pred = { x: 0.5, y: 0.5, t: 0 }; // vị trí con trỏ dự đoán (touchpad)
    this.shapes = {};
    this.touches = new Map();
    this.lastPen = 0;
    this.locked = false;
    this.pendingMove = null;
    this.pendingRel = [0, 0];
    this._lastFlush = 0;
    // Chrome/Edge trên trang bảo mật có sự kiện pointerrawupdate (chuyển động chuột tức thì, không gom theo
    // khung hình). Trang http thường thì không có. Không đoán trước: lúc nào sự kiện này thật sự tới thì mới
    // bỏ qua pointermove tương ứng.
    this.rawAt = -1e9;
    // Chạm trực tiếp: gửi nguyên thao tác của từng ngón sang máy tính (Windows nhận như màn hình cảm ứng thật).
    this.hostTouch = false;       // máy tính có hỗ trợ không (báo trong lời chào)
    this.hostTouchFailed = false; // máy tính báo không nhận được → quay về giả lập chuột
    this.fwd = new Map();         // các ngón đang được gửi thẳng: pointerId → {t, x, y, moved}
    this.wheelAcc = { x: 0, y: 0 };
    this.lastInputType = settings.isTouch ? 'touch' : 'mouse';
    this.bottomInset = 0;          // phần màn hình bị bàn phím ảo + thanh phím che
    this.caret = { active: false, x: 0.5, y: 0.5 };
    this.lastTapTime = 0;
    this.cursorImg = document.createElement('img');
    cursorEl.appendChild(this.cursorImg);
    this._h = {};
  }

  // ---------- Hình học ----------
  // Khung hiển thị thật của video (đã trừ viền đen) trong toạ độ màn hình client.
  contentRect() {
    const r = this.video.getBoundingClientRect();
    const vw = this.video.videoWidth || this.mon.w, vh = this.video.videoHeight || this.mon.h;
    const s = Math.min(r.width / vw, r.height / vh);
    const w = vw * s, h = vh * s;
    return { left: r.left + (r.width - w) / 2, top: r.top + (r.height - h) / 2, width: w, height: h };
  }
  // Khung video trong toạ độ nội bộ của #viewport (chưa phóng to).
  localRect() {
    const W = this.viewport.clientWidth, H = this.viewport.clientHeight;
    const vw = this.video.videoWidth || this.mon.w, vh = this.video.videoHeight || this.mon.h;
    const s = Math.min(W / vw, H / vh);
    return { left: (W - vw * s) / 2, top: (H - vh * s) / 2, width: vw * s, height: vh * s };
  }
  // Như toNorm nhưng không cắt ở mép khung: dùng khi đang giữ nút chuột (kéo thả) để kéo tiếp sang cửa sổ/màn hình khác.
  toNormFree(cx, cy) {
    const r = this.contentRect();
    return { x: clamp((cx - r.left) / r.width, -3, 4), y: clamp((cy - r.top) / r.height, -3, 4) };
  }
  toNorm(cx, cy) {
    const r = this.contentRect();
    return { x: clamp((cx - r.left) / r.width, 0, 1), y: clamp((cy - r.top) / r.height, 0, 1), inside: cx >= r.left && cy >= r.top && cx <= r.left + r.width && cy <= r.top + r.height };
  }

  applyView() {
    const W = this.stage.clientWidth, H = this.stage.clientHeight;
    this.zoom = clamp(this.zoom, 1, 6);
    if (this.zoom === 1) this.tx = 0;
    this.tx = clamp(this.tx, W - W * this.zoom, 0);
    // Khi bàn phím đang mở: cho phép đẩy hình lên để phần bị che lộ ra phía trên bàn phím.
    this.ty = clamp(this.ty, H - H * this.zoom - this.bottomInset, 0);
    this.viewport.style.transform = `translate(${this.tx}px, ${this.ty}px) scale(${this.zoom})`;
    this.renderCursor();
  }
  resetView() { this.zoom = 1; this.applyView(); }

  // Phóng to/thu nhỏ quanh vị trí con trỏ chuột.
  zoomBy(f) {
    const p = this.lastInputType === 'touch' && this.mode === 'touchpad' ? this.pred : this.host;
    const lr = this.localRect();
    const cx = lr.left + p.x * lr.width, cy = lr.top + p.y * lr.height; // toạ độ nội bộ
    const sx = cx * this.zoom + this.tx, sy = cy * this.zoom + this.ty;  // vị trí trên màn hình
    const z = clamp(+(this.zoom * f).toFixed(2), 1, 6);
    this.zoom = z; this.tx = sx - cx * z; this.ty = sy - cy * z;
    this.applyView();
    this.followCursor(p.x, p.y);
    this.showHint(z === 1 ? 'Kích thước gốc' : `Thu phóng ${z.toFixed(1)}×`, 700);
    return z;
  }

  // Bàn phím ảo mở/đóng: đẩy khung hình để chỗ đang gõ (hoặc con trỏ) nằm trên bàn phím.
  setBottomInset(px) {
    const was = this.bottomInset;
    this.bottomInset = Math.max(0, px | 0);
    if (this.bottomInset > 0) {
      if (was <= 0) { // bàn phím vừa mở: nhớ khung nhìn hiện tại để trả lại khi đóng
        this._viewBeforeKb = { zoom: this.zoom, tx: this.tx, ty: this.ty };
        this._kbOpenAt = now();
      }
      // Trong lúc bàn phím đang trượt lên (và ngay sau đó), đưa chỗ đang gõ vào giữa phần màn hình còn thấy;
      // sau đó chỉ trượt theo khi con trỏ nhập sắp ra khỏi vùng nhìn.
      if (now() - this._kbOpenAt < 900) this.centerTyping(); else { const p = this.typingPoint(); this.followCursor(p.x, p.y, 90); }
    } else if (was > 0 && this._viewBeforeKb) { // bàn phím đóng: về lại đúng khung nhìn trước khi mở
      Object.assign(this, this._viewBeforeKb);
      this._viewBeforeKb = null;
    }
    this.applyView();
  }
  // Đưa chỗ đang gõ vào giữa phần màn hình không bị bàn phím che.
  centerTyping() {
    const p = this.typingPoint(), lr = this.localRect();
    const W = this.stage.clientWidth, H = this.stage.clientHeight - this.bottomInset;
    const px = (lr.left + p.x * lr.width) * this.zoom + this.tx, py = (lr.top + p.y * lr.height) * this.zoom + this.ty;
    if (this.zoom > 1) this.tx += W / 2 - px;
    this.ty += H / 2 - py;
    this.applyView(); // applyView giữ khung hình trong giới hạn cho phép
  }
  // Chỗ đang gõ: con trỏ nhập (hoặc ô nhập) do máy tính báo; không rõ thì lấy vị trí con trỏ chuột.
  typingPoint() {
    if (this.caret.active && !this.caret.noPos) return this.caret;
    return this.lastInputType === 'touch' && this.mode === 'touchpad' ? this.pred : this.host;
  }
  onCaret([active, x, y, h, noPos]) {
    const nx = x / this.mon.w, ny = (y + (h || 16)) / this.mon.h;
    // Toạ độ nằm ngoài màn hình đang xem là báo sai: coi như không rõ vị trí (bám theo chuột), không bám vào mép màn hình.
    const bad = !(nx >= 0 && nx <= 1 && ny >= 0 && ny <= 1.02);
    const first = !this.caret.active || this.caret.noPos;
    this.caret = { active, noPos: !!noPos || bad, x: clamp(nx, 0, 1), y: clamp(ny, 0, 1) };
    if (active && this.bottomInset > 0) {
      // Máy tính vừa báo vị trí ô nhập ngay sau khi bàn phím mở → canh giữa theo vị trí đó; về sau chỉ trượt theo khi cần.
      if (first && !this.caret.noPos && now() - (this._kbOpenAt || 0) < 1500) this.centerTyping();
      else { const p = this.typingPoint(); this.followCursor(p.x, p.y, 90); }
    }
  }

  // Khi phóng to, tự trượt khung nhìn để con trỏ luôn nằm trong màn hình.
  followCursor(nx, ny, margin = 60) {
    if (this.zoom <= 1 && this.bottomInset <= 0) return;
    const lr = this.localRect();
    const px = (lr.left + nx * lr.width) * this.zoom + this.tx;
    const py = (lr.top + ny * lr.height) * this.zoom + this.ty;
    const W = this.stage.clientWidth, H = this.stage.clientHeight - this.bottomInset, m = margin;
    if (px < m) this.tx += m - px; else if (px > W - m) this.tx -= px - (W - m);
    if (py < m) this.ty += m - py; else if (py > H - m) this.ty -= py - (H - m);
    this.applyView();
  }

  // ---------- Con trỏ đồng bộ ----------
  setMonitor(m) { if (m) this.mon = { w: m.w, h: m.h }; }
  onShape({ id, shape }) { this.shapes[id] = shape; if (id === this.host.id) this.renderCursor(); }
  onCursor([x, y, visible, id]) {
    const nx = x / this.mon.w, ny = y / this.mon.h;
    const inside = nx >= 0 && ny >= 0 && nx <= 1 && ny <= 1;
    const changed = id !== this.host.id || visible !== this.host.visible;
    this.host = { x: nx, y: ny, visible: visible && inside, id };
    // Touchpad: đồng bộ lại vị trí dự đoán khi người dùng không chạm (host có thể tự di chuyển chuột).
    if (now() - this.pred.t > 250) { this.pred.x = clamp(nx, 0, 1); this.pred.y = clamp(ny, 0, 1); }
    if (changed) this.updateLocalCursorStyle();
    this.renderCursor();
  }
  hostCursorIsText() { return this.shapes[this.host.id]?.css === 'text'; }
  shape() {
    const s = this.shapes[this.host.id];
    if (!s) return BUILTIN.default;
    if (s.css) return BUILTIN[s.css] || BUILTIN.default;
    return s;
  }
  // Chuột thật: hiện con trỏ máy client nhưng mang hình dạng của con trỏ trên host → không có độ trễ.
  updateLocalCursorStyle() {
    const useLocal = this.lastInputType === 'mouse' && !this.locked;
    this.stage.parentElement.classList.toggle('local-cursor', false);
    if (!useLocal) { this.stage.style.cursor = 'none'; return; }
    if (!this.host.visible) { this.stage.style.cursor = 'none'; return; }
    const s = this.shapes[this.host.id];
    if (!s || s.css) this.stage.style.cursor = s?.css || 'default';
    else this.stage.style.cursor = `url("${s.png}") ${s.hx} ${s.hy}, default`;
  }
  predictRel() { return this.locked && this.rel1 && this.lastInputType === 'mouse' && this.host.visible; }
  renderCursor() {
    const overlay = (this.lastInputType !== 'mouse' || this.locked) && !this.settings.drawCursor;
    if (!overlay || !this.host.visible) { this.cursorEl.style.display = 'none'; return; }
    const useLocalPred = (this.lastInputType === 'touch' && this.mode === 'touchpad') || (this.predictRel() && now() - this.pred.t < 250);
    const p = useLocalPred ? this.pred : this.host;
    const lr = this.localRect();
    const s = this.shape();
    const k = Math.max(lr.width / this.mon.w, 0.75 / this.zoom) * (s.png?.startsWith('data:image/svg') ? 1.15 : 1);
    this.cursorEl.style.display = 'block';
    this.cursorEl.style.transform = `translate(${lr.left + p.x * lr.width}px, ${lr.top + p.y * lr.height}px)`;
    const img = this.cursorImg;
    if (img.dataset.src !== s.png) { img.src = s.png; img.dataset.src = s.png; }
    img.style.width = (s.w || 24) * k + 'px';
    img.style.height = (s.h || 24) * k + 'px';
    img.style.left = -(s.hx || 0) * k + 'px';
    img.style.top = -(s.hy || 0) * k + 'px';
  }

  showHint(t, ms = 900) {
    this.hint.textContent = t;
    this.hint.classList.remove('hidden');
    clearTimeout(this._hintT);
    this._hintT = setTimeout(() => this.hint.classList.add('hidden'), ms);
  }

  setInputType(t) {
    if (t === this.lastInputType) return;
    this.lastInputType = t;
    document.body.classList.toggle('has-mouse', t === 'mouse' || document.body.classList.contains('has-mouse'));
    this.updateLocalCursorStyle();
    this.renderCursor();
  }

  // ---------- Gửi ----------
  // Vị trí chuột được gửi NGAY (không chờ tới khung hình kế tiếp), tối đa 250 lần/giây.
  moveAbs(x, y) { this.pendingMove = [x, y]; this.schedule(); }
  moveRel(dx, dy) {
    if (this.edgeEscape(dx, dy)) return;
    // Chuột đang khoá và con trỏ máy tính đang hiện: máy tính di con trỏ đúng 1:1 theo độ dời này (không tăng tốc), nên vẽ
    // trước con trỏ tại chỗ ngay lập tức thay vì chờ vị trí từ máy tính gửi về (trễ cả một vòng mạng).
    if (this.predictRel()) {
      if (now() - this.pred.t > 250) { this.pred.x = clamp(this.host.x, 0, 1); this.pred.y = clamp(this.host.y, 0, 1); } // bắt đầu từ vị trí thật
      this.pred.x = clamp(this.pred.x + dx / this.mon.w, 0, 1); this.pred.y = clamp(this.pred.y + dy / this.mon.h, 0, 1);
      this.pred.t = now();
      this.renderCursor();
    }
    this.pendingRel[0] += dx; this.pendingRel[1] += dy; this.schedule();
  }
  // Đang khoá chuột mà con trỏ máy tính đã ở sát mép và vẫn bị đẩy ra ngoài một đoạn → thả chuột để sang cửa sổ/màn hình khác.
  edgeEscape(dx, dy) {
    if (!this.locked || this.settings.edgeRelease === false || !this.host.visible) { this.edgeAcc = [0, 0]; return false; }
    const e = this.edgeAcc ||= [0, 0], p = this.host, m = 0.004;
    e[0] = (p.x <= m && dx < 0) || (p.x >= 1 - m && dx > 0) ? e[0] + Math.abs(dx) : 0;
    e[1] = (p.y <= m && dy < 0) || (p.y >= 1 - m && dy > 0) ? e[1] + Math.abs(dy) : 0;
    if (e[0] < 140 && e[1] < 140) return false;
    this.edgeAcc = [0, 0];
    this.unlockPointer();
    this.showHint('Con trỏ đã rời khung – di chuyển sang màn hình khác', 1600);
    return true;
  }
  schedule() {
    const wait = 4 - (now() - this._lastFlush);
    if (wait <= 0) this.flush();
    else if (!this._ft) this._ft = setTimeout(() => this.flush(), wait);
  }
  // Lệnh di chuột đi trên kênh nhanh (không gửi lại gói mất) nếu máy tính hỗ trợ. reliable = true: đi kênh chắc chắn
  // (dùng ngay trước khi bấm nút, để vị trí bấm không bao giờ sai).
  flush(reliable) {
    clearTimeout(this._ft); this._ft = 0;
    const fast = !reliable && this.sendFast;
    const tx = fast || this.send;
    const m = this.pendingMove, r = this.pendingRel;
    if (m) {
      this.moveSeq = (this.moveSeq || 0) + 1;
      tx(['m', +m[0].toFixed(5), +m[1].toFixed(5), this.moveSeq]);
      this.pendingMove = null; this._lastFlush = now();
      this._lastAbs = fast ? m : null; // còn "chưa chắc tới nơi" nếu vừa đi kênh nhanh
      // Chuột dừng lại: gửi lại vị trí cuối trên kênh chắc chắn, phòng khi gói cuối trên kênh nhanh bị mất.
      clearTimeout(this._settleT);
      if (fast) this._settleT = setTimeout(() => this.settle(), 60);
    } else if (reliable) this.settle();
    const dx = Math.trunc(r[0]), dy = Math.trunc(r[1]);
    if (dx || dy) { r[0] -= dx; r[1] -= dy; tx(['r', dx, dy]); this._lastFlush = now(); }
  }
  settle() {
    clearTimeout(this._settleT);
    const m = this._lastAbs;
    if (!m) return;
    this._lastAbs = null;
    this.moveSeq = (this.moveSeq || 0) + 1;
    this.send(['m', +m[0].toFixed(5), +m[1].toFixed(5), this.moveSeq]);
  }
  button(b, down) { this.flush(true); this.send(['b', b, down ? 1 : 0]); }
  click(b = 0) { this.button(b, true); setTimeout(() => this.button(b, false), 30); }

  // ---------- Gắn sự kiện ----------
  attach() {
    const st = this.stage, on = (el, ev, fn, opt) => { el.addEventListener(ev, fn, opt); (this._h[ev] ||= []).push([el, fn, opt]); };
    on(st, 'pointerdown', e => this.pointerDown(e));
    on(st, 'pointermove', e => this.pointerMove(e));
    on(st, 'pointerrawupdate', e => {
      if (e.pointerType === 'mouse') { this.rawAt = now(); if (e.buttons !== undefined && (e.buttons & 31) !== (this.held || 0) && (this.held || 0)) this.syncButtons(e.buttons); this.mouseMove(e); }
      // Bút: gửi ngay từng điểm khi phần cứng báo, không chờ gom theo khung hình màn hình (nhanh hơn tới ~1 khung hình).
      else if (e.pointerType === 'pen') { this.penRawAt = now(); this.penEvent(e, e.buttons & 1 || e.pressure > 0 ? 'move' : 'hover'); }
    });
    on(st, 'pointerup', e => this.pointerUp(e));
    on(st, 'pointercancel', e => this.pointerUp(e, true));
    on(st, 'pointerleave', e => { if (e.pointerType === 'pen') this.pen('leave', e); });
    on(st, 'wheel', e => this.wheel(e), { passive: false });
    on(st, 'contextmenu', e => e.preventDefault());
    // Chặn việc trình duyệt tự làm khi bấm nút giữa/nút phụ: dán vùng chọn (Linux, ChromeOS), cuộn tự động (Windows),
    // mở liên kết ở thẻ mới, lùi/tiến trang. Các nút này chỉ được chuyển sang máy tính.
    for (const ev of ['mousedown', 'mouseup', 'auxclick', 'click', 'dblclick'])
      on(st, ev, e => { if (e.button !== 0 || ev === 'auxclick') e.preventDefault(); if (e.button === 1) this.midAt = now(); });
    // Rời cửa sổ khi đang giữ nút (Alt+Tab, hộp thoại…) → nhả hết, không để nút kẹt ở máy tính.
    on(window, 'blur', () => this.syncButtons(0));
    on(document, 'pointerlockchange', () => {
      this.locked = document.pointerLockElement === st;
      this.updateLocalCursorStyle(); this.renderCursor();
      this.onLockChange?.(this.locked);
    });
    on(window, 'resize', () => this.applyView());
  }
  detach() {
    for (const [ev, list] of Object.entries(this._h)) for (const [el, fn, opt] of list) el.removeEventListener(ev, fn, opt);
    this._h = {};
    this.cancelDirectTouches();
    clearTimeout(this._ft);
    if (document.pointerLockElement) document.exitPointerLock();
  }

  async lockPointer() {
    if (window.TailDeskNative?.requestPointerCapture) { window.TailDeskNative.requestPointerCapture(); this.locked = true; this.renderCursor(); return; }
    try { await this.stage.requestPointerLock({ unadjustedMovement: true }); }
    catch { try { await this.stage.requestPointerLock(); } catch {} }
  }
  unlockPointer() {
    if (window.TailDeskNative?.releasePointerCapture) { window.TailDeskNative.releasePointerCapture(); this.locked = false; this.renderCursor(); }
    if (document.pointerLockElement) document.exitPointerLock();
  }
  // Được app Android gọi khi bắt chuột thật (pointer capture).
  nativeRel(dx, dy) { this.moveRel(dx, dy); }

  // ---------- Chuột ----------
  pointerDown(e) {
    e.preventDefault();
    this.stage.focus?.({ preventScroll: true });
    if (e.pointerType === 'pen') return this.penEvent(e, 'down');
    if (e.pointerType === 'touch') return this.touchDown(e);
    this.setInputType('mouse');
    try { this.stage.setPointerCapture(e.pointerId); } catch {}
    if (!this.locked) { const p = this.toNorm(e.clientX, e.clientY); this.moveAbs(p.x, p.y); }
    this.syncButtons(e.buttons);
    this.lastTapTime = now();
  }
  // Đồng bộ trạng thái các nút chuột với máy tính theo e.buttons (bit: 1 trái, 2 phải, 4 giữa, 8 lùi, 16 tiến).
  // Trình duyệt chỉ báo pointerdown cho nút ĐẦU TIÊN được bấm và pointerup khi nút CUỐI CÙNG được nhả; bấm/nhả thêm nút khác
  // trong lúc đang giữ một nút (vd đang giữ nút giữa để Pan rồi chạm nút trái/phải) chỉ tới dưới dạng pointermove. Nếu chỉ
  // dựa vào pointerdown/up thì máy tính nhận sai nút: nút giữa bị kẹt, hoặc nhận "nhả nút phải" dù chưa hề bấm.
  syncButtons(mask) {
    mask &= 31;
    const prev = this.held || 0;
    if (mask === prev) return;
    if ((mask ^ prev) & 4) this.midAt = now();
    const map = [0, 2, 1, 3, 4]; // vị trí bit → mã nút gửi sang máy tính
    for (let i = 0; i < 5; i++) if ((prev ^ mask) & (1 << i) && !(mask & (1 << i))) this.button(map[i], false); // nhả trước
    for (let i = 0; i < 5; i++) if ((prev ^ mask) & (1 << i) && (mask & (1 << i))) this.button(map[i], true);
    this.held = mask;
  }
  pointerMove(e) {
    if (e.pointerType === 'pen') {
      if (now() - (this.penRawAt || 0) < 250) return; // đã gửi ở pointerrawupdate
      return this.penEvent(e, e.buttons & 1 || e.pressure > 0 ? 'move' : 'hover');
    }
    if (e.pointerType === 'touch') return this.touchMove(e);
    this.setInputType('mouse');
    this.syncButtons(e.buttons); // bấm/nhả thêm nút trong lúc đang giữ nút khác
    if (now() - this.rawAt < 250) return; // vừa xử lý ở pointerrawupdate
    if (this.locked) {
      let dx = 0, dy = 0;
      for (const c of e.getCoalescedEvents?.() || [e]) { dx += c.movementX; dy += c.movementY; }
      this.moveRel(dx, dy);
      return;
    }
    this.mouseMove(e);
  }
  mouseMove(e) {
    if (this.locked) { this.moveRel(e.movementX, e.movementY); return; }
    const drag = (e.buttons & 7) && this.settings.dragOut !== false; // đang kéo: cho vượt khung (host đưa sang màn hình bên cạnh)
    const p = drag ? this.toNormFree(e.clientX, e.clientY) : this.toNorm(e.clientX, e.clientY);
    this.moveAbs(p.x, p.y);
  }
  pointerUp(e, cancel) {
    if (e.pointerType === 'pen') return this.penEvent(e, cancel ? 'leave' : 'up');
    if (e.pointerType === 'touch') return this.touchUp(e, cancel);
    this.syncButtons(cancel ? 0 : e.buttons);
  }
  wheel(e) {
    e.preventDefault();
    const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 120 : 1.2;
    this.wheelAcc.x += e.deltaX * k; this.wheelAcc.y += e.deltaY * k;
    const ix = Math.trunc(this.wheelAcc.x), iy = Math.trunc(this.wheelAcc.y);
    if (ix || iy) { this.wheelAcc.x -= ix; this.wheelAcc.y -= iy; this.flush(true); this.send(['w', ix, iy]); }
  }

  // ---------- Bút stylus ----------
  penEvent(e, phase) {
    e.preventDefault?.();
    this.lastPen = now();
    this.setInputType('pen');
    if (this.settings.penMode === 'mouse') {
      const p = this.toNorm(e.clientX, e.clientY);
      this.moveAbs(p.x, p.y);
      if (phase === 'down') this.button(0, true);
      if (phase === 'down' || (phase === 'move' && (e.buttons & 1))) this.trailPoint(e.clientX, e.clientY, e.pressure || 0.5, phase === 'down');
      if (phase === 'up' || phase === 'leave') this.button(0, false);
      return;
    }
    if (phase === 'down') { try { this.stage.setPointerCapture(e.pointerId); } catch {} }
    const eraser = e.button === 5 || (e.buttons & 32) !== 0;
    const barrel = (e.buttons & 2) !== 0;
    const co = phase === 'move' || phase === 'hover' ? e.getCoalescedEvents?.() : null;
    const evs = co?.length ? co : [e];
    for (const c of evs) {
      const p = this.toNorm(c.clientX, c.clientY);
      const pressure = phase === 'up' || phase === 'hover' ? 0 : (c.pressure || (phase === 'down' ? 0.5 : 0));
      if (phase === 'down' || phase === 'move') this.trailPoint(c.clientX, c.clientY, pressure, phase === 'down');
      this.send(['p', phase, +p.x.toFixed(5), +p.y.toFixed(5), +pressure.toFixed(3), Math.round(c.tiltX || 0), Math.round(c.tiltY || 0), eraser ? 1 : 0, barrel ? 1 : 0, Math.round(c.twist || 0)]);
    }
    this.host.x = this.toNorm(e.clientX, e.clientY).x; // cập nhật con trỏ ngay
    this.host.y = this.toNorm(e.clientX, e.clientY).y;
    this.renderCursor();
  }

  // Vệt bút tức thời: vẽ ngay nét bút tại chỗ, rồi mờ dần đúng lúc nét thật từ máy tính về tới.
  // Hình từ máy tính luôn về chậm vài chục mili giây; vệt này lấp khoảng trống đó để tay không phải "chờ mực".
  // Kiểu e-ink: nét đậm, không mờ dần, vẽ ngay từng đoạn (không chờ khung hình, không vẽ lại cả lớp), giữ tới khi nét thật
  // kịp về rồi xoá một lần. Màn hình mực điện tử đổi hình mất 100–300 ms và không hiện được các mức mờ, nên kiểu mờ dần
  // (nét nhạt, tắt sau ≤ 350 ms) trên đó gần như không thấy gì.
  get einkTrail() {
    const st = this.settings.penTrailStyle || 'auto';
    return st === 'eink' || (st === 'auto' && (this._eink ??= einkDevice()));
  }
  trailPoint(cx, cy, pressure, start) {
    if (this.settings.penTrail === false) return;
    if (!this.trail) {
      const cv = document.createElement('canvas');
      cv.style.cssText = 'position:absolute;inset:0;width:100%;height:100%;pointer-events:none;z-index:4';
      this.stage.appendChild(cv);
      // desynchronized: trình duyệt được vẽ lớp này ra màn hình sớm nhất có thể (bớt một khung hình chờ) nếu máy hỗ trợ.
      this.trail = { cv, ctx: cv.getContext('2d', { desynchronized: true }), pts: [], raf: 0, timer: 0 };
    }
    const tr = this.trail, r = this.stage.getBoundingClientRect();
    const pt = { x: cx - r.left, y: cy - r.top, w: 1 + pressure * 3.5, t: now(), start };
    if (!this.einkTrail) {
      tr.pts.push(pt);
      if (!tr.raf) tr.raf = requestAnimationFrame(() => this.drawTrail());
      return;
    }
    this.fitTrail();
    pt.w = 1.6 + pressure * 2.6;
    const prev = tr.pts[tr.pts.length - 1];
    tr.pts.push(pt);
    this.inkSeg(start ? null : prev, pt);
    if (!tr.timer) tr.timer = setInterval(() => this.sweepTrail(), 200);
  }
  fitTrail() {
    const { cv, ctx } = this.trail, dpr = window.devicePixelRatio || 1;
    const w = Math.round(cv.clientWidth * dpr), h = Math.round(cv.clientHeight * dpr);
    if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h; this.trail.dirty = true; }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  }
  inkSeg(a, b) {
    const ctx = this.trail.ctx;
    ctx.globalAlpha = 1; ctx.lineCap = 'round'; ctx.lineJoin = 'round';
    ctx.strokeStyle = ctx.fillStyle = this.settings.penTrailColor || '#000000';
    if (!a) { ctx.beginPath(); ctx.arc(b.x, b.y, b.w / 2, 0, 6.2832); ctx.fill(); return; }
    ctx.lineWidth = b.w;
    ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(b.x, b.y); ctx.stroke();
  }
  // Thời gian giữ vệt kiểu e-ink: độ trễ của hình + thời gian màn hình e-ink đổi hình, hoặc số người dùng chọn.
  trailHold() {
    const h = +this.settings.penTrailHold;
    return h > 0 ? h : Math.min(3000, Math.max(700, (this.getLatency?.() || 120) + 600));
  }
  // Xoá các đoạn đã đủ lâu. Chỉ xoá khi bút đã nhấc hoặc đã có khá nhiều đoạn cũ: mỗi lần xoá phải vẽ lại cả lớp, và trên
  // e-ink càng ít lần đổi hình càng đỡ nháy.
  sweepTrail() {
    const tr = this.trail; if (!tr) return;
    const t = now(), hold = this.trailHold();
    let n = 0;
    while (n < tr.pts.length && t - tr.pts[n].t > hold) n++;
    const idle = tr.pts.length && t - tr.pts[tr.pts.length - 1].t > 150; // bút đang nghỉ/đã nhấc
    if (!n || (!idle && n < 24)) return;
    const keep = tr.pts.slice(n);
    if (keep.length) keep[0] = { ...keep[0], start: true };
    tr.pts = keep;
    this.fitTrail();
    tr.ctx.clearRect(0, 0, tr.cv.clientWidth, tr.cv.clientHeight);
    for (let i = 0; i < keep.length; i++) this.inkSeg(keep[i].start ? null : keep[i - 1], keep[i]);
    if (!keep.length) { clearInterval(tr.timer); tr.timer = 0; }
  }
  drawTrail() {
    const tr = this.trail; if (!tr) return;
    tr.raf = 0;
    const { cv, ctx } = tr, dpr = window.devicePixelRatio || 1;
    const w = Math.round(cv.clientWidth * dpr), h = Math.round(cv.clientHeight * dpr);
    if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h; }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, cv.clientWidth, cv.clientHeight);
    // Thời gian giữ vệt ≈ độ trễ hiện tại của hình (đo được) + một chút dư.
    const life = Math.min(350, Math.max(90, (this.getLatency?.() || 80) + 40));
    const t = now();
    while (tr.pts.length && t - tr.pts[0].t > life) tr.pts.shift();
    ctx.lineCap = 'round';
    for (let i = 1; i < tr.pts.length; i++) {
      const a = tr.pts[i - 1], b = tr.pts[i];
      if (b.start) continue;
      ctx.globalAlpha = Math.max(0, 1 - (t - b.t) / life) * 0.75;
      ctx.strokeStyle = '#8fb4ff';
      ctx.lineWidth = b.w;
      ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(b.x, b.y); ctx.stroke();
    }
    if (tr.pts.length) tr.raf = requestAnimationFrame(() => this.drawTrail());
  }

  // ---------- Cảm ứng ----------
  // Chạm trực tiếp bật khi: kiểu "Màn hình cảm ứng" + tắt "Zoom: máy này" + máy tính hỗ trợ.
  get directTouch() {
    return this.mode === 'touch' && this.settings.localZoom === false && this.hostTouch && !this.hostTouchFailed;
  }
  fwdTouch(phase, e) {
    const r = this.contentRect();
    const p = this.toNorm(e.clientX, e.clientY);
    let f = this.fwd.get(e.pointerId);
    if (phase === 'd') {
      try { this.stage.setPointerCapture(e.pointerId); } catch {}
      f = { t: now(), x: e.clientX, y: e.clientY, moved: false };
      this.fwd.set(e.pointerId, f);
    } else if (f && Math.hypot(e.clientX - f.x, e.clientY - f.y) > 9) f.moved = true;
    this.send(['tc', phase, e.pointerId, +p.x.toFixed(5), +p.y.toFixed(5), +(e.pressure || 0).toFixed(3),
      +((e.width || 0) / r.width).toFixed(4), +((e.height || 0) / r.height).toFixed(4)]);
    if (phase === 'u' || phase === 'c') {
      this.fwd.delete(e.pointerId);
      // Chạm nhanh một ngón: ghi nhận để tự hiện bàn phím khi chạm vào ô nhập chữ
      if (phase === 'u' && f && !f.moved && now() - f.t < 300 && this.fwd.size === 0) { this.lastTapTime = now(); this.onTap?.(); }
    }
  }
  // Nhấc mọi ngón đang gửi thẳng (khi đổi chế độ hoặc ngắt kết nối giữa chừng).
  cancelDirectTouches() {
    for (const id of this.fwd.keys()) this.send(['tc', 'c', id, 0, 0, 0, 0, 0]);
    this.fwd.clear();
  }

  touchDown(e) {
    if (now() - this.lastPen < 400) return; // chống chạm nhầm bằng lòng bàn tay khi đang dùng bút
    this.setInputType('touch');
    if (this.directTouch) return this.fwdTouch('d', e);
    try { this.stage.setPointerCapture(e.pointerId); } catch {}
    const t = { id: e.pointerId, x0: e.clientX, y0: e.clientY, x: e.clientX, y: e.clientY, t0: now(), lx: e.clientX, ly: e.clientY, lt: now(), moved: false };
    this.touches.set(e.pointerId, t);
    const n = this.touches.size;
    if (n === 1) {
      this.g = { kind: 'one', start: now(), maxN: 1, dragging: false };
      if (this.mode === 'touch') {
        this.longT = setTimeout(() => {
          if (!t.moved && this.touches.size === 1) {
            const p = this.toNorm(t.x, t.y);
            this.moveAbs(p.x, p.y); this.click(2); navigator.vibrate?.(15); this.showHint('Chuột phải');
            this.g.done = true;
          }
        }, 550);
      } else if (this.lastTap && now() - this.lastTap.t < 300 && Math.hypot(e.clientX - this.lastTap.x, e.clientY - this.lastTap.y) < 40) {
        // chạm đúp rồi giữ = kéo thả (touchpad)
        this.g.dragging = true; this.button(0, true); this.showHint('Kéo thả');
        clearTimeout(this.tapT);
        this.lastTap.cancelled = true;
      } else {
        // Touchpad: giữ yên một ngón 0,55 giây = chuột phải tại vị trí con trỏ (như giữ lâu trên điện thoại)
        this.longT = setTimeout(() => {
          if (!t.moved && this.touches.size === 1 && this.g && !this.g.dragging) {
            this.click(2); navigator.vibrate?.(15); this.showHint('Chuột phải');
            this.g.done = true;
          }
        }, 550);
      }
    } else {
      clearTimeout(this.longT);
      if (this.g) this.g.maxN = Math.max(this.g.maxN, n);
      if (n === 2) {
        if (this.g?.touchDragging) { this.button(0, false); this.g.touchDragging = false; }
        const [a, b] = [...this.touches.values()];
        this.g2 = { d0: Math.hypot(a.x - b.x, a.y - b.y), m0: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }, z0: this.zoom, tx0: this.tx, ty0: this.ty, kind: null, last: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } };
      }
    }
  }

  touchMove(e) {
    if (this.fwd.has(e.pointerId)) return this.fwdTouch('m', e);
    const t = this.touches.get(e.pointerId);
    if (!t) return;
    const evs = e.getCoalescedEvents?.() || [e];
    const last = evs[evs.length - 1];
    const dx = last.clientX - t.x, dy = last.clientY - t.y;
    t.x = last.clientX; t.y = last.clientY;
    if (Math.hypot(t.x - t.x0, t.y - t.y0) > 9) t.moved = true;
    const n = this.touches.size;

    if (n === 1 && this.g && !this.g.done && this.g.maxN === 1) {
      if (this.mode === 'touchpad') {
        if (!t.moved && !this.g.dragging) return;
        clearTimeout(this.longT);
        const dt = Math.max(now() - t.lt, 1);
        const speed = Math.hypot(dx, dy) / dt; // px/ms
        const accel = 1 + Math.min(speed, 2.5) * 0.7;
        const r = this.contentRect();
        const sens = this.settings.touchpadSpeed || 1.4;
        // r đã gồm mức phóng to → khi phóng to, con trỏ đi chậm lại tương ứng (cùng quãng đường trên màn hình điện thoại).
        this.pred.x = clamp(this.pred.x + dx * sens * accel / r.width, 0, 1);
        this.pred.y = clamp(this.pred.y + dy * sens * accel / r.height, 0, 1);
        this.pred.t = now();
        t.lt = now();
        this.moveAbs(this.pred.x, this.pred.y);
        this.followCursor(this.pred.x, this.pred.y);
        this.renderCursor();
      } else {
        if (!t.moved) return;
        clearTimeout(this.longT);
        const p = this.toNorm(t.x, t.y);
        if (!this.g.touchDragging) {
          const p0 = this.toNorm(t.x0, t.y0);
          this.moveAbs(p0.x, p0.y); this.flush();
          this.button(0, true); this.g.touchDragging = true;
        }
        this.moveAbs(p.x, p.y);
      }
      return;
    }

    if (n === 2 && this.g2) {
      const [a, b] = [...this.touches.values()];
      const d = Math.hypot(a.x - b.x, a.y - b.y);
      const m = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
      const g = this.g2;
      // "Zoom tại máy này" bật: chụm = phóng to khung nhìn, kéo hai ngón = dời khung nhìn (khi đang phóng to).
      // Tắt: chụm và kéo hai ngón được gửi sang máy tính (Ctrl + lăn chuột, cuộn), khung nhìn giữ nguyên.
      const local = this.settings.localZoom !== false;
      const zoomKind = local ? 'pinch' : 'hostzoom';
      if (!g.kind) {
        if (Math.abs(d - g.d0) > g.d0 * 0.12 + 8) g.kind = zoomKind;
        else if (Math.hypot(m.x - g.m0.x, m.y - g.m0.y) > 12) g.kind = local && this.zoom > 1.01 ? 'pan' : 'scroll';
        else return;
        g.dz = d;
        if (this.g) this.g.done = true;
      }
      if (g.kind !== zoomKind && Math.abs(d - g.d0) > g.d0 * 0.3 + 14) {
        // Ngón tay vừa cuộn vừa chụm: chuyển sang thu phóng
        Object.assign(g, { kind: zoomKind, d0: d, dz: d, m0: m, z0: this.zoom, tx0: this.tx, ty0: this.ty });
      }
      const sr = this.stage.getBoundingClientRect();
      if (g.kind === 'pinch') {
        const z = clamp(g.z0 * d / g.d0, 1, 6);
        const cx = (g.m0.x - sr.left - g.tx0) / g.z0, cy = (g.m0.y - sr.top - g.ty0) / g.z0;
        this.zoom = z; this.tx = m.x - sr.left - cx * z; this.ty = m.y - sr.top - cy * z;
        this.applyView();
        this.showHint(`Thu phóng ${z.toFixed(1)}×`, 600);
      } else if (g.kind === 'hostzoom') {
        // Mỗi 12% thay đổi khoảng cách hai ngón = một nấc Ctrl + lăn chuột trên máy tính
        const steps = Math.trunc(Math.log(d / g.dz) / Math.log(1.12));
        if (steps) {
          g.dz *= Math.pow(1.12, steps);
          this.flush();
          this.send(['k', 'ControlLeft', 1]); this.send(['w', 0, -120 * steps]); this.send(['k', 'ControlLeft', 0]);
          this.showHint(steps > 0 ? 'Phóng to trên máy tính' : 'Thu nhỏ trên máy tính', 600);
        }
      } else if (g.kind === 'pan') {
        this.tx += m.x - g.last.x; this.ty += m.y - g.last.y; this.applyView();
      } else {
        // Cuộn kiểu điện thoại: kéo hai ngón lên = nội dung đi lên.
        const k = this.settings.scrollSpeed || 3;
        this.wheelAcc.y += -(m.y - g.last.y) * k; this.wheelAcc.x += -(m.x - g.last.x) * k;
        const ix = Math.trunc(this.wheelAcc.x), iy = Math.trunc(this.wheelAcc.y);
        if (ix || iy) { this.wheelAcc.x -= ix; this.wheelAcc.y -= iy; this.send(['w', ix, iy]); }
      }
      g.last = m;
    }
  }

  touchUp(e, cancel) {
    if (this.fwd.has(e.pointerId)) return this.fwdTouch(cancel ? 'c' : 'u', e);
    const t = this.touches.get(e.pointerId);
    if (!t) return;
    this.touches.delete(e.pointerId);
    clearTimeout(this.longT);
    const g = this.g;
    if (this.touches.size > 0) return;
    // tất cả ngón đã nhấc
    this.g2 = null;
    if (!g || cancel) { if (g?.dragging || g?.touchDragging) this.button(0, false); this.g = null; return; }
    const dur = now() - g.start;
    if (g.dragging) {
      this.button(0, false);
      if (!t.moved && dur < 250) this.click(0); // chạm đúp nhanh = nhấp đúp
    }
    else if (g.touchDragging) { this.button(0, false); }
    else if (!g.done && !t.moved && dur < 300) {
      if (g.maxN === 2) { // chạm hai ngón = chuột phải
        if (this.mode === 'touch') { const p = this.toNorm(t.x0, t.y0); this.moveAbs(p.x, p.y); }
        this.click(2); this.showHint('Chuột phải');
      } else if (g.maxN === 3) { this.onToggleToolbar?.(); }
      else if (g.maxN === 1) {
        this.lastTapTime = now(); this.onTap?.();
        if (this.mode === 'touch') { const p = this.toNorm(t.x, t.y); this.moveAbs(p.x, p.y); this.host.x = p.x; this.host.y = p.y; this.click(0); }
        else {
          // Touchpad: chạm = nhấp trái (chờ 200ms để phân biệt với chạm-đúp-giữ để kéo)
          this.lastTap = { t: now(), x: t.x, y: t.y };
          clearTimeout(this.tapT);
          this.tapT = setTimeout(() => this.click(0), 200);
        }
      }
    }
    this.g = null;
    this.renderCursor();
  }

  setMode(m) {
    this.cancelDirectTouches();
    this.mode = m;
    this.showHint(m === 'touchpad' ? 'Touchpad: kéo 1 ngón để di chuột, chạm để nhấp' : 'Cảm ứng: chạm đúng chỗ để nhấp, giữ để chuột phải', 1800);
    this.renderCursor();
  }
}

// ---------- Bàn phím ----------
export class KeyboardController {
  constructor({ ime, keybar, row1, rowF, send, shortcuts }) {
    Object.assign(this, { ime, keybar, row1, rowF, send, shortcuts });
    this.sticky = new Set();
    this.prev = '';
    this.down = new Set();
    this.buildBar();
    this.refreshBar();
  }

  attach(target) {
    this.target = target;
    this.kd = e => this.keydown(e);
    this.ku = e => this.keyup(e);
    window.addEventListener('keydown', this.kd, true);
    window.addEventListener('keyup', this.ku, true);
    this.inp = e => this.onInput(e);
    this.ime.addEventListener('input', this.inp);
    this.blur = () => this.releaseAll();
    window.addEventListener('blur', this.blur);
  }
  detach() {
    window.removeEventListener('keydown', this.kd, true);
    window.removeEventListener('keyup', this.ku, true);
    window.removeEventListener('blur', this.blur);
    this.ime.removeEventListener('input', this.inp);
  }
  releaseAll() { for (const c of this.down) this.send(['k', c, 0]); this.down.clear(); }

  isSheetOpen() { return !document.getElementById('sheet').classList.contains('hidden'); }

  keydown(e) {
    if (this.isSheetOpen()) return;
    if (e.ctrlKey && e.altKey && e.shiftKey && this.shortcuts[e.code]) { e.preventDefault(); this.shortcuts[e.code](); return; }
    // Ctrl+V: không chặn, để trình duyệt tạo sự kiện "dán" kèm nội dung clipboard của thiết bị (file hoặc chữ).
    // Ứng dụng xử lý sự kiện đó rồi mới gửi phím V sang máy tính (xem onPasteKey trong app.js).
    if ((e.code === 'KeyC' || e.code === 'KeyX') && e.ctrlKey && !e.altKey && !e.metaKey) this.onCopyKey?.(); // sắp chép trên máy tính
    if (e.code === 'KeyV' && e.ctrlKey && !e.altKey && !e.shiftKey && !e.metaKey && !e.repeat && this.onPasteKey?.()) return;
    // Bàn phím ảo Android gửi keyCode 229/'Unidentified' → để ô nhập xử lý (hỗ trợ gõ tiếng Việt).
    if (e.isComposing || e.keyCode === 229 || !e.code || e.key === 'Unidentified') return;
    e.preventDefault();
    e.stopPropagation();
    if (e.isTrusted && !this.physical) { this.physical = true; this.onPhysical?.(); } // phím có mã vật lý → đang có bàn phím thật
    if (e.repeat && this.down.has(e.code)) { this.send(['k', e.code, 1]); return; }
    this.down.add(e.code);
    this.send(['k', e.code, 1]);
  }
  keyup(e) {
    if (this.isSheetOpen()) return;
    if (!e.code || e.keyCode === 229) return;
    e.preventDefault();
    if (this.down.delete(e.code) || true) this.send(['k', e.code, 0]);
  }

  // So sánh nội dung ô nhập trước/sau để gửi đúng chữ đã gõ (kể cả bộ gõ Telex/VNI).
  onInput() {
    const cur = this.ime.value;
    let i = 0;
    while (i < this.prev.length && i < cur.length && this.prev[i] === cur[i]) i++;
    const del = this.prev.length - i;
    const add = cur.slice(i);
    for (let k = 0; k < del; k++) this.tap('Backspace');
    if (add) {
      const parts = add.split('\n');
      parts.forEach((p, idx) => { if (p) this.typeText(p); if (idx < parts.length - 1) this.tap('Enter'); });
    }
    this.prev = cur;
    if (cur.length > 64 && !this.composing) { this.ime.value = ''; this.prev = ''; }
  }
  typeText(s) {
    if (this.sticky.size) { // có phím bổ trợ đang giữ (Ctrl/Alt…) → gửi như phím thật
      for (const ch of s) { const code = charToCode(ch); if (code) this.tap(code); }
      return;
    }
    if (this.hostIme?.()) return this.typeKeys(s);
    this.send(['t', s]);
  }
  // Chế độ "bộ gõ của máy tính": mỗi chữ được gửi thành đúng phím trên bàn phím (kèm Shift nếu cần), như gõ
  // bàn phím thật cắm vào máy. Unikey/EVKey… trên máy tính sẽ tự ghép dấu. Chữ không có phím tương ứng
  // (ví dụ chữ đã có dấu do bộ gõ của thiết bị tạo ra) được gửi nguyên dạng chữ.
  typeKeys(s) {
    let text = '';
    const flush = () => { if (text) { this.send(['t', text]); text = ''; } };
    for (const ch of s) {
      const k = charToKey(ch);
      if (!k) { text += ch; continue; }
      flush();
      if (k[1]) this.send(['k', 'ShiftLeft', 1]);
      this.send(['k', k[0], 1]); this.send(['k', k[0], 0]);
      if (k[1]) this.send(['k', 'ShiftLeft', 0]);
    }
    flush();
  }
  tap(code) {
    for (const m of this.sticky) this.send(['k', m, 1]);
    this.send(['k', code, 1]); this.send(['k', code, 0]);
    for (const m of this.sticky) this.send(['k', m, 0]);
    if (this.sticky.size) { this.sticky.clear(); this.refreshBar(); }
  }
  combo(codes) {
    for (const c of codes) this.send(['k', c, 1]);
    for (const c of [...codes].reverse()) this.send(['k', c, 0]);
  }

  isOpen() { return !this.keybar.classList.contains('hidden'); }
  showSoft(auto = false) {
    if (this.isOpen()) return;
    this.autoShown = auto;
    this.keybar.classList.remove('hidden');
    this.refreshBar();
    this.ime.value = ''; this.prev = '';
    this.ime.focus({ preventScroll: true });
    window.TailDeskNative?.showKeyboard?.();
    this.onVisibility?.(true);
  }
  hideSoft() {
    if (!this.isOpen()) return;
    this.autoShown = false;
    this.keybar.classList.add('hidden');
    this.rowF.classList.add('hidden');
    this.ime.blur();
    window.TailDeskNative?.hideKeyboard?.();
    this.onVisibility?.(false);
  }
  toggleSoft() { this.isOpen() ? this.hideSoft() : this.showSoft(); }

  buildBar() {
    const mk = (row, label, fn, cls = '') => {
      const b = document.createElement('button');
      b.className = 'kb-key ' + cls; b.textContent = label;
      b.addEventListener('pointerdown', e => { e.preventDefault(); fn(b); this.ime.focus({ preventScroll: true }); });
      row.appendChild(b); return b;
    };
    this.modBtns = {};
    const mod = (label, code) => { this.modBtns[code] = mk(this.row1, label, () => { this.sticky.has(code) ? this.sticky.delete(code) : this.sticky.add(code); this.refreshBar(); }); };
    // Đổi nhanh: chữ do bộ gõ của thiết bị tạo ra, hay gửi từng phím để bộ gõ của máy tính xử lý.
    this.imeBtn = mk(this.row1, '', () => { this.onToggleIme?.(); this.refreshBar(); }, 'wide');
    mk(this.row1, 'Esc', () => this.tap('Escape'));
    mk(this.row1, 'Tab', () => this.tap('Tab'));
    mod('Ctrl', 'ControlLeft'); mod('Alt', 'AltLeft'); mod('Shift', 'ShiftLeft'); mod('⊞ Win', 'MetaLeft');
    mk(this.row1, '←', () => this.tap('ArrowLeft')); mk(this.row1, '↑', () => this.tap('ArrowUp'));
    mk(this.row1, '↓', () => this.tap('ArrowDown')); mk(this.row1, '→', () => this.tap('ArrowRight'));
    mk(this.row1, 'Del', () => this.tap('Delete')); mk(this.row1, 'Home', () => this.tap('Home')); mk(this.row1, 'End', () => this.tap('End'));
    mk(this.row1, 'PgUp', () => this.tap('PageUp')); mk(this.row1, 'PgDn', () => this.tap('PageDown'));
    mk(this.row1, 'Alt+Tab', () => this.combo(['AltLeft', 'Tab']), 'wide');
    mk(this.row1, 'Task Mgr', () => this.combo(['ControlLeft', 'ShiftLeft', 'Escape']), 'wide');
    mk(this.row1, 'Win+D', () => this.combo(['MetaLeft', 'KeyD']), 'wide');
    mk(this.row1, 'PrtSc', () => this.tap('PrintScreen'));
    mk(this.row1, 'F1–F12', () => { this.rowF.classList.toggle('hidden'); this.onVisibility?.(true); }, 'wide');
    mk(this.row1, '⌄ Ẩn', () => this.hideSoft(), 'wide');
    for (let i = 1; i <= 12; i++) mk(this.rowF, 'F' + i, () => this.tap('F' + i));
  }
  refreshBar() {
    for (const [code, b] of Object.entries(this.modBtns)) b.classList.toggle('on', this.sticky.has(code));
    if (this.imeBtn) { const h = !!this.hostIme?.(); this.imeBtn.textContent = h ? 'Bộ gõ: máy tính' : 'Bộ gõ: thiết bị'; this.imeBtn.classList.toggle('on', h); }
  }
}

// Chữ → [mã phím, có giữ Shift không] theo bàn phím US.
const SHIFTED = { '!': 'Digit1', '@': 'Digit2', '#': 'Digit3', '$': 'Digit4', '%': 'Digit5', '^': 'Digit6', '&': 'Digit7', '*': 'Digit8', '(': 'Digit9', ')': 'Digit0',
  '_': 'Minus', '+': 'Equal', '{': 'BracketLeft', '}': 'BracketRight', ':': 'Semicolon', '"': 'Quote', '<': 'Comma', '>': 'Period', '?': 'Slash', '|': 'Backslash', '~': 'Backquote' };
function charToKey(ch) {
  if (ch >= 'A' && ch <= 'Z') return ['Key' + ch, true];
  if (SHIFTED[ch]) return [SHIFTED[ch], true];
  if (ch.toLowerCase() !== ch) return null;
  const code = charToCode(ch);
  return code ? [code, false] : null;
}

function charToCode(ch) {
  const c = ch.toLowerCase();
  if (c >= 'a' && c <= 'z') return 'Key' + c.toUpperCase();
  if (c >= '0' && c <= '9') return 'Digit' + c;
  return { ' ': 'Space', '-': 'Minus', '=': 'Equal', '[': 'BracketLeft', ']': 'BracketRight', ';': 'Semicolon', "'": 'Quote', ',': 'Comma', '.': 'Period', '/': 'Slash', '\\': 'Backslash', '`': 'Backquote' }[c];
}
