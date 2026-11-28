// Tay cầm chơi game nối với thiết bị client → tay cầm Xbox 360 ảo trên máy tính.

// Nút theo "standard gamepad mapping" của trình duyệt → mã nút XUSB (Xbox 360)
const MAP = [
  [0, 0x1000], [1, 0x2000], [2, 0x4000], [3, 0x8000], // A B X Y
  [4, 0x0100], [5, 0x0200],                           // LB RB
  [8, 0x0020], [9, 0x0010],                           // Back Start
  [10, 0x0040], [11, 0x0080],                         // bấm cần trái/phải
  [12, 0x0001], [13, 0x0002], [14, 0x0004], [15, 0x0008], // D-pad
  [16, 0x0400],                                       // nút Xbox/Guide
];
const axis = v => Math.max(-32768, Math.min(32767, Math.round((v || 0) * 32767)));
const pressed = b => !!b && (b.pressed || b.value > 0.5);

export class GamepadBridge {
  constructor(send, onConnect) {
    this.send = send;
    this.onConnect = onConnect;
    this.last = {};
    this.timer = 0;
    this.onConn = e => { this.onConnect?.(e.gamepad, true); };
    this.onDisc = e => { delete this.last[e.gamepad.index]; this.send(['gpc', e.gamepad.index, 0]); this.onConnect?.(e.gamepad, false); };
  }

  static supported() { return typeof navigator.getGamepads === 'function'; }

  start() {
    if (!GamepadBridge.supported() || this.timer) return;
    window.addEventListener('gamepadconnected', this.onConn);
    window.addEventListener('gamepaddisconnected', this.onDisc);
    this.timer = setInterval(() => this.poll(), 8); // ~120 lần/giây
  }

  stop() {
    clearInterval(this.timer); this.timer = 0;
    window.removeEventListener('gamepadconnected', this.onConn);
    window.removeEventListener('gamepaddisconnected', this.onDisc);
    for (const i of Object.keys(this.last)) this.send(['gpc', +i, 0]);
    this.last = {};
  }

  poll() {
    let pads;
    try { pads = navigator.getGamepads(); } catch { return; }
    for (const gp of pads || []) {
      if (!gp || !gp.connected) continue;
      const b = gp.buttons;
      let mask = 0;
      for (const [i, bit] of MAP) if (pressed(b[i])) mask |= bit;
      const lt = Math.round((b[6]?.value || 0) * 255), rt = Math.round((b[7]?.value || 0) * 255);
      const a = gp.axes;
      // Trục Y của trình duyệt: lên = âm; Xbox: lên = dương
      const rep = [mask, lt, rt, axis(a[0]), axis(-(a[1] || 0)), axis(a[2]), axis(-(a[3] || 0))];
      const key = rep.join(',');
      if (this.last[gp.index] !== key) {
        this.last[gp.index] = key;
        this.send(['gp', gp.index, ...rep]);
      }
    }
  }

  // Game trên máy tính rung tay cầm → rung tay cầm thật.
  rumble([idx, large, small]) {
    const gp = navigator.getGamepads?.()[idx];
    const act = gp?.vibrationActuator;
    if (!act) return;
    if (!large && !small) { act.reset?.(); return; }
    act.playEffect?.('dual-rumble', { startDelay: 0, duration: 300, strongMagnitude: large / 255, weakMagnitude: small / 255 }).catch?.(() => {});
  }
}
