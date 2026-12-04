// Phiên WebRTC: nhận hình/tiếng từ host, gửi thao tác điều khiển qua DataChannel.
import { call } from './api.js';

const STUN = ['stun:stun.cloudflare.com:3478', 'stun:stun.l.google.com:19302'];
const MIME = { h264: 'video/H264', h265: 'video/H265', av1: 'video/AV1', vp9: 'video/VP9', vp8: 'video/VP8' };
// Codec đã đo thấy giải mã chậm trên thiết bị này (vd bộ giải mã phần cứng giữ lại vài khung) → xếp xuống cuối khi Tự động.
// Codec mà thiết bị này giải mã chậm: { codec: số ms mỗi khung đo được } (9999 = không chạy được). Bản cũ lưu dạng danh sách.
export const slowMs = () => {
  try {
    const v = JSON.parse(localStorage.getItem('td.slowDec') || '{}');
    return Array.isArray(v) ? Object.fromEntries(v.map(k => [k, 999])) : (v || {});
  } catch { return {}; }
};
export const slowCodecs = () => Object.keys(slowMs());
export const markSlowCodec = (k, ms = 999) => { const s = slowMs(); s[k] = Math.round(ms); try { localStorage.setItem('td.slowDec', JSON.stringify(s)); } catch {} };
// Các codec thiết bị nhận được ở dạng 4:4:4 qua WebRTC (AV1/VP9 profile 1) – Chrome giải mã bằng phần mềm.
export const chroma444 = () => {
  const c = window.RTCRtpReceiver?.getCapabilities?.('video')?.codecs || [];
  const out = [];
  if (c.some(x => /av1/i.test(x.mimeType) && /(^|;)\s*profile=1/.test(x.sdpFmtpLine || ''))) out.push('av1');
  if (c.some(x => /vp9/i.test(x.mimeType) && /profile-id=1/.test(x.sdpFmtpLine || ''))) out.push('vp9');
  return out;
};
export const clearSlowCodecs = () => { try { localStorage.removeItem('td.slowDec'); } catch {} };

// Liệt kê codec trình duyệt giải mã được, ưu tiên codec có giải mã phần cứng (tiết kiệm pin, trễ thấp).
export async function decodableCodecs(pref = 'auto') {
  if (pref === 'av1s') pref = 'av1'; // AV1 mã hoá bằng CPU: cùng codec, chỉ khác bộ mã hoá ở máy tính
  const caps = (window.RTCRtpReceiver?.getCapabilities?.('video')?.codecs || []).map(c => c.mimeType.toLowerCase());
  const has = k => caps.includes(MIME[k].toLowerCase());
  const hw = {};
  for (const k of ['h265', 'av1', 'h264', 'vp9', 'vp8']) {
    if (!has(k)) continue;
    hw[k] = false;
    try {
      const r = await navigator.mediaCapabilities.decodingInfo({ type: 'webrtc', video: { contentType: MIME[k], width: 1920, height: 1080, bitrate: 20e6, framerate: 60 } });
      hw[k] = !!(r.supported && r.powerEfficient);
    } catch {}
  }
  const avail = Object.keys(hw);
  let order;
  if (pref !== 'auto' && avail.includes(pref)) order = [pref, ...avail.filter(k => k !== pref)];
  else {
    // Tự động: codec giải mã phần cứng trước (trừ VP9/VP8 – chế độ kiểu Chrome Remote Desktop chỉ dùng khi cần), rồi H.264…
    order = [...avail.filter(k => hw[k] && !['av1', 'vp9', 'vp8'].includes(k)), ...avail.filter(k => hw[k] && k === 'av1'), 'h264', 'h265', 'av1', 'vp9', 'vp8'];
    // Codec đã đo là giải mã chậm trên thiết bị này xếp sau cùng, chậm ít đứng trước.
    const slow = slowMs();
    order = [...new Set(order)];
    order = [...order.filter(k => !(k in slow)), ...order.filter(k => k in slow).sort((a, b) => slow[a] - slow[b])];
  }
  return { list: [...new Set(order)].filter(k => avail.includes(k)), hw };
}

