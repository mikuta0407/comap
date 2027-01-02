'use strict';

/* ================= 基本 ================= */
const $ = (s) => document.querySelector(s);
const SVGNS = 'http://www.w3.org/2000/svg';

const CATS = {
  must:   { label: '絶対',     color: '#e53935', fg: '#fff' },
  want:   { label: 'できれば', color: '#fb8c00', fg: '#fff' },
  maybe:  { label: 'もしあれば', color: '#fbc02d', fg: '#4a3b00' },
  skip:   { label: '見送り',   color: '#90a4ae', fg: '#fff' },
  errand: { label: 'お使い',   color: '#8e24aa', fg: '#fff' },
  greet:  { label: 'ご挨拶',   color: '#795548', fg: '#fff' },
  online: { label: '通販',     color: '#00897b', fg: '#fff' }, // 分ける前の「通販・DLあり」もこのキー
  dl:     { label: 'DL',       color: '#1e88e5', fg: '#fff' },
};
function catOf(c) { return CATS[c.category] || CATS.want; }
// 会場で買わないものは、リストにだけ出す
function onMap(c) { return !['online', 'dl', 'skip'].includes(c.category); }
const CAT_KEYS = Object.keys(CATS);
const CAT_ORDER = { must: 0, errand: 1, want: 2, maybe: 3, greet: 4, online: 5, dl: 6, skip: 7 };

// 過去の回(/archive/<ID>)を開いているときの、その回の ID。今の回なら空。
// 会場で使う今の回の控えと表示設定を壊さないよう、過去の回では端末に何も保存しない(購入チェックの未送信分は除く)
const ARCHIVE = (location.pathname.match(/^\/archive\/([^/]+)$/) || [])[1] || '';

let state = { me: {}, groups: [], group: null, event: {}, maps: [], areas: [], circles: [], strokes: [], blocks: [], days: [] };
let mapImages = {}; // map_id -> {img, w, h, ok}
let cur = {
  day: 1, map: '', group: 0, view: 'map',
  cats: new Set(CAT_KEYS), requester: '', hideDone: false, rot: 0,
  calib: false, posEdit: false, draw: false, drawTool: 'red', sel: null, placing: null, locked: !!ARCHIVE, allDays: false, sort: 'space',
};
const VIEW_DEFAULTS = { mapOpacity: 55, vectorOpacity: 100, labelSize: 36, picSize: 180, labelMode: 'pic', showPrio: true, showDraw: true }; // 画像と図形の濃さ(%)、ラベルの文字と画像の大きさ、ラベルに出すもの(pic / text / both)、優先度と手書きを出すか
Object.assign(cur, VIEW_DEFAULTS);
let vbByMap = {}; // map_id -> viewBox
let vb = null;

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
}
function elt(name, attrs = {}, text) {
  const el = document.createElementNS(SVGNS, name);
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
  if (text !== undefined) el.textContent = text;
  return el;
}
function pad2(n) { return String(n).padStart(2, '0'); }
// サーバーでも確かめているが、リンクにする前にもう一度見る
function safeURL(u) { return /^https?:\/\//i.test(u || '') ? u : ''; }
function spaceStr(c) { return `${c.area}${c.block}${pad2(c.num)}${c.side || ''}`; }

let toastTimer = 0;
function toast(msg, ok = false) {
  const el = $('#toast');
  el.classList.toggle('ok', ok);
  el.textContent = msg;
  // 開いているダイアログより手前に出すため、毎回最前面に出し直す
  if (el.matches(':popover-open')) el.hidePopover();
  el.showPopover();
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.hidePopover(), 5000);
}

const API_TIMEOUT = 15000;
let mutSeq = 0;       // 更新系APIの開始・終了ごとに増える(同期の応答が古くないかの判定用)
let stateETag = null;
// 見ている回とグループ。タブごとに違うものを開けるよう、毎回サーバーに伝える
// 'all' は参加している全グループ。追加するときは opts.group で1つに決める
function groupHeader(id = cur.group) { return { ...(ARCHIVE ? { 'X-Comap-Event': ARCHIVE } : {}), ...(id ? { 'X-Comap-Group': String(id) } : {}) }; }
function shownGroup(st) { return st.all ? 'all' : st.group ? st.group.id : 0; }
function groupName(id) { const g = state.groups.find((x) => x.id === id); return g ? g.name : ''; }
// 失敗時は例外を投げる。e.status は HTTPステータス、通信できなかった場合は 0
async function api(method, url, body, opts = {}) {
  const mutating = method !== 'GET';
  const fail = (msg, status) => {
    if (!opts.quiet) toast('エラー: ' + msg);
    return Object.assign(new Error(msg), { status });
  };
  if (mutating) mutSeq++;
  try {
    let res;
    try {
      res = await fetch(url, {
        method,
        headers: { 'Content-Type': body instanceof Blob ? body.type : 'application/json', ...groupHeader(opts.group) },
        body: body instanceof Blob ? body : body !== undefined ? JSON.stringify(body) : undefined,
        signal: AbortSignal.timeout(opts.timeout || API_TIMEOUT),
      });
    } catch (e) {
      throw fail('通信できませんでした。電波の良い場所でやり直してください', 0);
    }
    if (res.status === 401) { forgetSnapshot(); location.href = '/login'; throw fail('ログインし直してください', 401); }
    if (!res.ok) {
      const d = await res.json().catch(() => ({}));
      throw fail(d.error || String(res.status), res.status);
    }
    try {
      return await res.json();
    } catch (e) {
      throw fail('応答を受け取れませんでした', 0);
    }
  } finally {
    if (mutating) { mutSeq++; stateETag = null; }
  }
}

function savePrefs() {
  if (ARCHIVE) return;
  try {
    localStorage.setItem('comap_prefs', JSON.stringify({
      day: cur.day, map: cur.map, group: cur.group, view: cur.view, cats: [...cur.cats], knownCats: CAT_KEYS,
      requester: cur.requester, hideDone: cur.hideDone, allDays: cur.allDays, sort: cur.sort,
      rot: cur.rot, mapOpacity: cur.mapOpacity, vectorOpacity: cur.vectorOpacity, labelSize: cur.labelSize,
      picSize: cur.picSize, labelMode: cur.labelMode, showPrio: cur.showPrio, showDraw: cur.showDraw,
    }));
  } catch (e) {}
}
function loadPrefs() {
  try {
    const p = JSON.parse(localStorage.getItem('comap_prefs') || 'null');
    if (!p) return;
    if (p.day >= 1) cur.day = p.day;
    if (p.map) cur.map = p.map;
    if (p.group) cur.group = p.group;
    if (p.view) cur.view = p.view;
    if (Array.isArray(p.cats)) {
      // 設定を保存した後に増えた分類は、表示する側に倒す
      const known = p.knownCats || ['must', 'want', 'maybe', 'skip', 'errand'];
      cur.cats = new Set(CAT_KEYS.filter((k) => p.cats.includes(k) || !known.includes(k)));
    }
    if (!ARCHIVE) { // 買い物の途中の絞り込みは、記録を見るときには効かせない
      cur.requester = p.requester || '';
      cur.hideDone = !!p.hideDone;
    }
    cur.allDays = !!p.allDays;
    cur.sort = p.sort || 'space';
    if ([1, 2, 3].includes(p.rot)) cur.rot = p.rot;
    if (p.mapOpacity >= 10 && p.mapOpacity <= 100) cur.mapOpacity = p.mapOpacity;
    if (p.vectorOpacity >= 10 && p.vectorOpacity <= 100) cur.vectorOpacity = p.vectorOpacity;
    if (p.labelSize >= 20 && p.labelSize <= 80) cur.labelSize = p.labelSize;
    if (p.picSize >= 80 && p.picSize <= 400) cur.picSize = p.picSize;
    if (['pic', 'text', 'both'].includes(p.labelMode)) cur.labelMode = p.labelMode;
    if (typeof p.showPrio === 'boolean') cur.showPrio = p.showPrio;
    if (typeof p.showDraw === 'boolean') cur.showDraw = p.showDraw;
  } catch (e) {}
}

/* ================= 配置計算 ================= */
function mapArea(mapId) {
  const m = state.maps.find((m) => m.id === mapId);
  return m ? m.area : '';
}
function effRows(b) {
  return b.rows > 0 ? b.rows : Math.ceil((b.nto - b.nfrom + 1) / 2);
}
function blockHasNum(b, n) {
  if (n < b.nfrom || n > b.nto) return false;
  const r = effRows(b);
  return n < b.nfrom + r || n > b.nto - r;
}
function findBlockRect(c) {
  return state.blocks.find((b) =>
    mapArea(b.map_id) === c.area && b.block === c.block && blockHasNum(b, c.num));
}
// ブロックの中での机の位置。pos は開始番号の側の端から数えた段、
// end は誕生日席(2列の島の両端の段)。机の向きが90度違い、隣の列の机と横に並ぶ
function deskAt(b, num) {
  const r = effRows(b);
  const col = num < b.nfrom + r ? 0 : 1; // 0: 開始側の列、1: 終端側の列
  const pos = col === 0 ? num - b.nfrom : b.nto - num;
  return { r, col, pos, end: !oneColumn(b) && r >= 3 && (pos === 0 || pos === r - 1) };
}
// マーカーの大きさ。a / b のサークルは、机の長い辺を半分にする
function cellSize(b, dim, c) {
  const { cw, ch } = deskSize(b, dim);
  if (c.side !== 'a' && c.side !== 'b') return { cw, ch };
  if (b.orient === 'd') return { cw: cw / 2, ch: ch / 2 };
  return (b.orient === 'v') !== deskAt(b, c.num).end ? { cw, ch: ch / 2 } : { cw: cw / 2, ch };
}
// 壁のように番号が1列だけの帯。矩形の幅がそのまま机の幅になる
function oneColumn(b) { return b.nto - b.nfrom + 1 <= effRows(b); }
function deskSize(b, dim) {
  const r = effRows(b), cols = oneColumn(b) ? 1 : 2;
  if (b.orient === 'v') return { cw: b.w * dim.w / cols, ch: b.h * dim.h / r };
  if (b.orient === 'd') return { cw: b.w * dim.w / r, ch: b.h * dim.h / r };
  return { cw: b.w * dim.w / r, ch: b.h * dim.h / cols };
}
// 番号→ブロック内位置: 既定は「開始番号が右下、上へ進み、折り返して左列を下る」。
// rows指定時は矩形が番号帯の両端(右列=nfrom側, 左列=nto側)だけを持つ島として扱う。
function placementMap(c) {
  if (c.pos_x != null && c.pos_y != null && c.map_id) return c.map_id;
  const b = findBlockRect(c);
  return b ? b.map_id : null;
}
/* ---- 回転 ----
 * 保存する位置と placementOnMap() は、元の地図の向き(地図座標)。
 * 描画と操作は、時計回りに rot()×90度回した後の座標(画面座標)で行い、文字は回さない。 */
function rot() { return cur.calib ? 0 : cur.rot; } // ブロック調整は元の向きで行う
function viewDim(dim) { return rot() % 2 ? { w: dim.h, h: dim.w } : { w: dim.w, h: dim.h }; }
function turn(x, y, r) { // 原点まわりに r×90度
  return r === 1 ? { x: -y, y: x } : r === 2 ? { x: -x, y: -y } : r === 3 ? { x: y, y: -x } : { x, y };
}
function toView(p, dim, r = rot()) {
  const q = turn(p.x - dim.w / 2, p.y - dim.h / 2, r);
  const odd = r % 2;
  return { x: q.x + (odd ? dim.h : dim.w) / 2, y: q.y + (odd ? dim.w : dim.h) / 2 };
}
function toMap(p, dim, r = rot()) {
  const odd = r % 2;
  const q = turn(p.x - (odd ? dim.h : dim.w) / 2, p.y - (odd ? dim.w : dim.h) / 2, (4 - r) % 4);
  return { x: q.x + dim.w / 2, y: q.y + dim.h / 2 };
}
// 地図座標で描いたもの(画像・壁・柱)を画面座標に移す transform
function viewTransform(dim) {
  const o = toView({ x: 0, y: 0 }, dim);
  return `translate(${o.x} ${o.y}) rotate(${rot() * 90})`;
}
function placement(c) {
  const p = placementOnMap(c);
  if (!p) return null;
  const q = toView(p, mapImages[p.map]);
  return rot() % 2 ? { ...p, ...q, cw: p.ch, ch: p.cw } : { ...p, ...q };
}
function placementOnMap(c) {
  if (c.pos_x != null && c.pos_y != null && c.map_id) {
    const dim = mapImages[c.map_id];
    if (!dim || !dim.ok) return null;
    const b = findBlockRect(c);
    const cell = b ? cellSize(b, dim, c) : { cw: 34, ch: 20 };
    return { map: c.map_id, x: c.pos_x * dim.w, y: c.pos_y * dim.h, ...cell };
  }
  const b = findBlockRect(c);
  if (!b) return null;
  const dim = mapImages[b.map_id];
  if (!dim || !dim.ok) return null;
  const { r, col, end, ...at } = deskAt(b, c.num);
  let pos = at.pos;
  let across = oneColumn(b) ? 0.5 : col === 0 ? 0.75 : 0.25;
  // 01a, 01b, 02a, 02b… と番号順に続くので、a は若い番号の側、b はその反対側の半分。
  // 番号は島を一周するので、誕生日席では始まりの端と折り返しの端で向きが逆になる
  const half = c.side === 'a' ? -0.25 : c.side === 'b' ? 0.25 : 0;
  if (end) across += (pos === 0 ? half : -half) / 2;
  else pos += col === 0 ? half : -half;
  let fx, fy;
  if (b.orient === 'v') {
    fx = across;
    fy = 1 - (pos + 0.5) / r;
  } else if (b.orient === 'd') {
    // 斜め(左下→右上)の帯。col1は使わない想定
    fx = (pos + 0.5) / r;
    fy = 1 - (pos + 0.5) / r;
  } else {
    fx = 1 - (pos + 0.5) / r;
    fy = across;
  }
  if (b.flip) { fx = 1 - fx; fy = 1 - fy; }
  return { map: b.map_id, x: (b.x + fx * b.w) * dim.w, y: (b.y + fy * b.h) * dim.h, ...cellSize(b, dim, c) };
}

// 状態は、サークルに直接付けたもの(done_override)が優先。無ければ品目から決める。
// 品目が全部終わっていて、1つでも買えていれば完了、全部売り切れなら完売
function soldOut(c) {
  return c.done_override === 'soldout' || (c.done_override === 'auto' && itemsClosed(c) && !c.items.some((it) => it.purchased));
}
// もう行かなくてよいか(買い終えた、または完売)
function circleClosed(c) { return soldOut(c) || circleDone(c); }
function circleDone(c) {
  if (soldOut(c)) return false;
  if (c.done_override === 'done') return true;
  if (c.done_override === 'undone') return false;
  return itemsClosed(c);
}
function itemsClosed(c) { return c.memo_mode === 'items' && c.items.length > 0 && c.items.every((it) => it.purchased || it.soldout); }
// 買い忘れていそうな品目。完了にしたのに、品目の一部だけが未完了で残っているもの。
// どれにもチェックの無いサークルは、品目ごとのチェックを使っていないとみなして数えない
function missedItems(c) {
  if (c.memo_mode !== 'items' || !circleDone(c) || !c.items.some((it) => it.purchased || it.soldout)) return [];
  return c.items.filter((it) => !it.purchased && !it.soldout);
}
// 未完了に戻すときの値。全品目が終わっているときだけ、自動で完了や完売に戻らないよう 'undone' で固定する
function notDone(c) { return itemsClosed(c) ? 'undone' : 'auto'; }
function circleVisible(c) {
  if (!cur.cats.has(c.category)) return false;
  if (cur.hideDone && circleClosed(c)) return false;
  if (cur.requester) {
    const r = cur.requester;
    if (c.requester !== r && !c.items.some((it) => it.requester === r)) return false;
  }
  return true;
}
/* ---- ラベルの自動配置 ----
 * 手動で動かしたラベルは固定し、残りを登録順に、空いている場所へ置いていく。
 * 登録順なので、後からサークルを足しても既存のラベルはほとんど動かない。 */
