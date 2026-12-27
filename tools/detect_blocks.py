#!/usr/bin/env python
"""地図PNGからサークルスペースのセルを検出し、島(ブロック矩形)を抽出する。

使い方:
  python detect_blocks.py <map.png> <out_prefix>

出力:
  <out_prefix>_islands.json : 検出した島 [{x,y,w,h,rows,cols,cells}] (ピクセル座標)
  <out_prefix>_debug.png    : 検出結果のオーバーレイ画像

行数/列数はセル個数ではなく、島内の罫線(帯状の暗画素ライン)を数えて求める。
(数字がセル枠に接していると白領域が分割されて個数が狂うため)
"""
import json
import sys

import numpy as np
from PIL import Image, ImageDraw
from scipy import ndimage

FRAG_W = (8, 40)
FRAG_H = (6, 34)


def count_lines(dark, axis, frac=0.80):
    """罫線(axis方向に走る暗線)の内側本数を数えて区画数を返す。
    罫線は領域の端から端まで達するが、数字のストロークはセル内に
    マージンを持つため、両端近くの画素も暗いことを条件にする。
    さらに、偽線(数字の縦棒等)は不自然に短い区画を作るので
    区画長の整合性チェックで除去する。"""
    prof = dark.mean(axis=axis)
    n = len(prof)
    if n < 8:
        return 1
    if axis == 1:  # 横罫線: 行ごとに左右端も暗いこと
        edge = (dark[:, 1] | dark[:, 2]) & (dark[:, -2] | dark[:, -3])
    else:          # 縦罫線: 列ごとに上下端も暗いこと
        edge = (dark[1, :] | dark[2, :]) & (dark[-2, :] | dark[-3, :])
    is_line = (prof > frac) & edge
    lines = []  # (center, strength)
    s = None
    for i, v in enumerate(is_line):
        if v and s is None:
            s = i
        elif not v and s is not None:
            c = (s + i - 1) // 2
            lines.append([c, prof[s:i].max()])
            s = None
    if s is not None:
        lines.append([(s + n - 1) // 2, prof[s:].max()])
    lines = [l for l in lines if 4 < l[0] < n - 5]
    # 整合性: 極端に短い区画を作る線は弱い方から除去
    while lines:
        bounds = [0] + [l[0] for l in lines] + [n]
        segs = [bounds[i + 1] - bounds[i] for i in range(len(bounds) - 1)]
        med = sorted(segs)[len(segs) // 2]
        bad = None
        for i, l in enumerate(lines):
            if min(segs[i], segs[i + 1]) < 0.55 * med:
                if bad is None or l[1] < lines[bad][1]:
                    bad = i
        if bad is None:
            break
        lines.pop(bad)
    return len(lines) + 1


def detect(path, out_prefix):
    im = Image.open(path).convert('L')
    img = np.array(im)
    H, W = img.shape
    # 罫線カウント用: 真の黒のみ(暗灰色の塗りセル fill≈70 を含めない)
    dark = img < 60

    # セル断片 = 黒枠で囲まれた白い内部領域(数字で分割されていることもある)
    # strong: 数字がしっかり入っている断片(島の種になる)
    # weak:   「1」など暗画素が少ない断片(隣接する島にのみ吸着)
    # gray:   灰色塗りつぶしセル(番号印字あり。島の端に現れる。吸着のみ)
    white = img > 230
    lab, n = ndimage.label(white)
    objs = ndimage.find_objects(lab)
    frags = []
    weak = []
    for i, sl in enumerate(objs):
        if sl is None:
            continue
        h = sl[0].stop - sl[0].start
        w = sl[1].stop - sl[1].start
        if FRAG_H[0] <= h <= FRAG_H[1]:
            region = img[sl]
            dr = (region < 120).mean()
            if FRAG_W[0] <= w <= FRAG_W[1]:
                if 0.10 <= dr <= 0.55:
                    frags.append((sl[1].start, sl[0].start, w, h))
                elif 0.015 <= dr < 0.10:
                    weak.append((sl[1].start, sl[0].start, w, h))
            elif FRAG_W[1] < w <= 80 and 0.015 <= dr <= 0.55:
                # セル間仕切りが細く左右の白領域が融合したペア(吸着のみ)
                weak.append((sl[1].start, sl[0].start, w, h))

    gray_mask = (img >= 55) & (img <= 110)
    glab, gn = ndimage.label(gray_mask)
    gobjs = ndimage.find_objects(glab)
    for i, sl in enumerate(gobjs):
        if sl is None:
            continue
        h = sl[0].stop - sl[0].start
        w = sl[1].stop - sl[1].start
        if FRAG_W[0] <= w <= FRAG_W[1] and FRAG_H[0] <= h <= FRAG_H[1]:
            region = img[sl]
            dr = (region < 40).mean()
            if 0.015 <= dr <= 0.55:
                weak.append((sl[1].start, sl[0].start, w, h))
    if not frags:
        print('no cells found')
        return

    med_w = int(np.median([c[2] for c in frags]))
    med_h = int(np.median([c[3] for c in frags]))

    # 島クラスタリング: 断片矩形を少しだけ膨張させてつながった塊をまとめる
    mask = np.zeros((H, W), bool)
    gx, gy = 5, 5
    for x, y, w, h in frags:
        mask[max(0, y - gy):min(H, y + h + gy), max(0, x - gx):min(W, x + w + gx)] = True
    ilab, ni = ndimage.label(mask)

    # weak断片は、膨張bboxが既存の島に重なる場合のみ取り込む
    # (グレーセルが連なる場合もあるので、変化がなくなるまで繰り返す)
    strong_count = len(frags)
    pending = list(weak)
    changed = True
    while changed and pending:
        changed = False
        rest = []
        for x, y, w, h in pending:
            y0, y1 = max(0, y - gy - 4), min(H, y + h + gy + 4)
            x0, x1 = max(0, x - gx - 4), min(W, x + w + gx + 4)
            ids = np.unique(ilab[y0:y1, x0:x1])
            ids = ids[ids > 0]
            if len(ids) == 1:
                frags.append((x, y, w, h))
                ilab[max(0, y):y + h, max(0, x):x + w] = ids[0]
                changed = True
            else:
                rest.append((x, y, w, h))
        pending = rest

    islands = []
    arr = np.array([(x + w / 2, y + h / 2) for x, y, w, h in frags])
    fid = ilab[arr[:, 1].astype(int), arr[:, 0].astype(int)]
    for i in range(1, ni + 1):
        idx = np.where(fid == i)[0]
        if len(idx) < 1:
            continue
        xs = [frags[j][0] for j in idx]
        ys = [frags[j][1] for j in idx]
        x2 = [frags[j][0] + frags[j][2] for j in idx]
        y2 = [frags[j][1] + frags[j][3] for j in idx]
        ex0, ey0, ex1, ey1 = min(xs), min(ys), max(x2), max(y2)
        bx, by = ex0 - 2, ey0 - 2
        bw, bh = ex1 - bx + 2, ey1 - by + 2
        # 罫線カウントは枠線を含まない内部bboxで行う
        sub = dark[ey0:ey1, ex0:ex1]
        rows = count_lines(sub, axis=1)   # 横罫線 → 行数
        cols = count_lines(sub, axis=0)   # 縦罫線 → 列数
        islands.append({
            'x': int(bx), 'y': int(by), 'w': int(bw), 'h': int(bh),
            'rows': rows, 'cols': cols, 'cells': rows * cols, 'frags': len(idx),
        })

    islands.sort(key=lambda b: (b['x'], b['y']))
    with open(out_prefix + '_islands.json', 'w') as f:
        json.dump({'img_w': W, 'img_h': H, 'cell_w': med_w, 'cell_h': med_h,
                   'islands': islands}, f, ensure_ascii=False, indent=1)

    dbg = Image.open(path).convert('RGB')
    dr = ImageDraw.Draw(dbg)
    for i, b in enumerate(islands):
        color = (255, 0, 0) if b['cols'] == 2 else (0, 128, 255)
        dr.rectangle([b['x'], b['y'], b['x'] + b['w'], b['y'] + b['h']], outline=color, width=3)
        dr.text((b['x'] + 2, b['y'] + 2), f"#{i} {b['rows']}x{b['cols']}", fill=(0, 160, 0))
    dbg.save(out_prefix + '_debug.png')
    print(f'frags={len(frags)} med_cell={med_w}x{med_h} islands={len(islands)}')


if __name__ == '__main__':
    detect(sys.argv[1], sys.argv[2])