export class Session extends EventTarget {
  constructor(host, settings) {
    super();
    this.host = host;
    this.settings = settings;
    this.pc = null;
    this.dc = null;
    this.closed = false;
    this.stats = {};
    this._prev = null;
  }

  emit(type, detail) { this.dispatchEvent(new CustomEvent(type, { detail })); }

  async start(videoEl, audioEl) {
    // direct: thử truyền thẳng qua Internet (khi Tailscale phải đi vòng) → cần máy chủ STUN để biết địa chỉ công khai của thiết bị.
    const direct = !!this.settings.direct;
    const pc = this.pc = new RTCPeerConnection({ iceServers: direct ? [{ urls: STUN }] : [], bundlePolicy: 'max-bundle' });
    const vt = pc.addTransceiver('video', { direction: 'recvonly' });
    if (this.settings.audio) pc.addTransceiver('audio', { direction: 'recvonly' });
    // Đường gửi camera và micro được mở sẵn (chưa gửi gì). Khi bật chỉ cần gắn nguồn vào,
    // không phải thương lượng lại với máy tính giữa phiên.
    const vp8 = () => { const c = RTCRtpSender.getCapabilities('video').codecs; return [...c.filter(x => /vp8/i.test(x.mimeType)), ...c.filter(x => /rtx/i.test(x.mimeType))]; };
    try {
      const ct = pc.addTransceiver('video', { direction: 'sendonly' });
      try { ct.setCodecPreferences(vp8()); } catch {}
      this.camSender = ct.sender;
      this.micSender = pc.addTransceiver('audio', { direction: 'sendonly' }).sender;
    } catch {}
    // Kênh điều khiển: có thứ tự, đáng tin cậy (phím/nút không bao giờ bị mất).
    const dc = this.dc = pc.createDataChannel('input', { ordered: true });
    // Máy tính bản cũ (trước 1.2.5) gửi tin dạng nhị phân → phải giải mã thành chữ trước khi đọc.
    dc.binaryType = 'arraybuffer';
    const utf8 = new TextDecoder();
    dc.onmessage = e => {
      if (this.closed) return;
      let k, v;
      try { [k, v] = JSON.parse(typeof e.data === 'string' ? e.data : utf8.decode(e.data)); } catch { return; }
      if (k === 'answer' && this._answerWait) { this._answerWait(v); this._answerWait = null; return; }
      this.emit(k, v);
    };
    dc.onopen = () => { this.emit('open'); this.send(['hi']); };
    // Kênh nhanh cho lệnh di chuột: không thứ tự, không gửi lại → không bao giờ đứng chờ một gói bị mất.
    try { this.fast = pc.createDataChannel('fast', { ordered: false, maxRetransmits: 0 }); } catch {}
    // Kênh truyền file: có thứ tự, không mất gói, tách riêng để file lớn không làm chậm phím/chuột.
    try {
      const fdc = this.filedc = pc.createDataChannel('file', { ordered: true });
      fdc.binaryType = 'arraybuffer';
      fdc.bufferedAmountLowThreshold = 1 << 20;
      fdc.onmessage = e => {
        if (typeof e.data === 'string') { try { this.emit('filemsg', JSON.parse(e.data)); } catch {} }
        else this.onFileChunk?.(e.data);
      };
    } catch {}

    pc.ontrack = e => {
      this.receivers = [...(this.receivers || []), e.receiver];
      this.applySmooth(this.settings.buffer);
      // Hình và tiếng phát ở hai phần tử riêng (máy tính cũng gửi chúng thành hai luồng riêng):
      // trình duyệt không giữ hình lại để chờ khớp với tiếng, nên hình luôn hiển thị ngay.
      if (e.track.kind === 'video') {
        videoEl.muted = true;
        videoEl.srcObject = new MediaStream([e.track]);
        videoEl.play().catch(() => {});
      } else if (audioEl) {
        audioEl.srcObject = new MediaStream([e.track]);
        // Trình duyệt chặn tự phát tiếng: chờ người dùng chạm vào màn hình.
        audioEl.play().catch(() => this.emit('needunmute'));
      }
    };
    pc.onconnectionstatechange = () => {
      const s = pc.connectionState;
      this.emit('state', s);
      if (s === 'failed' || s === 'closed') this.close(s === 'failed' ? 'Mất kết nối mạng tới máy host' : '');
    };

    // Ưu tiên codec theo lựa chọn.
    const { list } = await decodableCodecs(this.settings.codec);
    if (!list.length) throw new Error('Trình duyệt này không giải mã được H.264/H.265/AV1/VP9 qua WebRTC.');
    try {
      const all = RTCRtpReceiver.getCapabilities('video').codecs;
      const want = list.map(k => MIME[k].toLowerCase());
      const sorted = [...all.filter(c => want.includes(c.mimeType.toLowerCase())).sort((a, b) => want.indexOf(a.mimeType.toLowerCase()) - want.indexOf(b.mimeType.toLowerCase())),
        ...all.filter(c => /vp8/i.test(c.mimeType)), // để máy tính chấp nhận VP8 cho đường camera
        ...all.filter(c => /rtx|red|ulpfec/i.test(c.mimeType))];
      vt.setCodecPreferences(sorted);
    } catch {}

    const offer = await pc.createOffer();
    // Opus stereo cho âm thanh.
    offer.sdp = stereo(offer.sdp);
    await pc.setLocalDescription(offer);
    await waitIce(pc, direct ? 3000 : 1200);

    const s = this.settings;
    const res = await call(this.host, '/api/session', {
      method: 'POST', timeout: 25000,
      body: { offer: pc.localDescription, settings: {
        codecs: list, fps: s.fps, kbps: s.kbps, monitor: s.monitor ?? -1, mode: s.mode,
        maxW: s.maxW || 0, maxH: s.maxH || 0, audio: !!s.audio, audioOut: s.audioOut, colorAccurate: !!s.colorAccurate, soft: s.codec === 'av1s', c444: chroma444(), drawCursor: !!s.drawCursor, smooth: !!s.smooth, zeroDelay: !s.buffer,
        display: s.display || 'clone', clientW: s.clientW || 0, clientH: s.clientH || 0, tab: s.tab || '', abr: s.abr !== false, direct } },
    });
    this.codec = res.codec;
    const ans = { type: res.answer.type, sdp: stereo(res.answer.sdp) };
    await pc.setRemoteDescription(ans);
    this._statsTimer = setInterval(() => this.pollStats(), 1000);
    return res;
  }