let labelPos = new Map(); // circle id -> マーカー中心から見たラベル文字の基準点 [dx, dy]
let labelBB = new Map(); // circle id -> 基準点から見た文字の範囲
// 手で動かしたラベルは、マーカーから見た文字の中心の向きを地図と一緒に回す
function turnOffset(c, dx, dy, r) {
  const bb = labelBB.get(c.id);
  if (!r || !bb) return [dx, dy];
  const mx = bb.x + bb.width / 2, my = bb.y + bb.height / 2;
  const q = turn(dx + mx, dy + my, r);
  return [q.x - mx, q.y - my];
}
function labelOffset(c) {
  if (c.label_dx != null && c.label_dy != null) return turnOffset(c, c.label_dx, c.label_dy, rot());
  return labelPos.get(c.id) || [40, -40];
}
const PAD_X = 7, PAD_Y = 4; // 文字と枠の間
function overlapArea(a, b, gap = 0) {
  const w = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x) + gap;
  const h = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y) + gap;
  return w > 0 && h > 0 ? w * h : 0;
}
// 引き出し線の終点: 枠の中でマーカーに一番近い点
function leaderEnd(p, box) {
  return { x: Math.min(Math.max(p.x, box.x), box.x + box.w), y: Math.min(Math.max(p.y, box.y), box.y + box.h) };
}
function segmentsCross(a, b, c, d) {
  const side = (p, q, r) => Math.sign((q.x - p.x) * (r.y - p.y) - (q.y - p.y) * (r.x - p.x));
  return side(a, b, c) !== side(a, b, d) && side(c, d, a) !== side(c, d, b);
}
function segmentHitsBox(a, b, box) {
  const { x, y, w, h } = box;
  const inside = (p) => p.x > x && p.x < x + w && p.y > y && p.y < y + h;
  return inside(a) || inside(b) ||
    segmentsCross(a, b, { x, y }, { x: x + w, y: y + h }) || segmentsCross(a, b, { x: x + w, y }, { x, y: y + h });
}
// labels: [{c, p, bb}] (bb は基準点から見た文字の範囲)。各要素に box を付ける
function layoutLabels(labels, dim) {
  labelPos = new Map();
  const boxAt = (l, dx, dy) => ({
    x: l.p.x + dx + l.bb.x - PAD_X, y: l.p.y + dy + l.bb.y - PAD_Y,
    w: l.bb.width + PAD_X * 2, h: l.bb.height + PAD_Y * 2,
  });
  const markers = labels.map(({ p }) => ({ x: p.x - p.cw / 2, y: p.y - p.ch / 2, w: p.cw, h: p.ch }));
  const placed = [];
  const put = (l, box) => { l.box = box; l.end = leaderEnd(l.p, box); placed.push(l); };
  const isManual = (l) => l.c.label_dx != null && l.c.label_dy != null;
  for (const l of labels) if (isManual(l)) put(l, boxAt(l, ...labelOffset(l.c)));

  const fs = cur.labelSize;
  for (const l of labels.filter((x) => !isManual(x)).sort((a, b) => a.c.id - b.c.id)) {
    const w = l.bb.width + PAD_X * 2, h = l.bb.height + PAD_Y * 2;
    let best = null;
    for (const k of [0.8, 1.6, 2.6, 4, 5.5, 7.5, 10, 13, 17, 22, 28]) {
      const r = k * fs;
      if (best && best.cost <= r) break; // これより遠くを探しても良くならない
      for (let i = 0; i < 16; i++) {
        const t = (i + 0.5) * Math.PI / 8;
        const box = {
          // 地図の外に出る分は内側へ寄せる(PNGで切れないように)
          x: Math.max(0, Math.min(dim.w - w, l.p.x + Math.cos(t) * (r + w / 2) - w / 2)),
          y: Math.max(0, Math.min(dim.h - h, l.p.y + Math.sin(t) * (r + h / 2) - h / 2)), w, h,
        };
        const end = leaderEnd(l.p, box);
        let cost = r;
        for (const m of markers) if (overlapArea(box, m)) cost += 600;
        for (const o of placed) {
          const ov = overlapArea(box, o.box, 6);
          if (ov) cost += 3000 + ov;
          if (segmentHitsBox(l.p, end, o.box)) cost += 800;
          if (segmentHitsBox(o.p, o.end, box)) cost += 800;
          if (segmentsCross(l.p, end, o.p, o.end)) cost += 200;
        }
        if (!best || cost < best.cost) best = { cost, box };
      }
    }
    put(l, best.box);
    labelPos.set(l.c.id, [best.box.x + PAD_X - l.bb.x - l.p.x, best.box.y + PAD_Y - l.bb.y - l.p.y]);
  }
}

/* ================= 状態ロード ================= */
async function loadState(opts) {
  const st = await api('GET', '/api/state', undefined, opts);
  needFull = false;
  applyPending(st.circles);
  state = st;
  cur.group = shownGroup(st);
  relinkEditing();
  saveSnapshot();
}
/* ---- 圏外での起動 ----
 * 最後に受け取った内容を端末に保存し、つながらないときはそれで開く。 */
const SNAP_KEY = 'comap_snapshot';
let needFull = false; // 保存した内容で開いた後、ブロック枠なども含めて取り直す必要がある
function saveSnapshot() {
  if (ARCHIVE) return;
  try { localStorage.setItem(SNAP_KEY, JSON.stringify({ at: Date.now(), state })); } catch (e) {}
}
function forgetSnapshot() { localStorage.removeItem(SNAP_KEY); }
function readSnapshot() {
  if (ARCHIVE) return null;
  try {
    const snap = JSON.parse(localStorage.getItem(SNAP_KEY));
    return snap && snap.state.blocks && snap.state.circles ? snap : null;
  } catch (e) { return null; }
}
// 地図の画像を端末に控える(sw.js が圏外のときに使う)
async function keepMaps() {
  if (ARCHIVE || !('caches' in window) || !navigator.serviceWorker) return;
  try {
    const c = await caches.open('comap-maps');
    const urls = state.maps.map((m) => new URL(m.image, location).href);
    for (const k of await c.keys()) if (!urls.includes(k.url)) await c.delete(k);
    for (const u of urls) {
      if (await c.match(u)) continue;
      const res = await fetch(u);
      if (res.ok && !res.redirected) await c.put(u, res);
    }
  } catch (e) {} // 圏外や容量不足。次に開いたときにやり直す
}

/* ---- サークルの画像 ----
 * ファイル名は中身が変わるたびに変わるので、一度読んだものは端末の控えを使う(圏外でも出る)。
 * 読めるまでと読めなかったときは、サークル名を出す。 */
const PIC_CACHE = 'comap-images';
const pics = new Map(); // ファイル名 -> { img, src, w, h, el }
let picLoad = null, picAgain = false;
function picURL(name) { return new URL('/images/' + name, location).href; }
async function fetchPic(name) {
  const cache = 'caches' in window ? await caches.open(PIC_CACHE).catch(() => null) : null;
  let res = cache && await cache.match(picURL(name));
  if (!res) {
    res = await fetch(picURL(name), { signal: AbortSignal.timeout(60000) });
    if (!res.ok) throw new Error(String(res.status));
    if (cache && !ARCHIVE) await cache.put(picURL(name), res.clone()).catch(() => {}); // 容量不足でも表示はできる
  }
  const src = URL.createObjectURL(await res.blob());
  const img = new Image();
  img.src = src;
  try { await img.decode(); } catch (e) { URL.revokeObjectURL(src); throw e; }
  // 描き直すたびに読み込み直してちらつかないよう、要素は使い回す
  pics.set(name, { img, src, w: img.naturalWidth, h: img.naturalHeight, el: elt('image', { href: src, class: 'pic' }) });
}
// まだ読んでいない画像を読む。表示中の日を先にする
async function loadPics() {
  if (picLoad) { picAgain = true; return picLoad; }
  picLoad = (async () => {
    do {
      picAgain = false;
      const want = state.circles.filter((c) => c.image).sort((a, b) => (b.day === cur.day) - (a.day === cur.day)).map((c) => c.image);
      const queue = want.filter((n) => !pics.has(n));
      await Promise.all([0, 1, 2, 3].map(async () => {
        for (let name; (name = queue.shift());) {
          try { await fetchPic(name); picsLoaded(); } catch (e) {} // 次の同期か画面復帰でやり直す
        }
      }));
      await dropPics();
    } while (picAgain);
  })();
  try { await picLoad; } finally { picLoad = null; }
}
// 使わなくなった画像を、手元と端末の控えから消す
async function dropPics() {
  const used = new Set(state.circles.map((c) => c.image));
  for (const [name, p] of pics) if (!used.has(name)) { URL.revokeObjectURL(p.src); pics.delete(name); }
  if (ARCHIVE) return;
  try {
    const c = await caches.open(PIC_CACHE);
    for (const k of await c.keys()) if (!used.has(k.url.split('/').pop())) await c.delete(k);
  } catch (e) {}
}
let picTimer = 0;
function picsLoaded() { // 続けて届いた分は、まとめて描き直す
  if (picTimer) return;
  picTimer = setTimeout(() => {
    picTimer = 0;
    if (drag || pointers.size) { picsLoaded(); return; }
    if (cur.view === 'map') renderOverlay();
  }, 150);
}

// 地図は重いので、画面を先に出してから1枚ずつ読む(表示中の地図を優先)
const mapLoads = {};
function loadMap(id) {
  if (mapImages[id] && mapImages[id].img) return Promise.resolve();
  if (mapLoads[id]) return mapLoads[id];
  const m = state.maps.find((x) => x.id === id);
  if (!m) return Promise.resolve();
  if (mapImages[id] && !mapImages[id].ok) delete mapImages[id];
  mapLoads[id] = (async () => {
    try {
      const res = await fetch(m.image);
      if (!res.ok) throw new Error(String(res.status));
      // 手元に保持し、以後は圏外でも表示できるようにする
      const src = URL.createObjectURL(await res.blob());
      const img = new Image();
      await new Promise((ok, ng) => { img.onload = ok; img.onerror = ng; img.src = src; });
      mapImages[id] = { img, src, w: img.naturalWidth, h: img.naturalHeight, ok: true };
    } catch (e) {
      // 大きさが分かっていれば、画像が無くても図形で表示できる(showVector)
      mapImages[id] = m.size && state.blocks.some((b) => b.map_id === id) ? { img: null, src: '', w: m.size[0], h: m.size[1], ok: true } : { img: null, w: 0, h: 0, ok: false };
    }
    delete mapLoads[id];
    if (cur.view === 'map') { if (id === cur.map) renderMap(); else renderUnplaced(); }
  })();
  return mapLoads[id];
}
async function loadAllMaps() {
  await loadMap(cur.map);
  for (const m of state.maps) await loadMap(m.id);
  await keepMaps();
}

/* ================= 同期 ================= */
// 購入チェックは先に画面へ反映し、送信できるまで端末に保存しておく
const PENDING_KEY = 'comap_pending';
let pending = {}; // "item:ID" -> {purchased} / "circle:ID" -> {done_override}
try { pending = JSON.parse(localStorage.getItem(PENDING_KEY)) || {}; } catch (e) {}
let online = true, lastSync = null;

function savePending() {
  try { localStorage.setItem(PENDING_KEY, JSON.stringify(pending)); } catch (e) {}
}
function applyPending(circles) {
  for (const c of circles) {
    Object.assign(c, pending[`circle:${c.id}`]);
    for (const it of c.items) Object.assign(it, pending[`item:${it.id}`]);
  }
}
function queueChange(key, change) {
  pending[key] = change;
  savePending();
  applyPending(state.circles);
  mutSeq++; // 取得中の同期結果で画面を巻き戻さない
  stateETag = null;
  renderAll();
  sync();
}
async function flushPending() {
  let drained = true;
  for (const key of Object.keys(pending)) {
    const sent = pending[key];
    const [kind, id] = key.split(':');
    const settle = () => { if (pending[key] === sent) { delete pending[key]; savePending(); } };
    try {
      const saved = await api('PATCH', `/api/${kind}s/${id}`, sent, { quiet: true });
      settle();
      needRender = true;
      if (state.circles.some((c) => c.id === saved.id)) replaceCircle(saved); // 別の回やグループで付けたチェックのこともある
    } catch (e) {
      if (e.status === 404 || e.status === 400) {
        settle();
        needRender = true;
        toast('購入チェックを反映できませんでした: ' + e.message);
      } else {
        drained = false;
        if (e.status === 0 || e.status === 401) break;
      }
    }
  }
  return drained;
}
function renderSyncBar() {
  const n = Object.keys(pending).length;
  const msgs = [];
  if (n) msgs.push(`未送信の購入チェック ${n}件(つながり次第、自動で送信します)`);
  if (!online) msgs.push('サーバーと通信できません' + (lastSync ? `(${lastSync.toLocaleString('ja-JP', { ...(lastSync.toDateString() === new Date().toDateString() ? {} : { month: 'numeric', day: 'numeric' }), hour: '2-digit', minute: '2-digit' })} 時点の表示)` : ''));
  $('#syncBar').hidden = !msgs.length;
  $('#syncBar').textContent = msgs.join(' / ');
}

let syncing = false, syncAgain = false, needRender = false;
async function sync() {
  if (syncing) { syncAgain = true; return; }
  syncing = true;
  try {
    do {
      syncAgain = false;
      const drained = await flushPending();
      online = await pullState();
      if (online && drained) lastSync = new Date();
    } while (syncAgain && online);
  } finally {
    syncing = false;
    // 地図の操作中は描き直さず、次の同期に回す
    if (needRender && !drag && !rowDrag && !pointers.size) { needRender = false; renderAll(); }
    renderSyncBar();
  }
}
// 他の人の変更を取り込む。通信できたら true
async function pullState() {
  const seq = mutSeq, full = needFull;
  let st, etag;
  try {
    const res = await fetch('/api/state' + (full ? '' : '?lite=1'), {
      cache: 'no-store',
      headers: { ...groupHeader(), ...(stateETag ? { 'If-None-Match': stateETag } : {}) },
      signal: AbortSignal.timeout(API_TIMEOUT),
    });
    if (res.status === 401) { forgetSnapshot(); location.href = '/login'; return false; }
    if (res.status === 304) return true;
    if (!res.ok) return false;
    etag = res.headers.get('ETag');
    st = await res.json();
  } catch (e) {
    return false;
  }
  // 取得中に手元で変更・操作があったら捨て、次の同期に任せる
  if (seq !== mutSeq || drag || rowDrag || pointers.size) return true;
  applyPending(st.circles);
  stateETag = etag;
  const pick = ({ circles, strokes, me, groups, group, all, blocks }) => ({ circles, strokes, me, groups, group, all, ...(full ? { blocks } : {}) });
  if (JSON.stringify(pick(st)) !== JSON.stringify(pick(state))) {
    const was = state.group;
    Object.assign(state, pick(st));
    cur.group = shownGroup(st);
    if (was && was.id !== cur.group) {
      closePanel();
      toast(`「${was.name}」から外れました`);
    }
    relinkEditing();
    needRender = true;
    loadPics();
  }
  if (full) { Object.assign(state, st); needFull = false; }
  saveSnapshot();
  return true;
}
function startSync() {
  const wake = () => {
    if (document.visibilityState !== 'visible') return;
    if (panel.hidden && !cur.placing && !cur.draw && openToday()) renderAll();
    sync();
    loadAllMaps(); // 読み込みに失敗した地図や画像があれば再試行
    loadPics();
  };
  setInterval(() => { if (document.visibilityState === 'visible') sync(); }, 15000);
  document.addEventListener('visibilitychange', wake);
  window.addEventListener('online', wake);
}

