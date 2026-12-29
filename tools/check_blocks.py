#!/usr/bin/env python
"""blocks.json を地図の画像と照合し、枠の抜け・番号の誤り・ズレの疑いを一覧にする。

使い方: python check_blocks.py <blocks.json> <地図のディレクトリ> [<islands.json のディレクトリ>]

島の一覧(detect_blocks.py の <map_id>_islands.json)を渡すと、どの枠にも入っていない島も調べる。
出るのは「疑い」なので、1件ずつ地図を拡大して確かめる。番号そのものが印字と合うかは調べられない。
"""
import collections
import json
import statistics
import sys

import numpy as np
from PIL import Image


def numbers(b):
    """枠が持つ番号。2列の島は、範囲の両端から段数ずつ(web/app.js の blockHasNum と同じ)。"""
    r = b['rows'] or -(-(b['nto'] - b['nfrom'] + 1) // 2)
    return [n for n in range(b['nfrom'], b['nto'] + 1) if n < b['nfrom'] + r or n > b['nto'] - r]


def ranges(ns):
    out = []
    for n in sorted(ns):
        if out and out[-1][1] == n - 1:
            out[-1][1] = n
        else:
            out.append([n, n])
    return ', '.join(f'{a}' if a == b else f'{a}-{b}' for a, b in out)


def main(blocks_path, maps, islands_dir=None):
    blocks = json.load(open(blocks_path))
    by_map = collections.defaultdict(list)
    for b in blocks:
        by_map[b['map_id']].append(b)
    for map_id, bs in by_map.items():
        img = np.asarray(Image.open(f'{maps}/{map_id}.png').convert('L'))
        H, W = img.shape
        names = collections.defaultdict(list)
        for b in bs:
            names[b['block']] += numbers(b)
        print(f'== {map_id}: {len(bs)}枠 {sum(map(len, names.values()))}机 {len(names)}ブロック')

        for name, ns in names.items():
            lost = set(range(1, max(ns) + 1)) - set(ns)
            twice = [n for n, c in collections.Counter(ns).items() if c > 1]
            if lost:
                print(f'  欠番: {name} {ranges(lost)}')
            if twice:
                print(f'  番号の重複: {name} {ranges(twice)}')

        # 机1本の長さと奥行きが、同じ種類の枠の中央値から外れていないか
        sizes = collections.defaultdict(list)
        lines = bad = 0
        for b in bs:
            if b['orient'] == 'd':
                continue  # 斜めの帯は罫線と平行でないので、目で確かめる
            x, y, w, h = b['x'] * W, b['y'] * H, b['w'] * W, b['h'] * H
            one = len(numbers(b)) <= (b['rows'] or 1)
            dark = img < 170
            if b['orient'] == 'h':
                x, y, w, h, dark = y, x, h, w, dark.T
            rows = b['rows'] or len(numbers(b)) // 2
            sizes[one].append((h / rows, w / (1 if one else 2), b))
            # 机の境目が、印刷された線の上にあるか
            for i in range(rows + 1):
                c, lo, hi = int(y + h * i / rows), int(x + w * .1), int(x + w * .9)
                near = [abs(k) for k in range(-9, 10) if 0 <= c + k < len(dark) and dark[c + k, lo:hi].mean() > .6]
                lines += 1
                if not near or min(near) > 3:
                    bad += 1
                    print(f"  線とのズレ: {b['block']}{b['nfrom']}-{b['nto']} の境目{i} ({f'{min(near)}px' if near else '9px以内に線なし'})")
        print(f'  机の境目 {lines}か所中 {bad}か所が線から3px超')
        for one, v in sizes.items():
            ml, md = (statistics.median(s[k] for s in v) for k in (0, 1))
            for length, depth, b in v:
                if abs(length - ml) > 2 or abs(depth - md) > 2:
                    print(f"  机の大きさ: {b['block']}{b['nfrom']}-{b['nto']} {length:.1f}x{depth:.1f}px(中央値 {ml:.1f}x{md:.1f})")

        # 記号やイラストも島として検出されるので、2机以上か、机1本と同じ大きさのものに絞る
        if islands_dir:
            desk = [statistics.median(s[k] for v in sizes.values() for s in v) for k in (0, 1)]
            for i in json.load(open(f'{islands_dir}/{map_id}_islands.json'))['islands']:
                cx, cy = (i['x'] + i['w'] / 2) / W, (i['y'] + i['h'] / 2) / H
                fits = any(abs(i['w'] - a) <= 4 and abs(i['h'] - b) <= 4 for a, b in (desk, desk[::-1]))
                if (i['cells'] >= 2 or fits) and not any(b['x'] <= cx <= b['x'] + b['w'] and b['y'] <= cy <= b['y'] + b['h'] for b in bs):
                    print(f"  枠に入っていない島: x={i['x']} y={i['y']} {i['w']}x{i['h']}px {i['rows']}段{i['cols']}列")


if __name__ == '__main__':
    main(*sys.argv[1:])