  // Bộ đệm hiển thị: bật = giữ ~80 ms để hình đều khi Wi‑Fi chập chờn; tắt = hiển thị ngay (trễ thấp nhất).
  applySmooth(on) {
    this.settings.buffer = on;
    for (const r of this.receivers || []) {
      try { r.jitterBufferTarget = on ? 80 : 0; } catch {}
      try { r.playoutDelayHint = on ? 0.08 : 0; } catch {}
    }
  }

  // ---------- Camera / micro của thiết bị này → camera ảo / micro ảo trên máy tính ----------
  async renegotiate() {
    const offer = await this.pc.createOffer();
    offer.sdp = stereo(offer.sdp);
    await this.pc.setLocalDescription(offer);
    await waitIce(this.pc, 800);
    const sdp = await new Promise((res, rej) => {
      this._answerWait = res;
      setTimeout(() => { if (this._answerWait === res) { this._answerWait = null; rej(new Error('Máy tính không phản hồi')); } }, 8000);
      this.send(['offer', this.pc.localDescription.sdp]);
    });
    await this.pc.setRemoteDescription({ type: 'answer', sdp: stereo(sdp) });
  }

  // Mức chất lượng camera gửi sang máy tính. Hình nhỏ hơn → điện thoại mã hoá nhanh hơn, ít trễ hơn.
  static CAM = {
    // Mọi mức đều 30 hình/giây (camera ảo trên máy tính chạy 30 hình/giây: gửi 20–24 hình/giây sẽ bị lặp khung, nhìn giật).
    low: { w: 640, h: 360, fps: 30, kbps: 700 },
    mid: { w: 960, h: 540, fps: 30, kbps: 1400 },
    high: { w: 1280, h: 720, fps: 30, kbps: 2500 },
  };