/* ================= 描画: ヘッダ/フィルタ ================= */
// 会期中に開いたら(開いたまま日付が変わったときも)、その日を出す。会期の外では前回の日のまま
let openedOn = '';
function openToday() {
  const today = (o) => new Date().toLocaleDateString('ja-JP', { timeZone: 'Asia/Tokyo', month: 'numeric', day: 'numeric', ...o });
  if (openedOn === today()) return false;
  openedOn = today();
  const i = state.days.findIndex((d) => d === today() || d === today({ weekday: 'short' })); // 12/29 か 12/29(火)
  if (i < 0 || cur.day === i + 1) return false;
  cur.day = i + 1;
  return true;
}
function renderDayNav() {
  const nav = $('#dayNav');
  nav.innerHTML = '';
  (state.days || []).forEach((d, i) => {
    const b = document.createElement('button');
    b.innerHTML = `${i + 1}日目<small>${esc(d)}</small>`;
    b.classList.toggle('on', cur.day === i + 1);
    b.onclick = () => { cur.day = i + 1; stopPlacing(); savePrefs(); renderAll(); };
    nav.appendChild(b);
  });
}
function renderChips() {
  const box = $('#catChips');
  box.innerHTML = '';
  for (const k of CAT_KEYS) {
    const c = document.createElement('span');
    c.className = `chip c-${k}` + (cur.cats.has(k) ? ' on' : '');
    c.textContent = CATS[k].label;
    c.onclick = () => {
      if (cur.cats.has(k)) cur.cats.delete(k); else cur.cats.add(k);
      savePrefs(); renderAll();
    };
    box.appendChild(c);
  }
}
function requesters() {
  const set = new Set();
  for (const c of state.circles) {
    if (c.requester) set.add(c.requester);
    for (const it of c.items) if (it.requester) set.add(it.requester);
  }
  return [...set].sort();
}
function renderReqFilter() {
  const sel = $('#reqFilter');
  const curVal = cur.requester;
  sel.innerHTML = '<option value="">依頼者: 全員</option>';
  for (const r of requesters()) {
    const o = document.createElement('option');
    o.value = r; o.textContent = '依頼者: ' + r;
    sel.appendChild(o);
  }
  sel.value = curVal;
  const dl = $('#reqList');
  dl.innerHTML = '';
  for (const r of requesters()) {
    const o = document.createElement('option');
    o.value = r;
    dl.appendChild(o);
  }
}

/* ================= 描画: 地図 ================= */
const svg = $('#mapsvg');
let imageEl = null, overlayG = null, calibG = null;

function applyVB() {
  if (vb) svg.setAttribute('viewBox', `${vb.x} ${vb.y} ${vb.w} ${vb.h}`);
}
function viewScale() {
  const cw = svg.clientWidth, ch = svg.clientHeight;
  return Math.min(cw / vb.w, ch / vb.h);
}
function toSvg(cx, cy) {
  const r = svg.getBoundingClientRect();
  const cw = svg.clientWidth, ch = svg.clientHeight;
  const k = Math.min(cw / vb.w, ch / vb.h);
  const ox = (cw - k * vb.w) / 2 - k * vb.x;
  const oy = (ch - k * vb.h) / 2 - k * vb.y;
  return { x: (cx - r.left - ox) / k, y: (cy - r.top - oy) / k };
}
function zoomAt(cx, cy, factor) {
  const dim = mapImages[cur.map];
  const p = toSvg(cx, cy);
  const full = dim ? viewDim(dim).w : 0;
  const minW = full ? full * 0.03 : 50;
  const maxW = full ? full * 3 : 100000;
  const nw = Math.min(maxW, Math.max(minW, vb.w * factor));
  const f = nw / vb.w;
  vb.w *= f; vb.h *= f;
  const r = svg.getBoundingClientRect();
  const cw = svg.clientWidth, ch = svg.clientHeight;
  const k = Math.min(cw / vb.w, ch / vb.h);
  vb.x = p.x - (cx - r.left - (cw - k * vb.w) / 2) / k;
  vb.y = p.y - (cy - r.top - (ch - k * vb.h) / 2) / k;
  applyVB();
}

// 回転後も同じ場所を同じ大きさで見せる。全体が見えていたときは、全体が収まるようにする
function turnedVB(old, dim) {
  const r = rot(), v = viewDim(dim);
  if (old && (old.rot || 0) === r) return old;
  const fit = { x: 0, y: 0, w: v.w, h: v.h, rot: r };
  const cw = svg.clientWidth, ch = svg.clientHeight;
  if (!old || !cw || !ch) return fit;
  const was = old.rot || 0;
  const k = Math.min(cw / old.w, ch / old.h);
  const kFit = was % 2 ? Math.min(cw / dim.h, ch / dim.w) : Math.min(cw / dim.w, ch / dim.h);
  if (k <= kFit * 1.05) return fit;
  const p = toView(toMap({ x: old.x + old.w / 2, y: old.y + old.h / 2 }, dim, was), dim, r);
  const f = Math.min(cw / v.w, ch / v.h) / k;
  return { x: p.x - v.w * f / 2, y: p.y - v.h * f / 2, w: v.w * f, h: v.h * f, rot: r };
}

function renderMapTabs() {
  const box = $('#mapTabs');
  box.innerHTML = '';
  for (const m of state.maps) {
    const b = document.createElement('button');
    b.textContent = m.label;
    b.classList.toggle('on', cur.map === m.id);
    b.onclick = () => { cur.map = m.id; stopPlacing(); savePrefs(); loadMap(m.id); renderMap(); };
    box.appendChild(b);
  }
}

function opacityKey() { return showVector() ? 'vectorOpacity' : 'mapOpacity'; }
function applyViewSettings() {
  svg.style.setProperty('--label-size', cur.labelSize + 'px');
  if (imageEl) imageEl.setAttribute('opacity', showVector() ? 0 : cur.mapOpacity / 100);
  $('#miVector').classList.toggle('on', !!cur.vector);
  $('#setRaster').value = state.me.raster ? '1' : '';
  // スライダーは、いま見えている方(図形か画像)に効く
  const opacity = cur[opacityKey()];
  if (showVector() && vectorCache[cur.map]) vectorCache[cur.map].g.setAttribute('opacity', opacity / 100);
  $('#setOpacityName').textContent = showVector() ? '図形の濃さ' : '画像の濃さ';
  $('#setOpacity').value = opacity;
  $('#setOpacityVal').textContent = opacity + '%';
  $('#setLabel').value = cur.labelSize;
  $('#setLabelVal').textContent = cur.labelSize;
  $('#setMode').value = cur.labelMode;
  $('#setPrio').checked = cur.showPrio;
  $('#setDraw').checked = cur.showDraw;
  $('#setPic').value = cur.picSize;
  $('#setPicVal').textContent = cur.picSize;
}
function renderMap() {
  renderMapTabs();
  const dim = mapImages[cur.map];
  svg.innerHTML = '';
  imageEl = overlayG = calibG = drawG = null;
  renderDrawBar();
  $('#posHint').hidden = !cur.posEdit;
  $('#mapMsg').hidden = !!(dim && dim.ok);
  if (!dim || !dim.ok) {
    vb = null;
    $('#mapMsg').textContent = dim ? '地図を読み込めませんでした(タップで再試行)' : '地図を読み込み中…';
    renderUnplaced();
    return;
  }
  vb = vbByMap[cur.map] = turnedVB(vbByMap[cur.map], dim);
  applyVB();
  $('#rotateBtn').hidden = cur.calib;
  imageEl = elt('image', { href: dim.src, x: 0, y: 0, width: dim.w, height: dim.h });
  const base = elt('g', { transform: viewTransform(dim) });
  base.append(elt('rect', { x: 0, y: 0, width: dim.w, height: dim.h, fill: '#fff' }), imageEl); // 薄くしたとき白に近づける
  svg.appendChild(base);
  if (showVector()) svg.appendChild(vectorMap(cur.map, dim));
  applyViewSettings();
  drawG = elt('g', { id: 'drawG', transform: viewTransform(dim) }); // サークルの印とラベルを隠さないよう、その下に置く
  svg.appendChild(drawG);
  renderStrokes();
  overlayG = elt('g', { id: 'overlayG' });
  calibG = elt('g', { id: 'calibG' });
  svg.appendChild(overlayG);
  svg.appendChild(calibG);
  renderOverlay();
  renderCalib();
  renderUnplaced();
}

function markerGroup(c, p) {
  const done = circleClosed(c), sold = soldOut(c);
  const g = elt('g', { 'data-cid': c.id });
  const rect = elt('rect', {
    x: p.x - p.cw / 2, y: p.y - p.ch / 2, width: p.cw, height: p.ch, rx: 3,
    fill: catOf(c).color,
    class: 'marker' + (done ? ' done' : '') + (cur.sel === c.id ? ' sel' : ''),
    'data-cid': c.id, 'data-kind': 'marker',
  });
  g.appendChild(rect);
  if (done) {
    const size = Math.min(p.cw, p.ch) < 16 ? 18 : 30; // 机半分のマーカーでは小さくする
    g.appendChild(elt('text', { x: p.x, y: p.y + size / 3, 'text-anchor': 'middle', class: 'donemark', style: `font-size:${size}px`, fill: sold ? '#b71c1c' : '#1b5e20' }, sold ? '✕' : '✓'));
  }
  // ラベル(位置は renderOverlay で決める)
  const lg = elt('g', { class: 'lbl' + (done ? ' done' : '') + (sold ? ' sold' : ''), 'data-cid': c.id, 'data-kind': 'label' });
  const line = elt('line', { x1: p.x, y1: p.y, x2: p.x, y2: p.y });
  const bg = elt('rect', { class: 'lblbg', stroke: catOf(c).color, rx: 6 });
  let extra = c.category === 'errand' && c.requester ? `(${c.requester})` : '';
  if (state.all) {
    const g = [...groupName(c.group_id)];
    extra += `〔${g.length > 8 ? g.slice(0, 7).join('') + '…' : g.join('')}〕`;
  }
  const prio = cur.showPrio && c.priority ? `【${c.priority}】` : '';
  const txt = elt('text', { x: 0, y: 0 }, prio + c.name + extra);
  lg.append(line, bg, txt);
  const pic = cur.labelMode !== 'text' && pics.get(c.image);
  if (pic) {
    lg.classList.add('haspic');
    lg.append(pic.el, elt('title', {}, prio + c.name + extra));
  }
  g.appendChild(lg);
  return { c, p, g, line, bg, txt, pic, extra: prio + extra };
}
// ラベルの大きさを測る。画像が無ければ文字の範囲そのもの。
// 画像があるときも中心は文字だけのときと同じにし、手で動かした位置が切り替えでずれないようにする
function measureLabel(l) {
  const t = l.txt.getBBox();
  l.bb = t;
  if (!l.pic) return;
  const k = cur.picSize / Math.max(l.pic.w, l.pic.h);
  l.pw = l.pic.w * k;
  l.ph = l.pic.h * k;
  // 画像だけのときも、優先度・依頼者・グループは分かるように小さく添える
  l.cap = t;
  if (cur.labelMode === 'pic') {
    l.txt.textContent = l.extra;
    l.txt.style.fontSize = cur.labelSize * 0.6 + 'px';
    l.cap = l.extra ? l.txt.getBBox() : null;
  }
  const width = Math.max(l.pw, l.cap ? l.cap.width : 0), height = l.ph + (l.cap ? l.cap.height + 2 : 0);
  l.bb = { x: t.x + (t.width - width) / 2, y: t.y + (t.height - height) / 2, width, height };
}
function placeLabel({ c, p, box, bb, txt, pic, pw, ph, cap }) {
  const [dx, dy] = labelOffset(c);
  let x = p.x + dx, y = p.y + dy;
  if (pic) {
    const cx = box.x + box.w / 2, top = box.y + PAD_Y;
    for (const [k, v] of Object.entries({ x: cx - pw / 2, y: top, width: pw, height: ph })) pic.el.setAttribute(k, v);
    if (cap) { x = cx - cap.width / 2 - cap.x; y = top + ph + 2 - cap.y; }
  }
  txt.setAttribute('x', x);
  txt.setAttribute('y', y);
}

function renderOverlay() {
  if (!overlayG) return;
  overlayG.innerHTML = '';
  const dim = mapImages[cur.map];
  if (!dim || !dim.ok) return;
  const labels = [];
  for (const c of state.circles) {
    if (c.day !== cur.day || !onMap(c) || !circleVisible(c)) continue;
    const p = placement(c);
    if (!p || p.map !== cur.map) continue;
    const l = markerGroup(c, p);
    overlayG.appendChild(l.g);
    labels.push(l);
  }
  // 文字の実寸を測ってから、重ならない位置を決める
  labelBB = new Map();
  for (const l of labels) { measureLabel(l); labelBB.set(l.c.id, l.bb); }
  layoutLabels(labels, viewDim(dim));
  for (const l of labels) {
    const { box, end, line, bg } = l;
    placeLabel(l);
    line.setAttribute('x2', end.x);
    line.setAttribute('y2', end.y);
    bg.setAttribute('x', box.x);
    bg.setAttribute('y', box.y);
    bg.setAttribute('width', box.w);
    bg.setAttribute('height', box.h);
  }
}

function renderUnplaced() {
  const box = $('#unplaced');
  const list = state.circles.filter((c) => c.day === cur.day && onMap(c) && circleVisible(c) && !placementMap(c));
  if (!list.length || cur.view !== 'map') { box.hidden = true; box.innerHTML = ''; return; }
  box.hidden = false;
  box.innerHTML = '<span>未配置:</span>';
  for (const c of list) {
    const chip = document.createElement('span');
    chip.className = 'uchip';
    chip.textContent = `${spaceStr(c)} ${c.name}`;
    chip.title = cur.locked ? '' : 'クリックして地図上に配置';
    chip.onclick = () => startPlacing(c);
    box.appendChild(chip);
  }
}

function startPlacing(c) {
  if (cur.locked) { selectCircle(c.id); return; }
  cur.placing = c.id;
  const hint = $('#placeHint');
  hint.hidden = false;
  hint.textContent = `「${c.name}」を配置: 地図上の位置をタップ (Escで中止)`;
}
function stopPlacing() {
  cur.placing = null;
  $('#placeHint').hidden = true;
}

/* ================= キャリブレーション描画 ================= */
/* ---- 図形だけの地図 ----
 * マーカーと同じ placement() で机を描く。画像と見比べれば、位置のズレも確かめられる。 */
