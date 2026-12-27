#!/usr/bin/env python
"""検出した島に ブロック名/番号範囲 を割り当てて blocks JSON を生成する。

使い方:
  python assign_blocks.py <calibration.py> <map_id> <map.png> <islands.json> <out.json> [--debug <map.png> <debug_out.png>]

割り当てルール:
- レター列(ゾーン内の2列島): 列ごとに上から島を並べ、総段数Rから
  島i(上からの累積段数cum): nfrom = R-cum+1, nto = R+cum, rows = r_i
  (番号は列の右下=1から上へ、折り返して左列を下る)
- 壁(1列/1行の帯): parts の順に島をつなぎ、セル数を累積して番号を振る。
"""
import json
import runpy
import sys

import numpy as np
from PIL import Image

ORDER_KEYS = {
    '-y': lambda b: -(b['y'] + b['h']),
    '+y': lambda b: b['y'],
    '-x': lambda b: -(b['x'] + b['w']),
    '+x': lambda b: b['x'],
}


def in_rect(b, rect):
    cx = b['x'] + b['w'] / 2
    cy = b['y'] + b['h'] / 2
    return rect[0] <= cx <= rect[2] and rect[1] <= cy <= rect[3]


def snap(b, dark, reach=4):
    """矩形の4辺を、地図に印刷された外枠の線の中心に合わせる。"""
    x0, y0, x1, y1 = (round(v) for v in (b['x'], b['y'], b['x'] + b['w'], b['y'] + b['h']))

    def edge(at, lo, hi, vertical):
        m = (hi - lo) // 8  # 角のにじみを避けて、辺の中央だけを見る

        def is_line(q):
            if not 0 <= q < dark.shape[1 if vertical else 0]:
                return False
            return (dark[lo + m:hi - m, q] if vertical else dark[q, lo + m:hi - m]).mean() > 0.5

        for i in sorted(range(-reach, reach + 1), key=abs):  # 近い線から。隣の島の線を拾わない
            if is_line(at + i):
                p = q = at + i
                while is_line(p - 1) and q - p < 6:
                    p -= 1
                while is_line(q + 1) and q - p < 6:
                    q += 1
                return (p + q + 1) / 2
        print(f'WARNING: 外枠の線が見つからない: {b}', file=sys.stderr)
        return at

    l, r = edge(x0, y0, y1, True), edge(x1, y0, y1, True)
    t, u = edge(y0, x0, x1, False), edge(y1, x0, x1, False)
    return {**b, 'x': l, 'y': t, 'w': r - l, 'h': u - t}


