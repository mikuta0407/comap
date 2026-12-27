#!/usr/bin/env python
"""地図から柱と壁などの塊を読み取り、図形だけの表示に使う scenery.json を作る。

使い方: python detect_scenery.py <calibration.py> <blocks.json> <地図のディレクトリ> <out.json>
"""
import json
import runpy
import sys

import numpy as np
from PIL import Image
from scipy import ndimage

PILLAR = 50  # これより小さい塊は柱とみなす(px)
GRID = 8     # 大きい塊は、この大きさのマス目に粗くして矩形に分ける(px)


def boxes(mask):
    """マス目で粗くした塊を、横長の矩形の集まりにする。"""
    h, w = mask.shape
    gh, gw = -(-h // GRID), -(-w // GRID)
    pad = np.zeros((gh * GRID, gw * GRID))
    pad[:h, :w] = mask
    cells = pad.reshape(gh, GRID, gw, GRID).mean(axis=(1, 3)) >= 0.5
    out, open_ = [], {}
    for y in range(gh + 1):
        runs = set()
        if y < gh:
            edge = np.flatnonzero(np.diff(np.r_[0, cells[y].astype(int), 0]))
            runs = set(zip(edge[::2].tolist(), edge[1::2].tolist()))
        for r in [r for r in open_ if r not in runs]:
            y0 = open_.pop(r)
            out.append((r[0] * GRID, y0 * GRID, min(r[1] * GRID, w), min(y * GRID, h)))
        for r in runs:
            open_.setdefault(r, y)
    return out


def detect(cfg, img, desks):
    H, W = img.shape
    solid = np.ones((9, 9))  # 文字や線を消し、塗りつぶしだけを残す
    outside = img < 100
    inside = np.zeros_like(outside)  # 机の中にある柱。塗りつぶされた机より濃い
    for x, y, w, h in desks:
        s = np.s_[max(0, int(y) - 3):int(y + h) + 4, max(0, int(x) - 3):int(x + w) + 4]
        inside[s] = img[s] < 50
        outside[s] = False
    pillars, walls = [], []
    for dark in (outside, inside):
        x0, y0, x1, y1 = cfg['area']
        keep = np.zeros_like(dark)
        keep[y0:y1, x0:x1] = True
        for a, b, c, d in cfg['skip']:
            keep[b:d, a:c] = False
        if 'outside' in cfg:
            ax, ay, bx, by = cfg['outside']
            yy, xx = np.mgrid[:H, :W]
            keep &= (yy < by) | (xx < ax + (yy - ay) * (bx - ax) / (by - ay) - 40)
        lab, _ = ndimage.label(ndimage.binary_opening(dark & keep, solid))
        for i, s in enumerate(ndimage.find_objects(lab), 1):
            m = lab[s] == i
            h, w = m.shape
            x, y = s[1].start, s[0].start
            if max(w, h) <= PILLAR:
                if min(w, h) >= 9 and m.mean() > 0.7:
                    pillars.append((x, y, x + w, y + h))
            else:
                walls += [(x + a, y + b, x + c, y + d) for a, b, c, d in boxes(m)]

    def norm(rs):
        return [[round(a / W, 4), round(b / H, 4), round((c - a) / W, 4), round((d - b) / H, 4)] for a, b, c, d in rs]
    return {
        'halls': [{'name': n, 'x': round(x / W, 4), 'y': round(y / H, 4)} for n, x, y in cfg['halls']],
        'pillars': norm(pillars), 'walls': norm(walls),
        'lines': [[round(v / (H if k % 2 else W), 4) for k, v in enumerate(ln)] for ln in cfg['lines']],
    }


if __name__ == '__main__':
    calibration, blocks_path, maps, out_path = sys.argv[1:]
    blocks = json.load(open(blocks_path))
    out = {}
    for map_id, cfg in runpy.run_path(calibration)['SCENERY'].items():
        img = np.asarray(Image.open(f'{maps}/{map_id}.png').convert('L'))
        H, W = img.shape
        desks = [(b['x'] * W, b['y'] * H, b['w'] * W, b['h'] * H) for b in blocks if b['map_id'] == map_id and b['orient'] != 'd']
        out[map_id] = detect(cfg, img, desks)
        print(map_id, {k: len(v) for k, v in out[map_id].items()})
    with open(out_path, 'w') as f:
        f.write('{\n' + ',\n'.join(f' {json.dumps(k)}: {json.dumps(v, ensure_ascii=False, separators=(",", ":"))}' for k, v in out.items()) + '\n}\n')