let vectorCache = {};
// 枠の無い地図では真っ白になり、ブロック調整では下絵が要るので、画像を出す
function showVector() {
  const noImage = mapImages[cur.map] && !mapImages[cur.map].img;
  return (cur.vector || noImage) && !cur.calib && state.blocks.some((b) => b.map_id === cur.map);
}
function vectorMap(mapId, dim) {
  const hit = vectorCache[mapId];
  if (hit && hit.blocks === state.blocks && hit.w === dim.w && hit.rot === rot()) return hit.g;
  const area = mapArea(mapId);
  const g = elt('g', { 'pointer-events': 'none', 'font-family': 'sans-serif', 'text-anchor': 'middle' });
  const mine = state.blocks.filter((b) => b.map_id === mapId)
    .map((b) => ({ b, x: b.x * dim.w, y: b.y * dim.h, w: b.w * dim.w, h: b.h * dim.h }));
  const { halls = [], pillars = [], walls = [], lines = [] } = (state.scenery || {})[mapId] || {};
  const rects = (list) => list.map(([x, y, w, h]) => `M${x * dim.w} ${y * dim.h}h${w * dim.w}v${h * dim.h}h${-w * dim.w}z`).join('');
  const transform = viewTransform(dim);
  g.append(elt('path', { transform, d: rects(walls), fill: '#cbd5e0', stroke: '#cbd5e0', 'stroke-width': 1 }), // 線は、分けた矩形のすき間を埋める
    elt('path', { transform, d: lines.map(([a, b, c, d]) => `M${a * dim.w} ${b * dim.h}L${c * dim.w} ${d * dim.h}`).join(''), stroke: '#cbd5e0', 'stroke-width': 14 }));
  let desks = '', halves = '';
  const nums = elt('g', { fill: '#4a5568' });
  for (const { b } of mine) {
    for (let num = b.nfrom; num <= b.nto; num++) {
      const c = { area, block: b.block, num, side: '' };
      if (!blockHasNum(b, num) || findBlockRect(c) !== b) continue;
      const p = placement(c), a = placement({ ...c, side: 'a' });
      const x = p.x - p.cw / 2, y = p.y - p.ch / 2;
      desks += `M${x} ${y}h${p.cw}v${p.ch}h${-p.cw}z`;
      // a / b の境目は、番号に重ならないよう両端の目盛りで示す
      const tx = p.cw * 0.17, ty = p.ch * 0.17;
      if (a.cw === p.cw) halves += `M${x} ${p.y}h${tx}M${x + p.cw} ${p.y}h${-tx}`; // 上下に分かれる
      else if (a.ch === p.ch) halves += `M${p.x} ${y}v${ty}M${p.x} ${y + p.ch}v${-ty}`; // 左右に分かれる
      const size = Math.min(p.cw * 0.6, p.ch * 0.7);
      nums.appendChild(elt('text', { x: p.x, y: p.y + size * 0.36, 'font-size': size }, num));
    }
  }
  g.append(elt('path', { d: desks, fill: '#f7fafc', stroke: '#2d3748', 'stroke-width': 1.5 }),
    elt('path', { d: halves, stroke: '#718096', 'stroke-width': 1 }), nums,
    elt('path', { transform, d: rects(pillars), fill: '#2d3748', opacity: 0.75 }));
  const names = blockNames(mine).concat(halls.map((h) => ({ text: h.name, x: h.x * dim.w, y: h.y * dim.h, size: 72 })));
  for (const { text, size, ...at } of names) {
    const { x, y } = toView(at, dim);
    g.appendChild(elt('text', {
      x, y: y + size * 0.36, 'font-size': size, 'font-weight': 700, fill: '#1a202c',
      stroke: '#fff', 'stroke-width': size / 7, 'stroke-linejoin': 'round', 'paint-order': 'stroke', // 壁や柱の上でも読める
    }, text));
  }
  vectorCache[mapId] = { blocks: state.blocks, w: dim.w, rot: rot(), g };
  return g;
}
// ブロック名を書く場所。島は縦の並びの一番広いすき間(無ければ下)、壁は会場の外側
function blockNames(rects) {
  const out = [], columns = {};
  const mid = (Math.min(...rects.map((r) => r.x)) + Math.max(...rects.map((r) => r.x + r.w))) / 2;
  const midY = (Math.min(...rects.map((r) => r.y)) + Math.max(...rects.map((r) => r.y + r.h))) / 2;
  for (const r of rects) {
    const cx = r.x + r.w / 2, cy = r.y + r.h / 2;
    if (!oneColumn(r.b)) { (columns[r.b.block] ||= []).push(r); continue; }
    const size = 28;
    const at = r.b.orient === 'h'
      ? { x: cx, y: cy + (r.h / 2 + 20) * (cy < midY ? -1 : 1) }
      : { x: cx + (r.w / 2 + (r.b.orient === 'd' ? 0 : 20)) * (cx < mid ? -1 : 1), y: cy };
    // 1机ずつ離れた壁では、名前が混み合わないよう間引く
    if (!out.some((o) => o.text === r.b.block && Math.hypot(o.x - at.x, o.y - at.y) < 70)) out.push({ text: r.b.block, size, ...at });
  }
  for (const [text, rs] of Object.entries(columns)) {
    rs.sort((p, q) => p.y - q.y);
    const last = rs[rs.length - 1];
    let y = last.y + last.h + 28, gap = 44;
    for (let i = 1; i < rs.length; i++) {
      const top = rs[i - 1].y + rs[i - 1].h;
      if (rs[i].y - top > gap) { gap = rs[i].y - top; y = top + gap / 2; }
    }
    out.push({ text, x: last.x + last.w / 2, y, size: 42 });
  }
  return out;
}
function renderCalib() {
  if (!calibG) return;
  calibG.innerHTML = '';
  $('#calibHint').hidden = !cur.calib;
  if (!cur.calib) return;
  const dim = mapImages[cur.map];
  if (!dim || !dim.ok) return;
  for (const b of state.blocks) {
    if (b.map_id !== cur.map) continue;
    const x = b.x * dim.w, y = b.y * dim.h, w = b.w * dim.w, h = b.h * dim.h;
    calibG.appendChild(elt('rect', { x, y, width: w, height: h, class: 'calibrect', 'data-bid': b.id }));
    calibG.appendChild(elt('text', { x: x + 6, y: y + 32, class: 'calibtxt' },
      `${b.block} ${b.nfrom}-${b.nto}${b.rows ? '/' + b.rows + '段' : ''}${b.flip ? ' ⇅' : ''}`));
    calibG.appendChild(elt('rect', {
      x: x + w - 14, y: y + h - 14, width: 14, height: 14,
      class: 'calibhandle', 'data-bid': b.id, 'data-kind': 'handle',
    }));
  }
}

/* ================= ポインタ操作 ================= */
let pointers = new Map();
let drag = null;
let pinch = null;

svg.addEventListener('pointerdown', (e) => {
  svg.setPointerCapture(e.pointerId);
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (pointers.size === 2) {
    if (drag && drag.el) drag.el.removeAttribute('transform');
    cancelStroke();
    const [a, b] = [...pointers.values()];
    pinch = { d: Math.hypot(a.x - b.x, a.y - b.y), mx: (a.x + b.x) / 2, my: (a.y + b.y) / 2 };
    drag = null;
    return;
  }
  if (!vb) return;
  const t = e.target instanceof Element ? e.target : null;
  const markerEl = t && t.closest('[data-kind="marker"]');
  const labelEl = t && t.closest('[data-kind="label"]');
  const handleEl = t && t.closest('[data-kind="handle"]');
  const calibEl = t && t.closest('.calibrect:not(.tmp)');
  const start = toSvg(e.clientX, e.clientY);

  if (cur.draw && cur.drawTool !== 'move') {
    if (e.button) return;
    startStroke(start);
  } else if (cur.placing) {
    drag = { type: 'place', sx: e.clientX, sy: e.clientY, moved: false };
  } else if (cur.calib && handleEl) {
    const b = state.blocks.find((x) => x.id === Number(handleEl.dataset.bid));
    drag = { type: 'calib-resize', b, start, ow: b.w, oh: b.h, moved: false };
  } else if (cur.calib && calibEl) {
    const b = state.blocks.find((x) => x.id === Number(calibEl.dataset.bid));
    drag = { type: 'calib-move', b, start, ox: b.x, oy: b.y, moved: false, sx: e.clientX, sy: e.clientY };
  } else if (cur.calib && !markerEl && !labelEl) {
    const tmp = elt('rect', { class: 'calibrect tmp', x: start.x, y: start.y, width: 0, height: 0 });
    calibG.appendChild(tmp);
    drag = { type: 'calib-new', start, tmp, moved: false };
  } else if (cur.posEdit && labelEl) {
    const cid = Number(labelEl.dataset.cid);
    const c = state.circles.find((x) => x.id === cid);
    drag = { type: 'label', c, el: labelEl, start, dx: 0, dy: 0, moved: false, sx: e.clientX, sy: e.clientY };
  } else if (cur.posEdit && markerEl) {
    const cid = Number(markerEl.dataset.cid);
    const c = state.circles.find((x) => x.id === cid);
    const g = markerEl.closest('g[data-cid]');
    drag = { type: 'marker', c, el: g, start, dx: 0, dy: 0, moved: false, sx: e.clientX, sy: e.clientY };
  } else {
    // 位置編集モード以外では、マーカー上からでも地図の移動として扱う(誤操作防止)
    const hit = cur.calib || cur.draw ? null : (labelEl || markerEl);
    const cid = hit ? Number(hit.dataset.cid) : null;
    drag = { type: 'pan', cid, second: !!tap && tap.cid === cid, sx: e.clientX, sy: e.clientY, moved: false };
    cancelTap();
    svg.classList.add('panning');
  }
});

svg.addEventListener('pointermove', (e) => {
  if (!pointers.has(e.pointerId)) return;
  const prev = pointers.get(e.pointerId);
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

  if (pointers.size === 2 && pinch && vb) {
    const [a, b] = [...pointers.values()];
    const d = Math.hypot(a.x - b.x, a.y - b.y);
    const mx = (a.x + b.x) / 2, my = (a.y + b.y) / 2;
    if (d > 0 && pinch.d > 0) zoomAt(mx, my, pinch.d / d);
    const k = viewScale();
    vb.x -= (mx - pinch.mx) / k;
    vb.y -= (my - pinch.my) / k;
    applyVB();
    pinch = { d, mx, my };
    return;
  }
  if (!drag || !vb) return;
  const p = toSvg(e.clientX, e.clientY);

  if (drag.type === 'stroke') {
    for (const ev of e.getCoalescedEvents ? [...e.getCoalescedEvents(), e] : [e]) moveStroke(toSvg(ev.clientX, ev.clientY));
  } else if (drag.type === 'pan') {
    if (Math.hypot(e.clientX - drag.sx, e.clientY - drag.sy) > 5) drag.moved = true;
    if (!drag.moved && drag.cid) return;
    const k = viewScale();
    vb.x -= (e.clientX - prev.x) / k;
    vb.y -= (e.clientY - prev.y) / k;
    applyVB();
  } else if (drag.type === 'marker' || drag.type === 'label') {
    drag.dx = p.x - drag.start.x;
    drag.dy = p.y - drag.start.y;
    if (Math.hypot(e.clientX - drag.sx, e.clientY - drag.sy) > 5) drag.moved = true;
    if (drag.moved) drag.el.setAttribute('transform', `translate(${drag.dx},${drag.dy})`);
  } else if (drag.type === 'place') {
    if (Math.hypot(e.clientX - drag.sx, e.clientY - drag.sy) > 8) drag.moved = true;
  } else if (drag.type === 'calib-new') {
    const x = Math.min(drag.start.x, p.x), y = Math.min(drag.start.y, p.y);
    drag.tmp.setAttribute('x', x);
    drag.tmp.setAttribute('y', y);
    drag.tmp.setAttribute('width', Math.abs(p.x - drag.start.x));
    drag.tmp.setAttribute('height', Math.abs(p.y - drag.start.y));
    drag.moved = true;
  } else if (drag.type === 'calib-move') {
    const dim = mapImages[cur.map];
    drag.b.x = drag.ox + (p.x - drag.start.x) / dim.w;
    drag.b.y = drag.oy + (p.y - drag.start.y) / dim.h;
    if (Math.hypot(e.clientX - drag.sx, e.clientY - drag.sy) > 5) drag.moved = true;
    renderCalib(); renderOverlay();
  } else if (drag.type === 'calib-resize') {
    const dim = mapImages[cur.map];
    drag.b.w = Math.max(0.005, drag.ow + (p.x - drag.start.x) / dim.w);
    drag.b.h = Math.max(0.005, drag.oh + (p.y - drag.start.y) / dim.h);
    drag.moved = true;
    renderCalib(); renderOverlay();
  }
});

function mapPos(p, dim) {
  const q = toMap(p, dim);
  return { pos_x: q.x / dim.w, pos_y: q.y / dim.h };
}
// サークルの1回のタップはパネルを開き、2回なら状態を切り替える。2回目が来るかを待ってから開く
let tap = null; // { cid, timer }
function cancelTap() {
  if (tap) clearTimeout(tap.timer);
  tap = null;
}
function tapCircle(cid, second) {
  cancelTap();
  if (second) { if (cur.locked) selectCircle(cid); else cycleState(cid); return; }
  tap = { cid, timer: setTimeout(() => { tap = null; selectCircle(cid); }, 300) };
}
// 未完了 → 完了 → 完売 → 未完了
function cycleState(id) {
  const find = () => state.circles.find((x) => x.id === id);
  const c = find();
  if (!c) return;
  const next = soldOut(c) ? notDone(c) : circleDone(c) ? 'soldout' : 'done';
  const reopen = !panel.hidden && editing && editing.id === id && !panelDirty();
  queueChange(`circle:${id}`, { done_override: next });
  if (reopen) openPanel(find());
  const label = { done: '完了', soldout: '完売' }[next];
  toast(`${c.name}: ${label || '未完了'}` + (label && cur.hideDone ? '(完了・完売は隠す設定なので、地図から消えます)' : ''), true);
}
async function pointerUp(e) {
  if (!pointers.has(e.pointerId)) return;
  pointers.delete(e.pointerId);
  if (pointers.size < 2) pinch = null;
  svg.classList.remove('panning');
  const d = drag;
  drag = null;
  if (!d || !vb) return;
  const dim = mapImages[cur.map];
  const p = toSvg(e.clientX, e.clientY);

  if (d.type === 'stroke') {
    await endStroke(d);
  } else if (d.type === 'pan') {
    if (d.moved || cur.draw) return;
    if (d.cid) tapCircle(d.cid, d.second); else dismissPanel();
  } else if (d.type === 'place' && !d.moved && cur.placing) {
    const id = cur.placing;
    if (await patchCircle(id, { map_id: cur.map, ...mapPos(p, dim) })) stopPlacing();
  } else if (d.type === 'marker') {
    if (d.moved) {
      const base = placement(d.c);
      await patchCircle(d.c.id, {
        map_id: cur.map, ...mapPos({ x: base.x + d.dx, y: base.y + d.dy }, dim),
      });
    } else {
      selectCircle(d.c.id);
    }
  } else if (d.type === 'label') {
    if (d.moved) {
      const [ldx, ldy] = labelOffset(d.c);
      const [dx, dy] = turnOffset(d.c, ldx + d.dx, ldy + d.dy, (4 - rot()) % 4);
      await patchCircle(d.c.id, { label_dx: dx, label_dy: dy });
    } else {
      selectCircle(d.c.id);
    }
  } else if (d.type === 'calib-new') {
    const x = Number(d.tmp.getAttribute('x')), y = Number(d.tmp.getAttribute('y'));
    const w = Number(d.tmp.getAttribute('width')), h = Number(d.tmp.getAttribute('height'));
    d.tmp.remove();
    if (w > 12 && h > 12) {
      openBlockDialog(null, { x: x / dim.w, y: y / dim.h, w: w / dim.w, h: h / dim.h });
    }
  } else if (d.type === 'calib-move') {
    if (d.moved) await api('PUT', `/api/blocks/${d.b.id}`, d.b);
    else openBlockDialog(d.b);
  } else if (d.type === 'calib-resize') {
    await api('PUT', `/api/blocks/${d.b.id}`, d.b);
  }
}
svg.addEventListener('pointerup', pointerUp);
svg.addEventListener('pointercancel', (e) => { pointers.delete(e.pointerId); pinch = null; if (drag && drag.el) drag.el.removeAttribute('transform'); cancelStroke(); drag = null; svg.classList.remove('panning'); });

svg.addEventListener('wheel', (e) => {
  e.preventDefault();
  if (!vb) return;
  // 動かした量に比例させる。トラックパッドは1回の操作で、小さな値を何十回も送ってくる
  const px = e.deltaY * (e.deltaMode === 1 ? 33 : e.deltaMode === 2 ? 100 : 1);
  const k = px * (e.ctrlKey ? 0.01 : 0.0017); // ctrlKey はピンチ(値がとても小さい)
  zoomAt(e.clientX, e.clientY, Math.exp(Math.max(-0.17, Math.min(0.17, k)))); // マウスのホイール1段で約1.18倍
}, { passive: false });
// Mac の Safari は、ピンチを wheel ではなく専用のイベントで送る。スマホの指は pointer の方で扱う
let gestureScale = 1;
svg.addEventListener('gesturestart', (e) => { e.preventDefault(); gestureScale = 1; });
svg.addEventListener('gesturechange', (e) => {
  e.preventDefault();
  if (!vb || pointers.size || !(e.scale > 0)) return;
  zoomAt(e.clientX, e.clientY, gestureScale / e.scale);
  gestureScale = e.scale;
});
function zoomStep(factor) {
  if (!vb || drag || pointers.size) return;
  const r = svg.getBoundingClientRect();
  zoomAt(r.left + r.width / 2, r.top + r.height / 2, factor);
}
$('#zoomIn').onclick = () => zoomStep(1 / 1.4);
$('#zoomOut').onclick = () => zoomStep(1.4);