def assign(config, map_id, map_png, islands_path, out_path, debug_png=None, debug_out=None):
    data = json.load(open(islands_path))
    W, H = data['img_w'], data['img_h']
    cw = data['cell_w']
    islands = data['islands']
    cfg = config[map_id]

    # パッチ: 重なる既存島を置き換えて追加(パッチは寸法チェック免除)
    for p in cfg.get('patches', []):
        islands = [b for b in islands
                   if not (p['x'] <= b['x'] + b['w'] / 2 <= p['x'] + p['w']
                           and p['y'] <= b['y'] + b['h'] / 2 <= p['y'] + p['h'])]
        islands.append({**p, 'patch': True})

    def near(b, pt, tol=60):
        cx = b['x'] + b['w'] / 2
        cy = b['y'] + b['h'] / 2
        return abs(cx - pt[0]) <= tol and abs(cy - pt[1]) <= tol

    islands = [b for b in islands
               if not any(near(b, pt) for pt in cfg.get('exclude_near', []))]

    def cell_geom_ok(b):
        if b.get('patch'):
            return True
        cw_ = b['w'] / max(1, b['cols'])
        ch_ = b['h'] / max(1, b['rows'])
        return 16 <= cw_ <= 40 and 13 <= ch_ <= 38

    dark = np.asarray(Image.open(map_png).convert('L')) < 170

    def norm(b):
        if not b.get('exact'):
            b = snap(b, dark)
        return {'x': b['x'] / W, 'y': b['y'] / H, 'w': b['w'] / W, 'h': b['h'] / H}

    wall_rects = [p['rect'] for wl in cfg['walls'] for p in wl['parts']]
    blocks = []

    # ---- レター列 ----
    n_cols = 0
    for zone in cfg['zones']:
        zi = [b for b in islands
              if in_rect(b, zone['rect']) and not any(in_rect(b, r) for r in wall_rects)
              and b['cols'] == 2 and b['cells'] >= 4 and cell_geom_ok(b)]
        cols = {}
        for b in zi:
            cx = b['x'] + b['w'] / 2
            key = next((k for k in cols if abs(k - cx) < cw * 1.2), None)
            if key is None:
                cols[cx] = [b]
            else:
                cols[key].append(b)
        ordered = sorted(cols.items(), key=lambda kv: -kv[0])  # 右→左
        letters = zone['letters']
        n_cols += len(ordered)
        if len(ordered) != len(letters):
            print(f'WARNING: zone letters={len(letters)} but columns={len(ordered)}', file=sys.stderr)
        for (cx, col), letter in zip(ordered, letters):
            col.sort(key=lambda b: b['y'])
            R = sum(b['rows'] for b in col)
            cum = 0
            for b in col:
                cum += b['rows']
                blocks.append({
                    'map_id': map_id, 'block': letter,
                    'nfrom': R - cum + 1, 'nto': R + cum, 'rows': b['rows'],
                    'orient': 'v', 'flip': False, **norm(b),
                })

    # ---- 壁 ----
    n_wall = 0
    for wl in cfg['walls']:
        num = 1
        for part in wl['parts']:
            items = [b for b in islands
                     if in_rect(b, part['rect'])
                     and (b['cols'] == 1 or b['rows'] == 1) and cell_geom_ok(b)]
            items.sort(key=ORDER_KEYS[part['order']])
            for b in items:
                for r in wl.get('renumber', []):
                    if near(b, r['near']):
                        num = r['start']
                count = b['cells']
                n_wall += 1
                blocks.append({
                    'map_id': map_id, 'block': wl['name'],
                    'nfrom': num, 'nto': num + count - 1, 'rows': count,
                    'orient': part['orient'], 'flip': part['flip'], **norm(b),
                })
                num += count

    for mb in cfg.get('manual_blocks', []):
        b = dict(mb)
        b['map_id'] = map_id
        for k in ('x', 'y', 'w', 'h'):
            b[k] = b[k] / (W if k in ('x', 'w') else H)
        blocks.append(b)

    json.dump(blocks, open(out_path, 'w'), ensure_ascii=False, indent=1)
    print(f'{map_id}: {len(blocks)} blocks (letter cols={n_cols}, wall islands={n_wall})')

    if debug_png and debug_out:
        from PIL import ImageDraw, ImageFont
        img = Image.open(debug_png).convert('RGB')
        dr = ImageDraw.Draw(img)
        try:
            font = ImageFont.truetype('/usr/share/fonts/opentype/noto/NotoSerifCJK-Bold.ttc', 22)
        except Exception:
            font = ImageFont.load_default()
        for blk in blocks:
            x, y = blk['x'] * W, blk['y'] * H
            w, h = blk['w'] * W, blk['h'] * H
            dr.rectangle([x, y, x + w, y + h], outline=(230, 0, 0), width=2)
            dr.text((x + 1, y - 22), f"{blk['block']}{blk['nfrom']}-{blk['nto']}", fill=(0, 0, 220), font=font)
        img.save(debug_out)
        print('debug ->', debug_out)


if __name__ == '__main__':
    args = sys.argv[1:]
    dbg = None
    if '--debug' in args:
        k = args.index('--debug')
        dbg = (args[k + 1], args[k + 2])
        args = args[:k]
    assign(runpy.run_path(args[0])['CONFIG'], args[1], args[2], args[3], args[4],
           debug_png=dbg[0] if dbg else None,
           debug_out=dbg[1] if dbg else None)