  async setCamera(on, facing = 'user', quality = 'mid') {
    if (!on) { this.camTrack?.stop(); this.camTrack = null; await this.camSender?.replaceTrack(null); return; }
    if (!navigator.mediaDevices?.getUserMedia) throw new Error('Trình duyệt chỉ cho dùng camera khi trang chạy HTTPS hoặc trong ứng dụng TailDesk.');
    const q = Session.CAM[quality] || Session.CAM.mid;
    const st = await navigator.mediaDevices.getUserMedia({ video: { facingMode: facing, width: { ideal: q.w }, height: { ideal: q.h }, frameRate: { ideal: q.fps, max: 30 } } });
    const track = st.getVideoTracks()[0];
    track.contentHint = 'motion';
    if (!this.camSender) throw new Error('Phiên này chưa mở đường gửi camera. Hãy ngắt và kết nối lại.');
    await this.camSender.replaceTrack(track);
    this.camTrack?.stop();
    this.camTrack = track;
    try {
      const p = this.camSender.getParameters();
      if (!p.encodings?.length) p.encodings = [{}];
      p.encodings[0].maxBitrate = q.kbps * 1000;
      p.encodings[0].maxFramerate = q.fps;
      p.degradationPreference = 'maintain-framerate'; // mạng yếu thì giảm độ nét, không giảm độ mượt
      await this.camSender.setParameters(p);
    } catch {}
  }

  async setMic(on) {
    if (!on) { this.micTrack?.stop(); this.micTrack = null; await this.micSender?.replaceTrack(null); return; }
    if (!navigator.mediaDevices?.getUserMedia) throw new Error('Trình duyệt chỉ cho dùng micro khi trang chạy HTTPS hoặc trong ứng dụng TailDesk.');
    const st = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
    const track = st.getAudioTracks()[0];
    if (!this.micSender) throw new Error('Phiên này chưa mở đường gửi micro. Hãy ngắt và kết nối lại.');
    await this.micSender.replaceTrack(track);
    this.micTrack?.stop();
    this.micTrack = track;
  }

  // Gửi trên kênh nhanh (lệnh di chuột). Kênh chưa mở thì đi kênh thường.
  sendFast(arr) {
    if (this.fast && this.fast.readyState === 'open') { this.fast.send(JSON.stringify(arr)); this.sent = (this.sent || 0) + 1; }
    else this.send(arr);
  }
  send(arr) {
    if (this.dc && this.dc.readyState === 'open') { this.dc.send(JSON.stringify(arr)); this.sent = (this.sent || 0) + 1; }
  }