document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') { stopPlacing(); closePanel(); }
});

/* ================= ブロックダイアログ ================= */
const blockDlg = $('#blockDlg');
let blockCtx = null; // {b, geom}
function openBlockDialog(b, geom) {
  blockCtx = { b, geom };
  const f = $('#blockForm');
  f.block.value = b ? b.block : '';
  f.nfrom.value = b ? b.nfrom : 1;
  f.nto.value = b ? b.nto : 32;
  f.rows.value = b && b.rows ? b.rows : '';
  f.orient.value = b ? b.orient : (geom && geom.w > geom.h ? 'h' : 'v');
  f.flip.checked = b ? b.flip : false;
  $('#blockDeleteBtn').style.display = b ? '' : 'none';
  blockDlg.showModal();
}
blockDlg.addEventListener('close', async () => {
  const v = blockDlg.returnValue;
  const ctx = blockCtx;
  blockCtx = null;
  if (!ctx || v === 'cancel' || v === '') { renderCalib(); return; }
  const f = $('#blockForm');
  if (v === 'delete' && ctx.b) {
    await api('DELETE', `/api/blocks/${ctx.b.id}`);
    await refresh();
    return;
  }
  if (v === 'save') {
    const payload = {
      map_id: cur.map,
      block: f.block.value.trim(),
      nfrom: Number(f.nfrom.value) || 1,
      nto: Number(f.nto.value) || 32,
      rows: Number(f.rows.value) || 0,
      orient: f.orient.value,
      flip: f.flip.checked,
      ...(ctx.b ? { x: ctx.b.x, y: ctx.b.y, w: ctx.b.w, h: ctx.b.h, map_id: ctx.b.map_id } : ctx.geom),
    };
    if (!payload.block) { renderCalib(); return; }
    if (ctx.b) await api('PUT', `/api/blocks/${ctx.b.id}`, payload);
    else await api('POST', '/api/blocks', payload);
    await refresh();
  }
});

/* ================= サークルパネル ================= */
const panel = $('#panel');
const form = $('#circleForm');
let editing = null; // circle being edited (null = new)
let formBase = null; // パネルを開いた時点の内容。ここから変えた項目だけを保存する
// 同期で state.circles が差し替わったら、編集中の参照も最新に付け替える
function relinkEditing() {
  if (editing) editing = state.circles.find((c) => c.id === editing.id) || editing;
}

function selectCircle(id) {
  cur.sel = id;
  const c = state.circles.find((x) => x.id === id);
  renderOverlay();
  if (c) openPanel(c);
}
function areaOfCurMap() { return mapArea(cur.map) || state.areas[0]; }

function openPanel(c) {
  editing = c;
  formBase = c ? structuredClone(c) : null;
  panel.hidden = false;
  const gname = state.groups.length < 2 ? '' : c ? groupName(c.group_id) : state.group ? state.group.name : '';
  $('#panelTitle').textContent = (c ? spaceStr(c) + (cur.locked ? '' : ' を編集') : '新規サークル') + (gname && `(${gname})`);
  $('#addGroupWrap').hidden = !!c || !state.all;
  fillTargets($('#addGroup'));
  form.day.value = c ? c.day : cur.day;
  form.area.value = c ? c.area : areaOfCurMap();
  form.block.value = c ? c.block : '';
  form.num.value = c ? c.num : '';
  form.side.value = c ? (c.side || '') : 'a';
  form.name.value = c ? c.name : '';
  form.priority.value = (c && c.priority) || '';
  form.requester.value = c ? c.requester : '';
  form.note.value = c ? c.note : '';
  form.url.value = c ? c.url : '';
  const link = safeURL(c && c.url);
  $('#urlOpen').hidden = !link;
  $('#urlOpen').href = link || '#';
  setNewImage(undefined);
  setCatPick(c ? c.category : 'want');
  const mode = c ? c.memo_mode : 'items';
  form.querySelectorAll('[name=memo_mode]').forEach((r) => { r.checked = r.value === mode; });
  renderItemRows(c ? c.items : []);
  donePicked = false;
  showDone();
  updateMemoVis();
  $('#resetPosBtn').style.display = c && (c.pos_x != null || c.label_dx != null) ? '' : 'none';
  $('#deleteBtn').style.display = c ? '' : 'none';
  $('#panelAddBtn').hidden = !c;
  markFormClean();
}
let cleanForm = ''; // 最後に開いた/保存した時点の入力内容
function markFormClean() { cleanForm = JSON.stringify(collectForm()); }
function startAdd() {
  if (cur.locked) return;
  if (!state.group && !state.all) { openGroupDlg(); return; }
  if (!confirmDiscard('新しく追加します')) return;
  cur.sel = null;
  openPanel(null);
  panel.scrollTop = 0;
  renderOverlay();
}
function panelDirty() { return !panel.hidden && (newImage !== undefined || JSON.stringify(collectForm()) !== cleanForm); }
function confirmDiscard(what) {
  return !panelDirty() || confirm(`保存していない入力があります。破棄して${what}か?`);
}
function closePanel() {
  panel.hidden = true;
  setNewImage(undefined);
  editing = null;
  if (cur.sel) { cur.sel = null; renderOverlay(); }
}
$('#panelClose').onclick = closePanel;
// パネルの外の、何も無い所を押したら閉じる(地図の上は pointerUp で、移動や拡大と区別する)
function dismissPanel() {
  if (!panel.hidden && confirmDiscard('閉じます')) closePanel();
}
$('main').addEventListener('click', (e) => {
  if (!e.target.closest('#mapsvg,#viewSettings,.circle-row,button,a,input,select,label,.uchip')) dismissPanel();
});

function setCatPick(val) {
  const box = $('#catPick');
  box.innerHTML = '';
  for (const k of CAT_KEYS) {
    const c = document.createElement('span');
    c.className = `chip c-${k}` + (val === k ? ' on' : '');
    c.textContent = CATS[k].label;
    c.dataset.cat = k;
    c.onclick = () => { if (!cur.locked) setCatPick(k); };
    box.appendChild(c);
  }
  box.dataset.value = val;
}
function updateMemoVis() {
  const mode = form.querySelector('[name=memo_mode]:checked')?.value || 'items';
  $('#itemsEditor').style.display = mode === 'items' ? '' : 'none';
  $('#noteWrap').style.display = mode === 'memo' ? '' : 'none';
}
form.querySelectorAll('[name=memo_mode]').forEach((r) => r.addEventListener('change', updateMemoVis));

function itemRow(it = {}) {
  const row = document.createElement('div');
  row.className = 'irow';
  if (it.id) row.dataset.iid = it.id;
  row.innerHTML = `
    <select class="ist" title="状態"><option value="">未完了</option><option value="done">完了</option><option value="soldout">完売</option></select>
    <input class="iname" placeholder="品名">
    <input class="iprice numin" type="number" min="0" placeholder="価格">
    <input class="iqty numin" type="number" min="1" value="1" title="数量">
    <input class="ireq" list="reqList" placeholder="依頼者">
    <button type="button" class="irm" title="行を削除">✕</button>`;
  row.querySelector('.ist').value = it.purchased ? 'done' : it.soldout ? 'soldout' : '';
  row.querySelector('.iname').value = it.name || '';
  row.querySelector('.iprice').value = it.price || '';
  row.querySelector('.iqty').value = it.qty || 1;
  row.querySelector('.ireq').value = it.requester || '';
  row.querySelector('.irm').onclick = () => { row.remove(); showDone(); };
  return row;
}
function renderItemRows(items) {
  const box = $('#itemRows');
  box.innerHTML = '';
  for (const it of items) box.appendChild(itemRow(it));
}
$('#addItemRow').onclick = () => $('#itemRows').appendChild(itemRow());

// 状態の欄。自分で選ぶまでは、品目の状態に合わせて表示を変える
let donePicked = false;
function showDone() {
  if (donePicked) return;
  const c = collectForm();
  const now = soldOut(c) ? 'soldout' : circleDone(c) ? 'done' : 'undone';
  form.querySelectorAll('[name=done_override]').forEach((r) => { r.checked = r.value === now; });
}
form.addEventListener('change', (e) => {
  if (e.target.name === 'done_override') donePicked = true;
  else showDone();
});

function collectForm() {
  const items = [...$('#itemRows').querySelectorAll('.irow')]
    .map((row) => ({
      ...(row.dataset.iid ? { id: Number(row.dataset.iid) } : {}),
      name: row.querySelector('.iname').value.trim(),
      price: Number(row.querySelector('.iprice').value) || 0,
      qty: Number(row.querySelector('.iqty').value) || 1,
      purchased: row.querySelector('.ist').value === 'done',
      soldout: row.querySelector('.ist').value === 'soldout',
      requester: row.querySelector('.ireq').value.trim(),
    }))
    .filter((it) => it.name !== '' || it.price > 0);
  const data = {
    day: Number(form.day.value),
    area: form.area.value,
    block: form.block.value.trim(),
    num: Number(form.num.value) || 0,
    side: form.side.value,
    name: form.name.value.trim(),
    category: $('#catPick').dataset.value || 'want',
    priority: parseInt(form.priority.value, 10) || 0,
    requester: form.requester.value.trim(),
    memo_mode: form.querySelector('[name=memo_mode]:checked')?.value || 'items',
    note: form.note.value,
    url: form.url.value.trim(),
    done_override: formBase ? formBase.done_override : 'auto',
    items,
  };
  if (donePicked) {
    const v = form.querySelector('[name=done_override]:checked').value;
    data.done_override = v === 'undone' ? notDone(data) : v;
  }
  return data;
}

// 開いた時点から変えた項目だけを抜き出す。その間の他の人の変更(購入チェック等)を上書きしないため
function formChanges(data, base) {
  const diff = (now, was) => Object.fromEntries(Object.entries(now).filter(([k, v]) => v !== was[k]));
  const { items, ...fields } = data;
  const out = diff(fields, base);
  // スペースが変わったら手動配置をリセット
  if ('area' in out || 'block' in out || 'num' in out) Object.assign(out, { map_id: null, pos_x: null, pos_y: null });
  out.items = items.map((it) => {
    const was = base.items.find((x) => x.id === it.id);
    return was ? { id: it.id, ...diff(it, was) } : it;
  });
  out.removed_items = base.items.filter((b) => !items.some((it) => it.id === b.id)).map((b) => b.id);
  return out;
}

// 同じ名前の登録があれば確かめる。日もスペースも同じものは、サーバーが断る
function confirmSameName(data) {
  const gid = writeTarget($('#addGroup'));
  const same = state.circles.filter((c) => c.group_id === gid && c.name === data.name);
  if (!same.length || same.some((c) => ['day', 'area', 'block', 'num', 'side'].every((k) => c[k] === data[k]))) return true;
  return confirm(`「${data.name}」は登録済みです(${same.map((c) => `${c.day}日目 ${spaceStr(c)}`).join('、')})。別に追加しますか?`);
}

const submitBtn = form.querySelector('[type=submit]');
form.addEventListener('submit', async (e) => {
  e.preventDefault();
  if (submitBtn.disabled || cur.locked) return;
  const data = collectForm();
  const target = editing, pic = newImage;
  if (!target && !confirmSameName(data)) return;
  let saved, picFailed = false;
  submitBtn.disabled = true;
  try {
    if (target) {
      const changes = formChanges(data, formBase);
      saved = await api('PATCH', `/api/circles/${target.id}`, changes);
      // フォームで決めた値を、未送信の古いチェックで上書きしない
      if ('done_override' in changes) delete pending[`circle:${target.id}`];
      for (const it of changes.items) if (it.id && 'purchased' in it) delete pending[`item:${it.id}`];
      savePending();
    } else {
      saved = await api('POST', '/api/circles', data, { group: writeTarget($('#addGroup')) });
    }
    if (pic || (pic === null && saved.image)) {
      const url = `/api/circles/${saved.id}/image`;
      try {
        saved = await (pic ? api('PUT', url, pic.blob, { timeout: 60000 }) : api('DELETE', url));
      } catch (err) {
        picFailed = true; // ほかの内容は保存できている。画像は残し、もう一度「保存」を押せば送れる
      }
    }
  } catch (err) {
    return; // 入力内容は残し、もう一度保存できるようにする
  } finally {
    submitBtn.disabled = false;
  }
  replaceCircle(saved);
  loadPics();
  // 保存中に閉じた/別のサークルを開いた場合はパネルに触らない
  if (!panel.hidden && (editing && editing.id) === (target && target.id)) {
    cur.sel = saved.id;
    if (target || picFailed) {
      openPanel(state.circles.find((c) => c.id === saved.id));
      if (picFailed) {
        setNewImage(pic);
        toast('画像だけ保存できませんでした。もう一度「保存」を押してください');
      }
    } else {
      // 続けて入力できるよう、日と館(東西南など)だけを残して新規フォームに戻す
      openPanel(null);
      form.day.value = saved.day;
      form.area.value = saved.area;
      form.side.value = '';
      markFormClean();
      panel.scrollTop = 0;
      form.block.focus();
      toast(`${spaceStr(saved)} ${saved.name} を追加しました${onMap(saved) ? '' : '(リストにだけ表示)'}`, true);
    }
  }
  renderAll();
});

/* ---- 画像の登録 ----
 * 選んだ画像は縮小して持っておき、「保存」で送る。 */
const PIC_MAX = 800; // 長い辺(px)
let newImage; // undefined: 変えない / null: 外す / { blob, src }: 差し替える
let picSeq = 0; // 縮小している間に、別のサークルを開いたかの判定用
function setNewImage(v) {
  if (newImage && newImage !== v) URL.revokeObjectURL(newImage.src);
  picSeq++;
  newImage = v && { blob: v.blob, src: URL.createObjectURL(v.blob) };
  const saved = editing && editing.image, loaded = pics.get(saved);
  const src = newImage ? newImage.src : newImage === null || !saved ? '' : loaded ? loaded.src : picURL(saved);
  $('#picPreview').hidden = $('#picRemove').hidden = !src;
  if (src) $('#picPreview').src = src; else $('#picPreview').removeAttribute('src');
  $('#picNote').hidden = newImage === undefined;
}
$('#picPreview').onerror = () => { $('#picPreview').hidden = true; }; // サーバーで消された画像
async function usePicture(file) {
  const seq = ++picSeq, src = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = src;
    await img.decode();
    const k = Math.min(1, PIC_MAX / Math.max(img.naturalWidth, img.naturalHeight));
    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round(img.naturalWidth * k));
    canvas.height = Math.max(1, Math.round(img.naturalHeight * k));
    const ctx = canvas.getContext('2d');
    ctx.fillStyle = '#fff'; // JPEG にすると透明な所が黒くなるため
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.imageSmoothingQuality = 'high';
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
    const blob = await new Promise((r) => canvas.toBlob(r, 'image/jpeg', 0.9));
    if (!blob) throw new Error('変換に失敗');
    if (seq === picSeq && !panel.hidden) setNewImage({ blob });
  } catch (e) {
    toast('画像として読み込めませんでした。JPEG か PNG で試してください');
  } finally {
    URL.revokeObjectURL(src);
  }
}
$('#picFile').onchange = (e) => {
  const [file] = e.target.files;
  if (file) usePicture(file);
  e.target.value = ''; // 同じファイルをもう一度選べるように
};
$('#picBrowse').onclick = () => $('#picFile').click();
$('#picPaste').onclick = async () => {
  if (!navigator.clipboard || !navigator.clipboard.read) {
    toast('このブラウザではボタンから貼り付けられません。Ctrl+V(Mac は ⌘V)を使ってください');
    return;
  }
  try {
    for (const item of await navigator.clipboard.read()) {
      const type = item.types.find((t) => t.startsWith('image/'));
      if (type) { await usePicture(await item.getType(type)); return; }
    }
    toast('コピーした画像がありません。画像そのものをコピーしてから押してください');
  } catch (e) {
    toast(e.name === 'NotAllowedError' ? '貼り付けが許可されませんでした' : 'コピーした画像を読み取れませんでした');
  }
};
// パネルを開いている間は、Ctrl+V でも貼り付けられる。文字の貼り付けは邪魔しない
document.addEventListener('paste', (e) => {
  if (panel.hidden || cur.locked || document.querySelector('dialog[open]') || e.clipboardData.types.includes('text/plain')) return;
  const file = [...e.clipboardData.files].find((f) => f.type.startsWith('image/'));
  if (file) { e.preventDefault(); usePicture(file); }
});
$('#picRemove').onclick = () => setNewImage(editing && editing.image ? null : undefined);

