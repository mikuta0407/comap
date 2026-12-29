// 圏外でも comap を開けるようにする Service Worker。
// 画面(HTML・JS・CSS)と地図画像だけを控える。リストの中身は app.js が端末に保存する。
const SHELL = 'comap-shell', MAPS = 'comap-maps';
const WAIT = 3000; // 電波が悪いとき、控えで開くまでに待つ時間

self.addEventListener('install', (e) => {
  self.skipWaiting();
  e.waitUntil(freshShell('/').catch(() => {}));
});
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== location.origin) return;
  if (e.request.mode === 'navigate') {
    if (url.pathname === '/') e.respondWith(openApp(e));
  } else if (url.pathname.startsWith('/static/')) {
    e.respondWith(caches.open(SHELL).then((c) => c.match(e.request)).then((r) => r || fetch(e.request)));
  } else if (url.pathname.startsWith('/maps/')) {
    if (new URL(e.request.referrer || location.href).pathname.startsWith('/archive/')) return; // 過去の回の地図は控えない
    e.respondWith(openMap(e));
  }
});

// HTML と、それが使う JS・CSS をそろえてから控えを入れ替える(新旧が混ざると動かないため)
async function freshShell(req) {
  const res = await fetch(req);
  if (!res.ok || res.redirected) return res; // 未ログインならログイン画面へ
  const html = await res.clone().text();
  const urls = [...new Set(html.match(/\/static\/[^"]+/g))];
  const c = await caches.open(SHELL);
  await Promise.all(urls.map(async (u) => {
    if (await c.match(u)) return;
    const r = await fetch(u);
    if (!r.ok) throw new Error(u);
    await c.put(u, r);
  }));
  await c.put('/', res.clone());
  const keep = new Set(['/', ...urls].map((u) => new URL(u, location).href));
  for (const k of await c.keys()) if (!keep.has(k.url)) await c.delete(k);
  return res;
}

// つながれば最新を、つながらない・遅い・サーバーのエラーなら控えを開く
async function openApp(e) {
  const saved = await (await caches.open(SHELL)).match('/');
  if (!saved) return fetch(e.request);
  const fresh = freshShell(e.request).catch(() => null);
  e.waitUntil(fresh);
  const res = await Promise.race([fresh, new Promise((r) => setTimeout(r, WAIT))]);
  return res && (res.ok || res.type === 'opaqueredirect') ? res : saved;
}

// 地図は重いので控えを先に出し、差し替えがあれば次から使う
async function openMap(e) {
  const c = await caches.open(MAPS);
  const saved = await c.match(e.request);
  const fresh = fetch(e.request.url, { cache: 'no-cache' }).then(async (res) => {
    if (res.ok && !res.redirected) await c.put(e.request.url, res.clone());
    return res;
  });
  if (!saved) return fresh;
  e.waitUntil(fresh.catch(() => {}));
  return saved;
}
