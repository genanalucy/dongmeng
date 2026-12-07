#!/usr/bin/env python3
"""按 MEASURE.md 的方法量元素包围盒，单位是 393 画板的 pt。文字光栅允许超出 0.5。"""
import importlib.util
import math
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("diff", ROOT / "scripts/ci-diff-screenshots.py")
diff = importlib.util.module_from_spec(spec)
spec.loader.exec_module(diff)

S = 3
PAGE = (0x15, 0x15, 0x15)
DIAL = (0x1F, 0x1F, 0x1E)
SLOT = (0x1B, 0x1B, 0x1A)
KEY = (0x2A, 0x2A, 0x29)


BPP = 4


def rgb(rows, x, y):
    i = x * BPP
    p = rows[y]
    return p[i], p[i + 1], p[i + 2]


def lum(p):
    return (p[0] * 54 + p[1] * 183 + p[2] * 19) >> 8


def near(p, col, tol):
    return max(abs(p[0] - col[0]), abs(p[1] - col[1]), abs(p[2] - col[2])) <= tol


def bbox_of(rows, w, h, x0, y0, x1, y1, pred, largest=False):
    x0, y0 = max(0, int(x0)), max(0, int(y0))
    x1, y1 = min(w, int(x1)), min(h, int(y1))
    hits = []
    for y in range(y0, y1):
        for x in range(x0, x1):
            if pred(rgb(rows, x, y)):
                hits.append((x, y))
    if len(hits) < 8:
        return None
    if largest:
        seen = set()
        best = None
        for x, y in hits:
            if (x, y) in seen:
                continue
            stack = [(x, y)]
            seen.add((x, y))
            comp = []
            while stack:
                cx, cy = stack.pop()
                comp.append((cx, cy))
                for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
                    nx, ny = cx + dx, cy + dy
                    if x0 <= nx < x1 and y0 <= ny < y1 and (nx, ny) not in seen and pred(rgb(rows, nx, ny)):
                        seen.add((nx, ny))
                        stack.append((nx, ny))
            if best is None or len(comp) > len(best):
                best = comp
        hits = best or []
    xs = [p[0] for p in hits]
    ys = [p[1] for p in hits]
    return min(xs), min(ys), max(xs) - min(xs) + 1, max(ys) - min(ys) + 1


def pt(box):
    if box is None:
        return None
    return tuple(v / S for v in box)