$('#resetPosBtn').onclick = async () => {
  if (!editing) return;
  if (await patchCircle(editing.id, { map_id: null, pos_x: null, pos_y: null, label_dx: null, label_dy: null })) {
    $('#resetPosBtn').style.display = 'none';
  }
};
$('#deleteBtn').onclick = async () => {
  if (!editing) return;
  if (!confirm(`「${editing.name}」を削除しますか?`)) return;
  const id = editing.id;
  try { await api('DELETE', `/api/circles/${id}`); } catch (e) { return; }
  state.circles = state.circles.filter((c) => c.id !== id);
  closePanel();
  renderAll();
};

function replaceCircle(saved) {
  applyPending([saved]);
  const i = state.circles.findIndex((c) => c.id === saved.id);
  if (i >= 0) state.circles[i] = saved;
  else state.circles.push(saved);
  relinkEditing();
}
// 指定した項目だけを保存する。失敗したら表示を元に戻して false
async function patchCircle(id, fields) {
  let ok = true;
  try {
    replaceCircle(await api('PATCH', `/api/circles/${id}`, fields));
  } catch (e) {
    ok = false;
  }
  renderAll();
  return ok;
}

/* ================= リスト ================= */
function spaceKey(c) { return [c.day, c.area, c.block, pad2(c.num), c.side].join('|'); }
function byPriority(a, b) {
  return a.day - b.day || (a.priority || Infinity) - (b.priority || Infinity) || spaceKey(a).localeCompare(spaceKey(b), 'ja');
}
function listCircles() {
  let cs = state.circles.filter((c) => (cur.allDays || c.day === cur.day) && circleVisible(c));
  if (cur.sort === 'cat') {
    cs.sort((a, b) => (CAT_ORDER[a.category] - CAT_ORDER[b.category]) || spaceKey(a).localeCompare(spaceKey(b), 'ja'));
  } else if (cur.sort === 'prio') {
    cs.sort(byPriority);
  } else {
    cs.sort((a, b) => spaceKey(a).localeCompare(spaceKey(b), 'ja'));
  }
  return cs;
}

// 「リスト」ボタンに印を付け、いまのリストに出ていないもの(別の日や絞り込み中)は上に並べる
function renderMissed(shown) {
  const missed = state.circles.filter((c) => missedItems(c).length);
  $('#missBadge').toggleAttribute('hidden', !missed.length);
  $('#viewListBtn').title = missed.length ? '買い忘れかもしれない品目があります' : '';
  const hidden = missed.filter((c) => !shown.includes(c));
  $('#missNote').hidden = !hidden.length;
  $('#missNote').replaceChildren('ほかにも、買い忘れかもしれない品目があります: ', ...hidden.map((c) => {
    const b = document.createElement('button');
    b.textContent = `${c.day}日目 ${spaceStr(c)} ${c.name}`;
    b.onclick = () => { if (confirmDiscard('別のサークルを開きます')) { cur.sel = c.id; openPanel(c); } };
    return b;
  }));
}
function renderList() {
  const cs = listCircles();
  const body = $('#listBody');
  renderMissed(cs);
  const prio = cur.sort === 'prio' && !cur.locked; // ロック中は並べるだけ
  // 優先度のあるものと無いものの境目。ドラッグで越えると、付いたり外れたりする
  const line = (day) => `<tr class="prio-line" data-day="${day}"><td colspan="${cur.allDays ? 8 : 7}">▲ 優先度あり(⠿ をドラッグで入れ替え)　▼ 優先度なし</td></tr>`;
  let html = `<table class="ls${prio ? ' prio' : ''}"><thead><tr>
    ${prio ? '<th></th>' : ''}<th>✓</th>${cur.allDays ? '<th>日</th>' : ''}<th>スペース</th><th>サークル</th><th>品目 / メモ</th><th style="text-align:right">小計</th><th></th>
  </tr></thead><tbody>`;
  let total = 0, bought = 0;
  const excluded = new Set(); // 予算から外したものの種類
  const lock = cur.locked ? ' disabled' : '';
  for (const [i, c] of cs.entries()) {
    const prev = cs[i - 1], next = cs[i + 1];
    if (prio && !c.priority && (!prev || prev.day !== c.day || prev.priority)) html += line(c.day);
    const done = circleDone(c), sold = soldOut(c);
    let sub = 0, subBought = 0, subSold = 0;
    let cellHTML = '';
    const missed = missedItems(c);
    if (c.memo_mode === 'items') {
      for (const it of c.items) {
        const amt = it.price * it.qty;
        sub += amt;
        if (it.purchased) subBought += amt;
        if (it.soldout) subSold += amt;
        cellHTML += `<div class="item-line${it.purchased || it.soldout ? ' bought' : ''}${missed.includes(it) ? ' missed' : ''}">
          <input type="checkbox" data-cid="${c.id}" data-iid="${it.id}" ${it.purchased ? 'checked' : ''}${lock}>
          <span class="iname">${esc(it.name) || '(品名なし)'}</span>
          ${it.soldout ? '<span class="sold-badge">完売</span>' : ''}${it.requester ? `<span class="req-badge">${esc(it.requester)}</span>` : ''}
          <span class="price">¥${it.price.toLocaleString()}×${it.qty}</span>
        </div>`;
      }
      if (!c.items.length) cellHTML = '<span class="note-txt">(アイテム未登録)</span>';
    } else {
      cellHTML = `<span class="note-txt">${esc(c.note) || '(メモなし)'}</span>`;
    }
    // 会場で買わないものと完売は、当日の予算に含めない(購入済みにした分だけ数える)
    const skipped = sold || !onMap(c);
    if (skipped && sub > subBought) excluded.add(sold ? '完売' : catOf(c).label);
    else if (subSold) excluded.add('完売');
    total += skipped ? subBought : sub - subSold;
    bought += subBought;
    html += `<tr class="circle-row${done || sold ? ' done' : ''}${sold ? ' sold' : ''}" data-cid="${c.id}" data-day="${c.day}">
      ${prio ? '<td class="c-drag"><button class="dragbtn" title="ドラッグで優先度を入れ替え" aria-label="ドラッグで優先度を入れ替え">⠿</button></td>' : ''}
      <td class="c-chk"><input type="checkbox" class="cdone" data-cid="${c.id}" ${done ? 'checked' : ''}${lock} title="購入完了"></td>
      ${cur.allDays ? `<td class="c-day">${c.day}日目</td>` : ''}
      <td class="sp">${esc(spaceStr(c))}</td>
      <td class="c-name"><span class="catdot" style="background:${catOf(c).color}"></span>${c.priority ? `<span class="prio-badge" title="優先度">${c.priority}</span> ` : ''}${sold ? '<span class="sold-badge">完売</span> ' : ''}${esc(c.name)}${state.all ? ` <span class="grp-badge">${esc(groupName(c.group_id))}</span>` : ''}${c.requester ? ` <span class="req-badge">${esc(c.requester)}</span>` : ''}</td>
      <td class="c-items">${cellHTML}</td>
      <td class="c-sub" style="text-align:right;white-space:nowrap">${sub ? '¥' + sub.toLocaleString() : ''}</td>
      <td class="c-map">${safeURL(c.url) ? `<a class="linkbtn" href="${esc(c.url)}" target="_blank" rel="noopener noreferrer" title="${esc(c.url)}">URL ↗</a>` : ''}${onMap(c) ? `<button class="jumpbtn" data-cid="${c.id}">地図</button>` : ''}</td>
    </tr>`;
    if (prio && c.priority && (!next || next.day !== c.day)) html += line(c.day);
  }
  html += '</tbody></table>';
  body.innerHTML = html;
  $('#totals').innerHTML =
    `<span>件数: <b>${cs.length}</b></span>` +
    `<span>予算合計${excluded.size ? `(${[...excluded].join('・')}を除く)` : ''}: <b>¥${total.toLocaleString()}</b></span>` +
    `<span>購入済み: <b>¥${bought.toLocaleString()}</b></span>` +
    `<span>残り: <b>¥${(total - bought).toLocaleString()}</b></span>`;
}

$('#listBody').addEventListener('change', (e) => {
  const t = e.target;
  if (!(t instanceof HTMLInputElement)) return;
  const c = state.circles.find((x) => x.id === Number(t.dataset.cid));
  if (!c) return;
  if (t.classList.contains('cdone')) {
    queueChange(`circle:${c.id}`, { done_override: t.checked ? 'done' : notDone(c) });
  } else if (t.dataset.iid) {
    queueChange(`item:${t.dataset.iid}`, { purchased: t.checked, soldout: false });
  }
});
$('#listBody').addEventListener('click', (e) => {
  const t = e.target;
  if (!(t instanceof Element)) return;
  if (t.classList.contains('jumpbtn')) {
    jumpToCircle(Number(t.dataset.cid));
    return;
  }
  if (t instanceof HTMLInputElement || t.closest('input,button,a')) return;
  const row = t.closest('tr.circle-row');
  if (row) {
    const c = state.circles.find((x) => x.id === Number(row.dataset.cid));
    if (c) { cur.sel = c.id; openPanel(c); }
  }
});

/* ---- 優先度をドラッグで入れ替える ---- */
let rowDrag = null; // { id, row, rows, y, before, timer }
// id のサークルを、before の行の前(null なら最後)へ動かしたときの優先度。変わるものだけを返す
function movedPriorities(id, rows, before) {
  const moved = state.circles.find((c) => c.id === id);
  const at = before ? rows.indexOf(before) : rows.length;
  const cid = (row) => row && Number(row.dataset.cid);
  // 絞り込みで隠れているものも含めて並べ、見えている隣を目印に差し込む
  const order = state.circles.filter((c) => c.day === moved.day && c.priority && c !== moved).sort(byPriority);
  if (at <= rows.findIndex((r) => r.classList.contains('prio-line'))) {
    const next = order.findIndex((c) => c.id === cid(before)), prev = order.findIndex((c) => c.id === cid(rows[at - 1]));
    order.splice(next >= 0 ? next : prev >= 0 ? prev + 1 : order.length, 0, moved);
  }
  const out = { [id]: 0 };
  let n = 0, prev = null;
  for (const c of order) {
    if (!prev || prev === moved || c === moved || c.priority !== prev.priority) n++; // 同じ番号にしてあるものは、そろえたまま
    out[c.id] = n;
    prev = c;
  }
  return Object.fromEntries(Object.entries(out).filter(([k, v]) => state.circles.find((c) => c.id === Number(k)).priority !== v));
}
async function savePriorities(prio) {
  if (!Object.keys(prio).length) return;
  const reopen = editing && editing.id in prio && !panel.hidden && !panelDirty();
  const apply = (p) => {
    for (const c of state.circles) if (c.id in p) c.priority = p[c.id];
    renderAll();
    if (reopen && editing) openPanel(editing);
  };
  const was = Object.fromEntries(state.circles.filter((c) => c.id in prio).map((c) => [c.id, c.priority]));
  apply(prio);
  try { await api('PATCH', '/api/circles', { priorities: prio }); } catch (e) { apply(was); }
}
function dragRow() {
  const d = rowDrag, view = $('#listview').getBoundingClientRect(), bottom = $('#totals').getBoundingClientRect().top;
  // 端に近づけたら送る
  const edge = d.y < view.top + 50 ? -1 : d.y > bottom - 50 ? 1 : 0;
  if (edge) $('#listview').scrollTop += edge * 8;
  d.before = d.rows.find((r) => { const b = r.getBoundingClientRect(); return d.y < b.top + b.height / 2; }) || null;
  for (const r of d.rows) r.classList.toggle('drop-before', r === d.before);
  d.rows[d.rows.length - 1].classList.toggle('drop-after', !d.before);
}
function endRowDrag(save) {
  const d = rowDrag;
  if (!d) return;
  clearInterval(d.timer);
  rowDrag = null;
  for (const r of [d.row, ...d.rows]) r.classList.remove('dragging', 'drop-before', 'drop-after');
  if (save && d.moved) savePriorities(movedPriorities(d.id, d.rows, d.before));
}
$('#listBody').addEventListener('pointerdown', (e) => {
  const btn = e.target instanceof Element && e.target.closest('.dragbtn');
  if (!btn || rowDrag || e.button) return;
  e.preventDefault();
  const row = btn.closest('tr');
  const rows = [...row.parentElement.children].filter((r) => r !== row && r.dataset.day === row.dataset.day);
  rowDrag = { id: Number(row.dataset.cid), row, rows, pointer: e.pointerId, sy: e.clientY, y: e.clientY, before: null, moved: false };
  btn.setPointerCapture(e.pointerId);
});
$('#listBody').addEventListener('pointermove', (e) => {
  const d = rowDrag;
  if (!d || e.pointerId !== d.pointer) return;
  d.y = e.clientY;
  if (!d.moved) {
    if (Math.abs(d.y - d.sy) < 5) return;
    d.moved = true;
    d.row.classList.add('dragging');
    d.timer = setInterval(dragRow, 16);
  }
  dragRow();
});
$('#listBody').addEventListener('pointerup', (e) => { if (rowDrag && e.pointerId === rowDrag.pointer) endRowDrag(true); });
$('#listBody').addEventListener('pointercancel', () => endRowDrag(false));

async function jumpToCircle(id) {
  const c = state.circles.find((x) => x.id === id);
  if (!c) return;
  closePanel(); // スマホではパネルが地図を覆うため開かない
  stopPlacing();
  const mapId = placementMap(c);
  cur.day = c.day;
  if (mapId) cur.map = mapId;
  cur.sel = id;
  setView('map');
  renderAll();
  if (!mapId) return;
  await loadMap(mapId);
  if (cur.map !== mapId || cur.sel !== id || cur.view !== 'map' || !vb) return; // 待つ間に別の操作をした
  const p = placement(c);
  if (!p) return;
  const dim = mapImages[mapId];
  const v = viewDim(dim);
  vb.w = v.w / 4; vb.h = v.h / 4;
  vb.x = p.x - vb.w / 2; vb.y = p.y - vb.h / 2;
  applyVB();
}

/* ================= ビュー切替・メニュー ================= */
function setView(v) {
  cur.view = v;
  $('#mapview').hidden = v !== 'map';
  $('#listview').hidden = v !== 'list';
  $('#viewMapBtn').classList.toggle('on', v === 'map');
  $('#viewListBtn').classList.toggle('on', v === 'list');
  savePrefs();
}
$('#viewMapBtn').onclick = () => { setView('map'); renderAll(); };
$('#viewListBtn').onclick = () => { setView('list'); renderAll(); };

$('#reqFilter').addEventListener('change', (e) => { cur.requester = e.target.value; savePrefs(); renderAll(); });
$('#hideDone').addEventListener('change', (e) => { cur.hideDone = e.target.checked; savePrefs(); renderAll(); });
$('#allDays').addEventListener('change', (e) => { cur.allDays = e.target.checked; savePrefs(); renderList(); });
$('#sortSel').addEventListener('change', (e) => { cur.sort = e.target.value; savePrefs(); renderList(); });

for (const id of ['#addBtn', '#listAddBtn', '#panelAddBtn']) $(id).onclick = startAdd;

