// Phiên WebRTC: nhận hình/tiếng từ host, gửi thao tác điều khiển qua DataChannel.
import { call } from './api.js';

const MIME = { h264: 'video/H264', h265: 'video/H265', av1: 'video/AV1' };

// Liệt kê codec trình duyệt giải mã được, ưu tiên codec có giải mã phần cứng (tiết kiệm pin, trễ thấp).
export async function decodableCodecs(pref = 'auto') {
  const caps = (window.RTCRtpReceiver?.getCapabilities?.('video')?.codecs || []).map(c => c.mimeType.toLowerCase());
  const has = k => caps.includes(MIME[k].toLowerCase());
  const hw = {};
  for (const k of ['h265', 'av1', 'h264']) {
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
  else order = [...avail.filter(k => hw[k] && k !== 'av1'), ...avail.filter(k => hw[k] && k === 'av1'), 'h264', 'h265', 'av1'];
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

  async start(videoEl) {
    const pc = this.pc = new RTCPeerConnection({ iceServers: [], bundlePolicy: 'max-bundle' });
    const vt = pc.addTransceiver('video', { direction: 'recvonly' });
    if (this.settings.audio) pc.addTransceiver('audio', { direction: 'recvonly' });
    // Kênh điều khiển: có thứ tự, đáng tin cậy (phím/nút không bao giờ bị mất).
    const dc = this.dc = pc.createDataChannel('input', { ordered: true });
    dc.onmessage = e => { try { const [k, v] = JSON.parse(e.data); this.emit(k, v); } catch {} };
    dc.onopen = () => this.emit('open');

    const stream = new MediaStream();
    pc.ontrack = e => {
      stream.addTrack(e.track);
      // Bỏ bộ đệm chống giật: hiển thị khung hình ngay khi giải mã xong.
      try { e.receiver.jitterBufferTarget = 0; } catch {}
      try { e.receiver.playoutDelayHint = 0; } catch {}
      videoEl.srcObject = stream;
      videoEl.play().catch(() => {
        // Trình duyệt chặn tự phát có tiếng: phát không tiếng trước, chạm vào màn hình để bật tiếng.
        videoEl.muted = true;
        videoEl.play().catch(() => {});
        if (this.settings.audio) this.emit('needunmute');
      });
    };
    pc.onconnectionstatechange = () => {
      const s = pc.connectionState;
      this.emit('state', s);
      if (s === 'failed' || s === 'closed') this.close(s === 'failed' ? 'Mất kết nối mạng tới máy host' : '');
    };

    // Ưu tiên codec theo lựa chọn.
    const { list } = await decodableCodecs(this.settings.codec);
    if (!list.length) throw new Error('Trình duyệt này không giải mã được H.264/H.265/AV1 qua WebRTC.');
    try {
      const all = RTCRtpReceiver.getCapabilities('video').codecs;
      const want = list.map(k => MIME[k].toLowerCase());
      const sorted = [...all.filter(c => want.includes(c.mimeType.toLowerCase())).sort((a, b) => want.indexOf(a.mimeType.toLowerCase()) - want.indexOf(b.mimeType.toLowerCase())),
        ...all.filter(c => /rtx|red|ulpfec/i.test(c.mimeType))];
      vt.setCodecPreferences(sorted);
    } catch {}

    const offer = await pc.createOffer();
    // Opus stereo cho âm thanh.
    offer.sdp = stereo(offer.sdp);
    await pc.setLocalDescription(offer);
    await waitIce(pc, 1200);

    const s = this.settings;
    const res = await call(this.host, '/api/session', {
      method: 'POST', timeout: 25000,
      body: { offer: pc.localDescription, settings: {
        codecs: list, fps: s.fps, kbps: s.kbps, monitor: s.monitor ?? -1, mode: s.mode,
        maxW: s.maxW || 0, maxH: s.maxH || 0, audio: !!s.audio, colorAccurate: !!s.colorAccurate, drawCursor: !!s.drawCursor } },
    });
    this.codec = res.codec;
    const ans = { type: res.answer.type, sdp: stereo(res.answer.sdp) };
    await pc.setRemoteDescription(ans);
    this._statsTimer = setInterval(() => this.pollStats(), 1000);
    return res;
  }

  send(arr) {
    if (this.dc && this.dc.readyState === 'open') this.dc.send(JSON.stringify(arr));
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
    this.emit('clientstats', st);
  }

  close(reason = '') {
    if (this.closed) return;
    this.closed = true;
    clearInterval(this._statsTimer);
    try { this.send(['release']); } catch {}
    try { this.dc?.close(); } catch {}
    try { this.pc?.close(); } catch {}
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