def sample_color(rows, box):
    if box is None:
        return None
    x, y, w, h = box
    best = None
    best_l = -1
    for yy in range(y, y + h, max(1, h // 5)):
        for xx in range(x, x + w, max(1, w // 5)):
            p = rgb(rows, xx, yy)
            if lum(p) > best_l:
                best_l = lum(p)
                best = p
    return best


def fit_circle(points):
    n = len(points)
    if n < 6:
        return None
    sx = sy = sxx = syy = sxy = sxz = syz = 0.0
    for x, y in points:
        z = x * x + y * y
        sx += x
        sy += y
        sxx += x * x
        syy += y * y
        sxy += x * y
        sxz += x * z
        syz += y * z
    # 解 2a, 2b, c
    def det(a11, a12, a13, a21, a22, a23, a31, a32, a33):
        return (a11 * (a22 * a33 - a23 * a32)
                - a12 * (a21 * a33 - a23 * a31)
                + a13 * (a21 * a32 - a22 * a31))

    a11, a12, a13 = sxx, sxy, sx
    a21, a22, a23 = sxy, syy, sy
    a31, a32, a33 = sx, sy, n
    sz = sum(x * x + y * y for x, y in points)
    d = det(sxx, sxy, sx, sxy, syy, sy, sx, sy, n)
    if abs(d) < 1e-6:
        return None
    A = det(sxz, sxy, sx, syz, syy, sy, sz, sy, n) / d
    B = det(sxx, sxz, sx, sxy, syz, sy, sx, sz, n) / d
    C = det(sxx, sxy, sxz, sxy, syy, syz, sx, sy, sz) / d
    cx, cy = A / 2, B / 2
    r2 = cx * cx + cy * cy + C
    if r2 <= 0:
        return None
    return cx / S, cy / S, math.sqrt(r2) / S


def edge_cols(rows, h, color, tol, cols, y0, y1):
    pts = []
    y0, y1 = int(y0 * S), int(y1 * S)
    for x in cols:
        X = int(round(x * S))
        run = 0
        for y in range(y0, min(h, y1)):
            if near(rgb(rows, X, y), color, tol):
                run += 1
                if run == 6:
                    pts.append((X, y - 5))
                    break
            else:
                run = 0
    return pts


def edge_rows(rows, w, color, tol, ys, x0, forward=True):
    pts = []
    for y in ys:
        Y = int(round(y * S))
        xs = range(int(x0 * S), w) if forward else range(w - 1, int(x0 * S), -1)
        run = 0
        for x in xs:
            if near(rgb(rows, x, Y), color, tol):
                run += 1
                if run == 6:
                    pts.append((x - 5 if forward else x + 5, Y))
                    break
            else:
                run = 0
    return pts


def measure(rows, w, h):
    out = {}

    def el(name, box, pred, largest=False):
        x, y, bw, bh = box
        found = bbox_of(rows, w, h, x * S, y * S, (x + bw) * S, (y + bh) * S, pred, largest)
        out[name] = pt(found)

    el("menu button", (8, 72, 90, 80), lambda p: lum(p) > 0x30, True)
    el("menu icon", (30, 93, 36, 36), lambda p: lum(p) > 0x80)
    el("logo", (35, 295, 65, 55), lambda p: lum(p) > 0x70)
    el("greeting", (100, 285, 270, 70), lambda p: lum(p) > 0x60)
    el("letter chip", (178, 610, 38, 30), lambda p: near(p, (0xC3, 0xC2, 0xB7), 40), True)
    el("letter X", (156, 616, 25, 26), lambda p: max(abs(p[i] - DIAL[i]) for i in range(3)) > 10)
    el("letter W", (126, 622, 27, 28), lambda p: max(abs(p[i] - DIAL[i]) for i in range(3)) > 10)
    el("letter V", (100, 632, 25, 28), lambda p: max(abs(p[i] - DIAL[i]) for i in range(3)) > 8)
    el("letter Z", (214, 616, 26, 26), lambda p: max(abs(p[i] - DIAL[i]) for i in range(3)) > 10)
    el("CHN", (22, 676, 52, 46), lambda p: lum(p) > 0x60)
    el("USA", (320, 676, 54, 46), lambda p: lum(p) > 0x60)
    el("swap", (183, 683, 30, 24), lambda p: lum(p) > 0x60)
    el("broadcast outer", (66, 676, 92, 92), lambda p: lum(p) >= 37, True)
    el("broadcast icon", (97, 708, 30, 28), lambda p: lum(p) > 0x70)
    el("face outer", (236, 676, 92, 92), lambda p: lum(p) >= 37, True)
    el("face icon", (266, 707, 31, 29), lambda p: lum(p) > 0x70)
    el("record well", (4, 764, 82, 78), lambda p: near(p, KEY, 3), True)
    el("record dot", (25, 782, 39, 38), lambda p: p[0] > 180 and p[0] - p[2] > 60, True)
    el("record fill", (25, 782, 39, 38), lambda p: near(p, (0xFF, 0xA2, 0x7D), 8), True)
    el("folder well", (306, 764, 86, 78), lambda p: near(p, KEY, 3), True)
    el("folder icon", (336, 788, 26, 26), lambda p: lum(p) > 0x70)

    circles = {}
    pts = edge_cols(rows, h, DIAL, 3, range(110, 290, 6), 570, 640)
    pts += edge_rows(rows, w, DIAL, 3, range(600, 690, 6), 0)
    circles["dial bg"] = fit_circle(pts)
    pts = [p for p in edge_cols(rows, h, SLOT, 3, range(90, 300, 6), 640, 700) if not (180 * S < p[0] < 215 * S)]
    circles["slot outer"] = fit_circle(pts)
    pts = edge_cols(rows, h, DIAL, 3, [c for c in range(150, 246, 3) if not 185 < c < 210], 690, 790)
    circles["slot inner"] = fit_circle(pts)

    def notch(side):
        pts = []
        xs = range(2, 60, 3) if side == "L" else range(334, 391, 3)
        y0, y1 = int(745 * S), int(767 * S)
        for x in xs:
            X = int(round(x * S))
            run = 0
            for y in range(y0, y1):
                if near(rgb(rows, X, y), SLOT, 2):
                    run += 1
                    if run == 6:
                        pts.append((X, y - 5))
                        break
                else:
                    run = 0
        return fit_circle(pts)

    circles["notch L"] = notch("L")
    circles["notch R"] = notch("R")
    return out, circles


def measure_dial(rows, w, h):
    """转盘打开时多出来的元素：指针、语言名角度、选中胶囊。"""
    out = {}
    orange = lambda p: p[0] > 180 and p[0] - p[2] > 80 and p[1] < 180
    out["pointer"] = pt(bbox_of(rows, w, h, 170 * S, 560 * S, 230 * S, 620 * S, orange))
    white = lambda p: p[0] > 220 and p[1] > 220 and p[2] > 210
    out["usa pill"] = pt(bbox_of(rows, w, h, 300 * S, 660 * S, 393 * S, 740 * S, white, True))
    name = lambda p: near(p, (0x97, 0x95, 0x8D), 22)
    cx0, cy0 = 196.5 * S, 822.0 * S
    hits = []
    for y in range(int(530 * S), int(670 * S)):
        for x in range(0, min(w, int(393 * S))):
            dx, dy = x - cx0, cy0 - y
            radius = math.hypot(dx, dy)
            if 245 * S <= radius <= 280 * S and name(rgb(rows, x, y)):
                hits.append((x, y))
    parent = {}

    def find(p):
        while parent[p] != p:
            parent[p] = parent[parent[p]]
            p = parent[p]
        return p

    for p in hits:
        parent[p] = p
    lookup = set(hits)
    for x, y in hits:
        for dy in range(-14, 15):
            for dx in range(-14, 15):
                q = (x + dx, y + dy)
                if q in lookup:
                    a, b = find((x, y)), find(q)
                    if a != b:
                        parent[a] = b
    groups = {}
    for p in hits:
        groups.setdefault(find(p), []).append(p)
    labels = []
    for comp in groups.values():
        if len(comp) < 40:
            continue
        xs = [p[0] for p in comp]
        ys = [p[1] for p in comp]
        cx = sum(xs) / len(xs)
        cy = sum(ys) / len(ys)
        ang = math.degrees(math.atan2(cx - cx0, cy0 - cy))
        box = (min(xs) / S, min(ys) / S, (max(xs) - min(xs) + 1) / S, (max(ys) - min(ys) + 1) / S)
        labels.append((ang, box))
    labels.sort()
    for ang, box in labels:
        out[f"label {ang:+.2f}°"] = box
    return out


def main():
    global BPP
    shot = Path(sys.argv[1]) if len(sys.argv) > 1 else ROOT / "screenshots/main.png"
    ref = Path(sys.argv[2]) if len(sys.argv) > 2 else ROOT / "DesignRefs/466-31136@3x.png"
    sw, sh, sbpp, srows = diff.load_png(shot)
    rw, rh, rbpp, rrows = diff.load_png(ref)
    BPP = sbpp
    app, app_c = measure(srows, sw, sh)
    BPP = rbpp
    fig, fig_c = measure(rrows, rw, rh)
    lines = ["| 元素 | Figma | App | Δ |", "|---|---|---|---|"]
    worst = 0.0
    for name in fig:
        lines.append(_row(name, fig[name], app[name]))
        worst = max(worst, _delta(fig[name], app[name]))
    for name in fig_c:
        lines.append(_row(name, _fmt_c(fig_c[name]), _fmt_c(app_c[name]), circle=True))
    dial_shot = ROOT / "screenshots/main-dial.png"
    dial_ref = ROOT / "DesignRefs/21-15142-aligned@3x.png"
    if dial_shot.exists() and dial_ref.exists():
        dw, dh, dbpp, drows = diff.load_png(dial_shot)
        fw, fh, fbpp, frows = diff.load_png(dial_ref)
        BPP = dbpp
        dapp = measure_dial(drows, dw, dh)
        BPP = fbpp
        dfig = measure_dial(frows, fw, fh)
        lines.append("")
        lines.append("| 转盘打开 | Figma | App | Δ |")
        lines.append("|---|---|---|---|")
        names = list(dict.fromkeys(list(dfig) + list(dapp)))
        for name in names:
            lines.append(_row(name, dfig.get(name), dapp.get(name)))
            worst = max(worst, _delta(dfig.get(name), dapp.get(name)))
    text = "\n".join(lines) + "\n"
    out = ROOT / "screenshots/measure-report.txt"
    out.parent.mkdir(exist_ok=True)
    out.write_text(text, encoding="utf-8")
    print(text)
    print(f"最大偏差 {worst:.2f} pt")


def _load(path):
    return diff.load_png(path)


def _fmt(box):
    if not box:
        return "—"
    return "%.2f, %.2f, %.2f×%.2f" % box


def _fmt_c(c):
    if not c:
        return "—"
    return "c(%.2f, %.2f) r%.2f" % c


def _delta(a, b):
    if not a or not b:
        return 99
    acx, acy = a[0] + a[2] / 2, a[1] + a[3] / 2
    bcx, bcy = b[0] + b[2] / 2, b[1] + b[3] / 2
    return max(abs(acx - bcx), abs(acy - bcy), abs(a[2] - b[2]), abs(a[3] - b[3]))


def _row(name, f, a, circle=False):
    if circle:
        return f"| {name} | {f} | {a} | |"
    mark = ""
    d = _delta(f, a)
    if d > 0.5:
        mark = f" **{d:.2f}**"
    elif f and a:
        mark = f" {d:.2f}"
    return f"| {name} | {_fmt(f)} | {_fmt(a)} |{mark} |"


if __name__ == "__main__":
    main()