const menu = $('#menu');
$('#menuBtn').onclick = (e) => { e.stopPropagation(); menu.hidden = !menu.hidden; };
document.addEventListener('click', (e) => {
  if (!menu.hidden && !menu.contains(e.target) && e.target !== $('#menuBtn')) menu.hidden = true;
});
// ホーム画面から開くと、ブラウザの再読み込みボタンが無い
$('#miReload').onclick = () => { menu.hidden = true; if (confirmDiscard('再読み込みします')) location.reload(); };
$('#miLogout').onclick = async () => {
  if (Object.keys(pending).length && !confirm('未送信の購入チェックがあります。破棄してログアウトしますか?')) return;
  await api('POST', '/api/logout'); // 圏外で失敗したら、控えも未送信のチェックも残す
  pending = {};
  savePending();
  forgetSnapshot();
  if ('caches' in window) await Promise.all(['comap-shell', 'comap-maps', PIC_CACHE].map((k) => caches.delete(k)));
  location.href = '/login';
};
$('#miPosEdit').onclick = () => {
  setDraw(false);
  cur.posEdit = !cur.posEdit;
  $('#miPosEdit').classList.toggle('on', cur.posEdit);
  menu.hidden = true;
  setView('map');
  renderAll();
};
$('#miView').onclick = () => {
  menu.hidden = true;
  setView('map');
  renderAll();
  $('#viewSettings').hidden = false;
};
$('#viewClose').onclick = () => { $('#viewSettings').hidden = true; };
function changeView(settings) {
  Object.assign(cur, settings);
  applyViewSettings();
  if ('labelSize' in settings || 'picSize' in settings || 'labelMode' in settings || 'showPrio' in settings) renderOverlay();
  savePrefs();
}
$('#rotateBtn').onclick = () => {
  if (drag || pointers.size) return;
  cur.rot = (cur.rot + 1) % 4;
  savePrefs();
  renderMap();
};
$('#miVector').onclick = () => {
  menu.hidden = true;
  cur.vector = !cur.vector; // 開いている間だけ。最初の表示は表示設定で選ぶ
  setView('map');
  renderAll();
};
$('#setRaster').onchange = async (e) => {
  const raster = e.target.value === '1';
  try {
    await api('PATCH', '/api/me', { raster });
    state.me.raster = raster;
    cur.vector = !raster;
    toast(`次からは「${raster ? '画像' : '図形だけ'}」で開きます(どの端末でも)`, true);
  } catch (err) {}
  renderAll();
};
$('#setOpacity').addEventListener('input', (e) => changeView({ [opacityKey()]: Number(e.target.value) }));
$('#setLabel').addEventListener('input', (e) => changeView({ labelSize: Number(e.target.value) }));
$('#setPic').addEventListener('input', (e) => changeView({ picSize: Number(e.target.value) }));
$('#setDraw').onchange = (e) => { changeView({ showDraw: e.target.checked }); renderStrokes(); };
$('#setPrio').onchange = (e) => changeView({ showPrio: e.target.checked });
$('#setMode').onchange = (e) => changeView({ labelMode: e.target.value });
$('#viewReset').onclick = () => { changeView({ ...VIEW_DEFAULTS }); renderStrokes(); };
$('#mapMsg').onclick = () => { if (mapImages[cur.map]) { loadMap(cur.map); renderMap(); } };
$('#miCalib').onclick = () => {
  setDraw(false);
  cur.calib = !cur.calib;
  $('#miCalib').classList.toggle('on', cur.calib);
  menu.hidden = true;
  setView('map');
  renderMap();
};
$('#miPrint').onclick = () => {
  menu.hidden = true;
  setView('list');
  renderList();
  setTimeout(() => window.print(), 100);
};

// リストに出ているもの(日・絞り込み・並び順)を、品目ごとに1行で書き出す
function listCSV(cs) {
  const cell = (v) => {
    let s = String(v ?? '');
    if (typeof v === 'string' && /^[=+\-@\t\r]/.test(s)) s = "'" + s; // 表計算ソフトに数式として実行させない
    return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  const rows = [['日', 'スペース', 'サークル名', '分類', '優先度', '依頼者', '完了', '品目', '単価', '数量', '小計', '品目の依頼者', '購入', 'メモ', 'URL']];
  if (state.all) rows[0].push('グループ');
  for (const c of cs) {
    const byItem = c.memo_mode === 'items';
    for (const it of byItem && c.items.length ? c.items : [null]) {
      const row = [c.day, spaceStr(c), c.name, catOf(c).label, c.priority || '', c.requester, soldOut(c) ? '完売' : circleDone(c) ? '済' : ''];
      if (it) row.push(it.name, it.price, it.qty, it.price * it.qty, it.requester, it.purchased ? '済' : it.soldout ? '完売' : '');
      else row.push('', '', '', '', '', '');
      row.push(byItem ? '' : c.note, c.url);
      if (state.all) row.push(groupName(c.group_id));
      rows.push(row);
    }
  }
  return '\ufeff' + rows.map((r) => r.map(cell).join(',') + '\r\n').join(''); // BOM が無いと Excel で文字化けする
}
function exportCSV() {
  menu.hidden = true;
  const cs = listCircles();
  const range = cur.allDays ? '全日' : `${cur.day}日目`;
  if (!cs.length) { toast(`${range}: 書き出すサークルがありません`); return; }
  saveFile(new Blob([listCSV(cs)], { type: 'text/csv;charset=utf-8' }), `comap_${state.event.id}_${cur.allDays ? 'all' : 'day' + cur.day}.csv`);
  toast(`${range}の${cs.length}サークルを CSV に書き出しました`, true);
}
async function saveFile(blob, name) {
  // iPhone のホーム画面から開いたときは、ダウンロードの代わりに共有メニューから保存する
  const files = [new File([blob], name, { type: blob.type })];
  if (navigator.standalone && navigator.canShare && navigator.canShare({ files })) {
    try { await navigator.share({ files }); return; } catch (e) { if (e.name === 'AbortError') return; }
  }
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 5000);
}
$('#miCSV').onclick = $('#listCSVBtn').onclick = exportCSV;

/* ================= 手書き ================= */
const STROKE = { red: '#e53935', blue: '#1e66f5', green: '#2e7d32', black: '#1a202c' };
const STROKE_W = 12, STROKE_SCALE = 10000; // 太さ(地図の画素)、点の座標の目盛り(地図の幅と高さをそれぞれ 10000 とする)
let drawG = null;
let drawUndo = []; // この画面で描いた線(add)と消した線(del)。新しいものが後ろ
function pathD(pts) { return 'M' + pts.map((p) => `${p[0].toFixed(1)} ${p[1].toFixed(1)}`).join('L'); }
function strokePts(s, dim) {
  const out = [];
  for (let i = 0; i < s.points.length; i += 2) out.push([s.points[i] / STROKE_SCALE * dim.w, s.points[i + 1] / STROKE_SCALE * dim.h]);
  return out;
}
function strokeEl(color, pts) {
  return elt('path', { d: pathD(pts), fill: 'none', stroke: STROKE[color] || STROKE.black, 'stroke-width': STROKE_W, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'stroke-opacity': 0.85, 'pointer-events': 'none' });
}
function shownStrokes() { return (state.strokes || []).filter((s) => s.day === cur.day && s.map_id === cur.map); }
function renderStrokes() {
  const dim = mapImages[cur.map];
  if (!drawG || !dim) return;
  drawG.replaceChildren();
  if (!cur.showDraw && !cur.draw) return;
  for (const s of shownStrokes()) drawG.appendChild(strokeEl(s.color, strokePts(s, dim)));
}
function setDraw(on) {
  if (on && state.all) { toast('「すべてのグループ」では描けません。描くグループを選んでください'); return; }
  if (on && !confirmDiscard('手書きを始めます')) return;
  if (on) {
    closePanel();
    stopPlacing();
    cur.posEdit = cur.calib = false;
    $('#miPosEdit').classList.remove('on');
    $('#miCalib').classList.remove('on');
  }
  if (cur.draw !== on) drawUndo = [];
  cur.draw = on;
}
function renderDrawBar() {
  if (cur.draw && (state.all || !state.group || cur.locked)) cur.draw = false;
  document.body.classList.toggle('drawing', cur.draw);
  $('#miDraw').classList.toggle('on', cur.draw);
  $('#drawBar').hidden = !cur.draw;
  for (const b of document.querySelectorAll('#drawBar [data-tool]')) {
    b.classList.toggle('on', b.dataset.tool === cur.drawTool);
    b.setAttribute('aria-pressed', b.dataset.tool === cur.drawTool);
  }
  $('#drawUndo').disabled = !drawUndo.length;
}
$('#miDraw').onclick = () => { menu.hidden = true; setDraw(!cur.draw); setView('map'); renderAll(); };
$('#drawDone').onclick = () => { setDraw(false); renderAll(); };
for (const b of document.querySelectorAll('#drawBar [data-tool]')) b.onclick = () => { cur.drawTool = b.dataset.tool; renderDrawBar(); };

function startStroke(start) {
  const dim = mapImages[cur.map], p = toMap(start, dim);
  drag = { type: 'stroke', tool: cur.drawTool, pts: [[p.x, p.y]], gone: new Set() };
  if (drag.tool === 'erase') { eraseAt(p, p); return; }
  drag.path = strokeEl(drag.tool, [drag.pts[0], drag.pts[0]]);
  drawG.appendChild(drag.path);
}
function moveStroke(at) {
  const p = toMap(at, mapImages[cur.map]), last = drag.pts[drag.pts.length - 1];
  if (Math.hypot(p.x - last[0], p.y - last[1]) < 1.5 / viewScale()) return;
  drag.pts.push([p.x, p.y]);
  if (drag.tool === 'erase') eraseAt({ x: last[0], y: last[1] }, p);
  else drag.path.setAttribute('d', pathD(drag.pts));
}
// 2本目の指が触れたときなど。描きかけも、消しかけも無かったことにする
function cancelStroke() {
  if (!drag || drag.type !== 'stroke') return;
  drag = null;
  renderStrokes();
}
// 点 p と線分 ab の距離
function segDist(p, a, b) {
  const dx = b[0] - a[0], dy = b[1] - a[1], l = dx * dx + dy * dy;
  const t = l ? Math.min(1, Math.max(0, ((p[0] - a[0]) * dx + (p[1] - a[1]) * dy) / l)) : 0;
  return Math.hypot(p[0] - a[0] - t * dx, p[1] - a[1] - t * dy);
}
function crosses(a, b, c, d) {
  const side = (p, q, r) => (q[0] - p[0]) * (r[1] - p[1]) - (q[1] - p[1]) * (r[0] - p[0]);
  return side(a, b, c) * side(a, b, d) < 0 && side(c, d, a) * side(c, d, b) < 0;
}
// 消しゴムが from から to へ動いた間に触れた線を、消す候補にする
function eraseAt(from, to) {
  const dim = mapImages[cur.map], near = 12 / viewScale() + STROKE_W / 2, a = [from.x, from.y], b = [to.x, to.y];
  shownStrokes().forEach((s, i) => {
    if (drag.gone.has(s) || !(s.id > 0)) return;
    const pts = strokePts(s, dim);
    for (let k = 1; k < pts.length; k++) {
      const c = pts[k - 1], d = pts[k];
      if (segDist(a, c, d) < near || segDist(b, c, d) < near || segDist(c, a, b) < near || segDist(d, a, b) < near || crosses(a, b, c, d)) {
        drag.gone.add(s);
        if (drawG.children[i]) drawG.children[i].style.display = 'none';
        break;
      }
    }
  });
}
// 形がほとんど変わらない点を間引く(Ramer–Douglas–Peucker)
function thin(pts, tol) {
  const keep = new Set([0, pts.length - 1]), todo = [[0, pts.length - 1]];
  while (todo.length) {
    const [i, j] = todo.pop();
    let far = -1, max = tol;
    for (let k = i + 1; k < j; k++) {
      const d = segDist(pts[k], pts[i], pts[j]);
      if (d > max) { max = d; far = k; }
    }
    if (far > 0) { keep.add(far); todo.push([i, far], [far, j]); }
  }
  return pts.filter((_, k) => keep.has(k));
}
async function endStroke(d) {
  if (d.tool === 'erase') { await removeStrokes([...d.gone], true); return; }
  const dim = mapImages[cur.map];
  let pts = d.pts.length > 1 ? d.pts : [d.pts[0], d.pts[0]]; // 1回触れただけなら点
  for (let tol = 1; ; tol *= 2) {
    const t = thin(pts, tol);
    if (t.length <= 2000) { pts = t; break; }
  }
  const unit = (v, size) => Math.min(STROKE_SCALE, Math.max(0, Math.round(v / size * STROKE_SCALE)));
  await addStroke({ day: cur.day, map_id: cur.map, color: d.tool, points: pts.flatMap(([x, y]) => [unit(x, dim.w), unit(y, dim.h)]) }, true);
}
let strokeSeq = 0;
async function addStroke(s, undoable) {
  const temp = { ...s, id: -(++strokeSeq) }; // 保存が終わるまでの仮のもの
  const others = () => state.strokes.filter((x) => x !== temp);
  (state.strokes ||= []).push(temp);
  renderStrokes();
  let ok = false;
  try {
    const saved = await api('POST', '/api/strokes', s);
    state.strokes = [...others().filter((x) => x.id !== saved.id), saved];
    if (undoable && cur.draw) drawUndo.push({ add: saved });
    ok = true;
  } catch (e) {
    state.strokes = others();
  }
  if (!drag) renderStrokes();
  renderDrawBar();
  return ok;
}
async function removeStrokes(list, undoable) {
  if (!list.length) return true;
  state.strokes = state.strokes.filter((s) => !list.includes(s));
  renderStrokes();
  const res = await Promise.allSettled(list.map((s) => api('DELETE', `/api/strokes/${s.id}`)));
  const gone = list.filter((_, i) => res[i].status === 'fulfilled'), left = list.filter((s) => !gone.includes(s));
  const has = new Set(state.strokes.map((s) => s.id));
  state.strokes = [...state.strokes.filter((s) => !gone.some((g) => g.id === s.id)), ...left.filter((s) => !has.has(s.id))];
  if (undoable && gone.length && cur.draw) drawUndo.push({ del: gone });
  if (!drag) renderStrokes();
  renderDrawBar();
  return !left.length;
}
$('#drawUndo').onclick = async () => {
  const last = drawUndo.pop();
  renderDrawBar();
  if (!last) return;
  const at = last.add || last.del[0]; // 別の日や地図のものなら、そこを開いて見せる
  if (at.day !== cur.day || at.map_id !== cur.map) {
    cur.day = at.day;
    cur.map = at.map_id;
    renderAll();
  }
  if (last.add) {
    if (!await removeStrokes([last.add])) drawUndo.push(last);
    return;
  }
  const failed = [];
  for (const { day, map_id, color, points, ...old } of last.del) if (!await addStroke({ day, map_id, color, points })) failed.push({ day, map_id, color, points, ...old });
  if (failed.length) drawUndo.push({ del: failed });
  renderDrawBar();
};

/* ================= 過去の回 ================= */
const archiveDlg = $('#archiveDlg');
$('#miArchive').onclick = async () => {
  menu.hidden = true;
  let events;
  try { events = await api('GET', '/api/events'); } catch (e) { return; }
  $('#archiveList').replaceChildren(...events.map((ev) => {
    const text = `${ev.name}(${ev.circles}件)${ev.current ? ' 今の回' : ''}${ev.missing ? ' 定義が無いため開けません' : ''}`;
    return listItem(text, !ev.missing && ['開く', () => { if (confirmDiscard(`${ev.name}を開きます`)) location.href = '/archive/' + ev.id; }]);
  }));
  if (!events.length) $('#archiveList').replaceChildren(listItem('サークルを登録した回がありません'));
  archiveDlg.showModal();
};
$('#archiveClose').onclick = () => archiveDlg.close();
function renderLock() {
  document.body.classList.toggle('locked', cur.locked);
  $('#formLock').disabled = cur.locked;
  $('#archiveBar').hidden = !ARCHIVE;
  $('#archiveBar').classList.toggle('open', !cur.locked);
  $('#lockState').textContent = cur.locked ? '閲覧のみ' : '編集できます';
  $('#lockBtn').textContent = cur.locked ? '🔓 ロック解除' : '🔒 ロックする';
}
$('#lockBtn').onclick = () => {
  if (!cur.locked && !confirmDiscard('ロックします')) return;
  cur.locked = !cur.locked;
  cur.posEdit = cur.calib = false;
  setDraw(false);
  $('#miPosEdit').classList.remove('on');
  $('#miCalib').classList.remove('on');
  stopPlacing();
  if (!panel.hidden) { if (editing) openPanel(editing); else closePanel(); }
  renderAll();
};