  async pollStats() {
    if (!this.pc) return;
    const rep = await this.pc.getStats().catch(() => null);
    if (!rep) return;
    let v, pair, codec;
    rep.forEach(r => {
      if (r.type === 'inbound-rtp' && r.kind === 'video') v = r;
      if (r.type === 'candidate-pair' && r.state === 'succeeded' && (r.nominated || r.selected)) pair = r;
    });
    if (v?.codecId) codec = rep.get(v.codecId);
    if (!v) return;
    const now = performance.now();
    const p = this._prev;
    const st = { codec: codec?.mimeType?.split('/')[1] || this.codec, w: v.frameWidth, h: v.frameHeight };
    if (p) {
      const dt = (now - p.t) / 1000;
      st.fps = (v.framesDecoded - p.framesDecoded) / dt;
      st.kbps = (v.bytesReceived - p.bytesReceived) * 8 / 1000 / dt;
      const lost = v.packetsLost - p.packetsLost, recv = v.packetsReceived - p.packetsReceived;
      st.loss = recv + lost > 0 ? (lost / (recv + lost)) * 100 : 0;
      const dEm = v.jitterBufferEmittedCount - p.jitterBufferEmittedCount;
      st.jitterMs = dEm > 0 ? ((v.jitterBufferDelay - p.jitterBufferDelay) / dEm) * 1000 : 0;
      const dDec = v.framesDecoded - p.framesDecoded;
      st.decodeMs = dDec > 0 ? ((v.totalDecodeTime - p.totalDecodeTime) / dDec) * 1000 : 0;
      st.dropped = (v.framesDropped || 0) - (p.framesDropped || 0);
    }
    st.rttMs = pair?.currentRoundTripTime != null ? pair.currentRoundTripTime * 1000 : null;
    st.decoder = v.decoderImplementation || '';
    st.hw = v.powerEfficientDecoder;
    if (pair) {
      const lc = rep.get(pair.localCandidateId), rc = rep.get(pair.remoteCandidateId);
      st.path = rc?.address || rc?.ip || '';
      st.net = /^100\.|^fd7a:115c:a1e0/i.test(st.path) ? 'Tailscale' : 'LAN';
      st.proto = lc?.protocol;
    }
    st.latencyMs = (st.rttMs ?? 0) / 2 + (st.jitterMs || 0) + (st.decodeMs || 0) + 1000 / Math.max(st.fps || 60, 1);
    this._prev = { t: now, framesDecoded: v.framesDecoded, bytesReceived: v.bytesReceived, packetsLost: v.packetsLost, packetsReceived: v.packetsReceived,
      jitterBufferDelay: v.jitterBufferDelay, jitterBufferEmittedCount: v.jitterBufferEmittedCount, totalDecodeTime: v.totalDecodeTime, framesDropped: v.framesDropped };
    this.stats = st;
    // Báo chất lượng đường truyền cho máy tính để nó tự chỉnh bitrate (máy tính từ bản 1.4.0).
    if (this.hostAbr && p && this.settings.abr !== false) this.send(['net', { loss: +(st.loss || 0).toFixed(2), rtt: Math.round(st.rttMs || 0), kbps: Math.round(st.kbps || 0), fps: Math.round(st.fps || 0) }]);
    this.emit('clientstats', st);
  }

  close(reason = '') {
    if (this.closed) return;
    // Báo máy tính ngắt ngay (gỡ màn hình ảo, tay cầm ảo…) thay vì để máy tính tự phát hiện sau nhiều giây.
    try { this.send(['release']); this.send(['bye']); } catch {}
    this.closed = true;
    clearInterval(this._statsTimer);
    this.camTrack?.stop(); this.micTrack?.stop();
    const pc = this.pc, dc = this.dc;
    setTimeout(() => { try { dc?.close(); } catch {} try { pc?.close(); } catch {} }, 150); // để lời báo kịp tới nơi
    this.emit('closed', reason);
  }
}

// Bật âm thanh stereo cho Opus.
function stereo(sdp) {
  return sdp.replace(/a=fmtp:(\d+) (.*useinbandfec=1.*)/g, (m, pt, p) => p.includes('stereo=1') ? m : `a=fmtp:${pt} ${p};stereo=1;sprop-stereo=1`);
}

function waitIce(pc, ms) {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise(res => {
    const t = setTimeout(res, ms);
    pc.addEventListener('icegatheringstatechange', () => { if (pc.iceGatheringState === 'complete') { clearTimeout(t); res(); } });
  });
}
