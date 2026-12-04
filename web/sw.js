// Service worker: lưu giao diện để mở nhanh và cài được như ứng dụng (PWA) trên Chromebook/Android.
const CACHE = 'taildesk-v1.5.0';
const ASSETS = ['./', 'index.html', 'app.css', 'js/app.js', 'js/api.js', 'js/session.js', 'js/input.js', 'js/gamepad.js', 'js/files.js',
  'manifest.webmanifest', 'icons/icon.svg', 'icons/icon-192.png', 'icons/icon-512.png'];
self.addEventListener('install', e => { e.waitUntil(caches.open(CACHE).then(c => c.addAll(ASSETS))); self.skipWaiting(); });
self.addEventListener('activate', e => e.waitUntil(caches.keys().then(ks => Promise.all(ks.filter(k => k !== CACHE).map(k => caches.delete(k)))).then(() => self.clients.claim())));
self.addEventListener('fetch', e => {
  const u = new URL(e.request.url);
  if (e.request.method !== 'GET' || u.origin !== location.origin || /\/(api|nas|proxy)\//.test(u.pathname)) return;
  // Mạng trước (để luôn có bản mới sau khi cập nhật), mất mạng thì dùng bản đã lưu.
  e.respondWith(fetch(e.request).then(r => { const c = r.clone(); caches.open(CACHE).then(x => x.put(e.request, c)); return r; }).catch(() => caches.match(e.request)));
});