/* ================= グループとアカウント ================= */
const groupDlg = $('#groupDlg');
function groupLabel(g) { return g.name + (g.mine ? '(自分)' : ''); }
function listItem(text, ...buttons) {
  const li = document.createElement('li');
  const span = document.createElement('span');
  span.textContent = text;
  li.append(span, ...buttons.filter(Boolean).map(([label, fn]) => {
    const b = document.createElement('button');
    b.textContent = label;
    // 失敗の内容は api() が表示する
    b.onclick = async () => { b.disabled = true; try { await fn(); } catch (e) {} b.disabled = false; };
    return b;
  }));
  return li;
}
function showLink(token, note) {
  $('#linkUrl').value = `${location.origin}/join#${token}`;
  $('#linkNote').textContent = note + ' このリンクは今だけ表示されます。';
  $('#linkBox').hidden = false;
  $('#linkBox').scrollIntoView({ block: 'nearest' });
}
function inviteItems(invites, url, verb) {
  return invites.map((v) => listItem(
    `${new Date(v.expires_at).toLocaleString('ja-JP', { dateStyle: 'short', timeStyle: 'short' })} まで(${v.uses}人が${verb})`,
    ['取り消す', async () => { await api('DELETE', `${url}/${v.id}`); $('#linkBox').hidden = true; await renderGroupDlg(); }],
  ));
}
async function openGroupDlg() {
  menu.hidden = true;
  $('#linkBox').hidden = true;
  if (!groupDlg.open) groupDlg.showModal();
  try { await renderGroupDlg(); } catch (e) {}
}
async function renderGroupDlg() {
  const g = state.group, me = state.me;
  $('#meName').textContent = me.name;
  fillGroups($('#groupSel'));
  $('#noGroup').hidden = !!g || state.all;
  $('#allNote').hidden = !state.all;
  $('#groupDetail').hidden = !g;
  $('#adminBox').hidden = !me.admin;
  if (g) {
    const owner = g.role === 'owner';
    const detail = await api('GET', `/api/groups/${g.id}`);
    if (!state.group || state.group.id !== g.id) return; // 待つ間に切り替えた
    const member = (m) => `/api/groups/${g.id}/members/${m.id}`;
    $('#memberList').replaceChildren(...detail.members.map((m) => listItem(
      m.name + (m.role === 'owner' ? '(オーナー)' : '') + (m.id === me.id ? ' ← あなた' : ''),
      owner && m.id !== me.id && [m.role === 'owner' ? 'オーナーを解除' : 'オーナーにする', async () => {
        await api('PATCH', member(m), { role: m.role === 'owner' ? 'member' : 'owner' });
        await renderGroupDlg();
      }],
      owner && m.id !== me.id && ['外す', async () => {
        if (!confirm(`「${m.name}」をグループから外しますか?`)) return;
        await api('DELETE', member(m));
        await renderGroupDlg();
      }],
    )));
    $('#inviteBox').hidden = $('#groupRename').hidden = !owner;
    $('#groupLeave').hidden = g.mine;
    $('#inviteList').replaceChildren(...inviteItems(detail.invites || [], `/api/groups/${g.id}/invites`, '参加'));
  }
  if (me.admin) {
    const { users, invites } = await api('GET', '/api/users');
    $('#signupList').replaceChildren(...inviteItems(invites, '/api/invites', '登録'));
    $('#userList').replaceChildren(...users.map((u) => listItem(u.name + (u.admin ? '(管理者)' : ''),
      ['再設定リンク', async () => showLink((await api('POST', `/api/users/${u.id}/reset`)).token, `「${u.name}」のパスワードを再設定するリンクです。`)])));
  }
}
// 全グループ表示のときの追加先。前に選んだものを保ち、最初は自分のグループにする
function fillTargets(sel) {
  const was = Number(sel.value);
  sel.replaceChildren(...state.groups.map((g) => new Option(groupLabel(g), g.id)));
  if (state.groups.some((g) => g.id === was)) sel.value = was;
}
function writeTarget(sel) { return state.all ? Number(sel.value) : cur.group; }
function fillGroups(sel) {
  const key = JSON.stringify(state.groups);
  if (sel.dataset.key !== key) { // 選んでいる最中に作り直すと閉じてしまう
    sel.dataset.key = key;
    sel.replaceChildren(...state.groups.map((g) => new Option(groupLabel(g), g.id)));
    if (state.groups.length > 1) sel.append(new Option('すべてのグループ', 'all'));
  }
  sel.value = cur.group || '';
}
async function switchGroup(id) {
  const was = cur.group;
  mutSeq++; // 取得中の同期結果(前のグループ)を捨てる
  stateETag = null;
  cur.group = id;
  closePanel();
  stopPlacing();
  try {
    await loadState();
  } catch (e) {
    cur.group = was; // 画面は前のグループのままなので、追加先もそろえる
    throw e;
  }
  renderAll();
  savePrefs();
  loadPics();
}
$('#miGroup').onclick = openGroupDlg;
$('#groupClose').onclick = () => groupDlg.close();
async function pickGroup(e) {
  const sel = e.target;
  sel.disabled = true;
  try {
    if (confirmDiscard('グループを切り替えます')) await switchGroup(sel.value === 'all' ? 'all' : Number(sel.value));
  } catch (err) {}
  sel.disabled = false;
  fillGroups(sel); // 失敗や取りやめのときは元の表示に戻す
}
$('#groupQuick').onchange = pickGroup;
$('#groupSel').onchange = async (e) => {
  $('#linkBox').hidden = true;
  await pickGroup(e);
  try { await renderGroupDlg(); } catch (err) {}
};
$('#inviteBtn').onclick = async () => {
  try {
    const { token } = await api('POST', `/api/groups/${state.group.id}/invites`);
    await renderGroupDlg();
    showLink(token, `「${state.group.name}」のグループへの参加リンクです。登録済みの人に送ってください。`);
  } catch (e) {}
};
$('#signupBtn').onclick = async () => {
  try {
    const { token } = await api('POST', '/api/invites');
    await renderGroupDlg();
    showLink(token, 'ユーザー登録リンクです。グループにも入ってもらう場合は、参加リンクも送ってください。');
  } catch (e) {}
};
$('#linkCopy').onclick = async () => {
  $('#linkUrl').select();
  try { await navigator.clipboard.writeText($('#linkUrl').value); toast('コピーしました', true); } catch (e) {
    toast('コピーできませんでした。リンクを長押しして選んでください');
  }
};
$('#groupNew').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = e.target;
  try {
    const { id } = await api('POST', '/api/groups', { name: f.elements.name.value });
    f.reset();
    await switchGroup(id);
    await openGroupDlg();
  } catch (err) {}
});
$('#groupRename').onclick = async () => {
  const name = prompt('新しいグループ名', state.group.name);
  if (!name) return;
  try { await api('PATCH', `/api/groups/${state.group.id}`, { name }); await switchGroup(cur.group); await renderGroupDlg(); } catch (e) {}
};
$('#groupLeave').onclick = async () => {
  if (!confirm(`「${state.group.name}」を抜けますか? 戻るには、もう一度参加リンクを送ってもらう必要があります。`)) return;
  try { await api('DELETE', `/api/groups/${state.group.id}/members/${state.me.id}`); await switchGroup(0); await renderGroupDlg(); } catch (e) {}
};
$('#pwForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = e.target;
  try {
    await api('POST', '/api/password', { current: f.elements.current.value, password: f.elements.password.value });
    f.reset();
    toast('パスワードを変えました。ほかの端末ではログインし直してください', true);
  } catch (err) {}
});

/* ================= インポート ================= */
const importDlg = $('#importDlg');
$('#miImport').onclick = () => { menu.hidden = true; $('#importResult').textContent = ''; $('#importGroupWrap').hidden = !state.all; fillTargets($('#importGroup')); importDlg.showModal(); };
$('#importCancel').onclick = () => importDlg.close();
$('#importRun').onclick = async () => {
  const text = $('#importText').value;
  if (!text.trim()) return;
  const res = await api('POST', '/api/import', { text }, { group: writeTarget($('#importGroup')) });
  let msg = `${res.added}件 取り込みました`;
  if (res.skipped) msg += `\n${res.skipped}件 登録済みのため飛ばしました`;
  if (res.errors && res.errors.length) msg += '\n' + res.errors.join('\n');
  $('#importResult').textContent = msg;
  if (res.added > 0) $('#importText').value = '';
  await refresh();
};

/* ================= PNG書き出し ================= */
const exportCSS = () => `
  .marker{stroke:#00000055;stroke-width:1}
  .marker.done{opacity:.45}
  .lbl text{font-family:sans-serif;font-size:${cur.labelSize}px;font-weight:700;fill:#1a202c;paint-order:stroke;stroke:#ffffff;stroke-width:6;stroke-linejoin:round}
  .lbl.done text{fill:#4a5568;text-decoration:line-through}
  .lbl line{stroke:#1a202c;stroke-width:2.5}
  .lbl .lblbg{fill:#ffffffcc;stroke-width:1.5}
  .lbl.haspic .lblbg{fill:#fff;stroke-width:5}
  .lbl.done .lblbg{fill:#cbd5e0e6}
  .lbl.sold .lblbg{fill:#feb2b2e6}
  .donemark{font-family:sans-serif;font-size:30px}
`;
// PNG に入れる範囲。地図の外に動かしたラベルがあれば、その分だけ広げる
function exportArea(dim) {
  const v = viewDim(dim), b = overlayG.getBBox(), pad = 12; // 枠線の太さと余白
  const right = b.x + b.width, bottom = b.y + b.height;
  // 自動配置のラベルは地図の端に接することがある。それは、はみ出しに数えない
  const x = b.x < -1 ? Math.floor(b.x - pad) : 0, y = b.y < -1 ? Math.floor(b.y - pad) : 0;
  const w = (right > v.w + 1 ? Math.ceil(right + pad) : v.w) - x, h = (bottom > v.h + 1 ? Math.ceil(bottom + pad) : v.h) - y;
  // iPhone で扱える大きさ(約1,670万画素)を超えると真っ白になるので、超える分は縮める
  return { x, y, w, h, k: Math.min(1, Math.sqrt(16e6 / (w * h))) };
}
$('#miExport').onclick = async () => {
  menu.hidden = true;
  setView('map');
  renderAll();
  const dim = mapImages[cur.map];
  if (!dim || !dim.ok || !overlayG) { alert('地図がありません'); return; }
  const canvas = document.createElement('canvas');
  const v = exportArea(dim);
  canvas.width = Math.floor(v.w * v.k);
  canvas.height = Math.floor(v.h * v.k);
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#fff';
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.scale(v.k, v.k);
  ctx.translate(-v.x, -v.y); // 以後は画面と同じ座標で描く
  if (!showVector() && dim.img) {
    ctx.globalAlpha = cur.mapOpacity / 100;
    const o = toView({ x: 0, y: 0 }, dim);
    ctx.save();
    ctx.translate(o.x, o.y);
    ctx.rotate(rot() * Math.PI / 2);
    ctx.drawImage(dim.img, 0, 0);
    ctx.restore();
    ctx.globalAlpha = 1;
  }
  const clone = overlayG.cloneNode(true);
  clone.querySelectorAll('.sel').forEach((el) => el.classList.remove('sel'));
  // 画像は後から canvas に直接描く(SVG に埋め込むと、iPhone で抜けることがある)
  const drawn = [...overlayG.querySelectorAll('.pic')].map((el) => ({
    el, box: ['x', 'y', 'width', 'height'].map((k) => Number(el.getAttribute(k))), done: !!el.closest('.done'),
  }));
  clone.querySelectorAll('.pic').forEach((el) => el.remove());
  const svgStr = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${v.x} ${v.y} ${v.w} ${v.h}" width="${v.w}" height="${v.h}">` +
    `<style>${exportCSS()}</style>` + (showVector() ? new XMLSerializer().serializeToString(vectorMap(cur.map, dim)) : '') + new XMLSerializer().serializeToString(drawG) + new XMLSerializer().serializeToString(clone) + '</svg>';
  const url = URL.createObjectURL(new Blob([svgStr], { type: 'image/svg+xml' }));
  await new Promise((res, rej) => {
    const i = new Image();
    i.onload = () => { ctx.drawImage(i, v.x, v.y, v.w, v.h); res(); };
    i.onerror = rej;
    i.src = url;
  });
  URL.revokeObjectURL(url);
  for (const { el, box, done } of drawn) {
    const pic = [...pics.values()].find((p) => p.el === el);
    if (!pic) continue;
    ctx.globalAlpha = done ? 0.4 : 1;
    ctx.drawImage(pic.img, ...box);
  }
  ctx.globalAlpha = 1;
  const mapLabel = (state.maps.find((m) => m.id === cur.map) || {}).label || cur.map;
  ctx.font = 'bold 44px sans-serif';
  ctx.fillStyle = '#1a202c';
  ctx.fillText(`${state.event.name} ${cur.day}日目 ${mapLabel}`, 24, 54);
  canvas.toBlob((blob) => saveFile(blob, `comap_${state.event.id}_day${cur.day}_${cur.map}.png`), 'image/png');
};

/* ================= 全体描画 ================= */
function renderAll() {
  renderLock();
  // 保存済みの設定と入力欄の見た目を合わせる
  $('#groupName').textContent = state.all ? 'すべて' : state.group ? groupLabel(state.group) : '(なし)';
  fillGroups($('#groupQuick'));
  $('#groupQuick').hidden = state.groups.length < 2;
  $('#miCalib').hidden = !state.me.admin; // ブロック枠は全グループ共通
  $('#hideDone').checked = cur.hideDone;
  $('#allDays').checked = cur.allDays;
  $('#sortSel').value = cur.sort;
  renderDayNav();
  renderChips();
  renderReqFilter();
  if (cur.view === 'map') renderMap();
  renderList();
  setView(cur.view);
  renderSyncBar();
}

async function refresh() {
  await loadState();
  renderAll();
  loadPics();
}

(async function init() {
  loadPrefs();
  const snap = readSnapshot();
  online = true;
  for (;;) {
    try { await loadState(snap ? { quiet: true, timeout: 2500 } : {}); break; } catch (e) {
      if (e.status === 401) return;
      online = false;
      if (snap) {
        state = snap.state;
        applyPending(state.circles);
        cur.group = shownGroup(state);
        needFull = true;
        break;
      }
      renderSyncBar();
      await new Promise((r) => setTimeout(r, 5000));
    }
  }
  if (needFull) lastSync = new Date(snap.at);
  else { online = true; lastSync = new Date(); }
  cur.vector = !state.me.raster;
  if (!state.maps.some((m) => m.id === cur.map) && state.maps.length) cur.map = state.maps[0].id;
  if (cur.day > state.days.length) cur.day = 1;
  openToday();
  form.day.replaceChildren(...state.days.map((_, i) => new Option(`${i + 1}日目`, i + 1)));
  form.area.replaceChildren(...state.areas.map((a) => new Option(a, a)));
  $('#importExample').textContent = state.event.example;
  $('#importText').placeholder = `1\t${state.event.example}\tサンプルサークル\t絶対\t\t新刊`;
  renderAll();
  loadAllMaps();
  loadPics();
  startSync();
  if (!state.group && !state.all) openGroupDlg();
  sync(); // 前回送れなかった購入チェックがあれば送る
  if (navigator.serviceWorker) navigator.serviceWorker.register('/sw.js').catch(() => {});
})();
