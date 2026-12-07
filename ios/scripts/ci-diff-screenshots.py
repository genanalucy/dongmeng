#!/usr/bin/env python3
"""CI 截图对 Figma 3× 参考图，输出差异图和超过 2pt 的区域。

两边都必须是 1179×2556（3 px/pt），逐像素对齐，不做拉伸；比较前各自按 3×3 平均到 393×852 的 pt 网格。
"""
import struct
import sys
import zlib
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SHOTS = ROOT / "screenshots"
REFS = ROOT / "DesignRefs"


def load_png(path):
    data = Path(path).read_bytes()
    pos = 8
    idat = b""
    w = h = color = None
    while pos < len(data):
        length, typ = struct.unpack(">I4s", data[pos:pos + 8])
        chunk = data[pos + 8:pos + 8 + length]
        pos += 12 + length
        if typ == b"IHDR":
            w, h, _bit, color, _c, _f, _i = struct.unpack(">IIBBBBB", chunk)
        elif typ == b"IDAT":
            idat += chunk
        elif typ == b"IEND":
            break
    raw = zlib.decompress(idat)
    bpp = {2: 3, 6: 4}[color]
    stride = w * bpp
    rows = []
    i = 0
    prev = bytearray(stride)

    def paeth(a, b, c):
        p = a + b - c
        pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
        return a if pa <= pb and pa <= pc else (b if pb <= pc else c)

    for _y in range(h):
        filt = raw[i]
        i += 1
        row = bytearray(raw[i:i + stride])
        i += stride
        if filt == 1:
            for x in range(stride):
                row[x] = (row[x] + (row[x - bpp] if x >= bpp else 0)) & 255
        elif filt == 2:
            for x in range(stride):
                row[x] = (row[x] + prev[x]) & 255
        elif filt == 3:
            for x in range(stride):
                left = row[x - bpp] if x >= bpp else 0
                row[x] = (row[x] + ((left + prev[x]) // 2)) & 255
        elif filt == 4:
            for x in range(stride):
                a = row[x - bpp] if x >= bpp else 0
                b = prev[x]
                c = prev[x - bpp] if x >= bpp else 0
                row[x] = (row[x] + paeth(a, b, c)) & 255
        rows.append(row)
        prev = row
    return w, h, bpp, rows


def pix(rows, bpp, x, y):
    i = x * bpp
    return rows[y][i:i + 3]


def save_png(path, w, h, rgba):
    def chunk(tag, payload):
        return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", zlib.crc32(tag + payload) & 0xFFFFFFFF)

    raw = bytearray()
    for y in range(h):
        raw.append(0)
        raw += rgba[y * w * 4:(y + 1) * w * 4]
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)
    Path(path).write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(bytes(raw), 9)) + chunk(b"IEND", b""))


def down3(rows, bpp, w, h):
    """1179×2556 的 3× 图按 3×3 平均成 393×852，和尺子量的 pt 对齐。"""
    tw, th = w // 3, h // 3
    out = []
    for y in range(th):
        row = bytearray(tw * 3)
        for x in range(tw):
            acc = [0, 0, 0]
            for dy in range(3):
                for dx in range(3):
                    p = pix(rows, bpp, x * 3 + dx, y * 3 + dy)
                    acc[0] += p[0]
                    acc[1] += p[1]
                    acc[2] += p[2]
            i = x * 3
            row[i] = acc[0] // 9
            row[i + 1] = acc[1] // 9
            row[i + 2] = acc[2] // 9
        out.append(row)
    return tw, th, out, 3


# 单向转盘的选中模式环保持中性色 #C3C2B7，和 Figma 的橙色环只比形状。标志已改回 Figma 橙色，要比颜色。
# 面对面底栏的选中环按 Figma 用 #F9F9F7（DECISIONS 2026-11-27），和参考图同色，连颜色一起比，不再列在这里。
HUE_SHAPE_ONLY = {
    "main": [(74, 678, 78, 82)],
    "main-dial": [(74, 678, 78, 82)],
}

REF_SIZE = (1179, 2556)


def ink(pixel):
    return max(abs(pixel[0] - 21), abs(pixel[1] - 21), abs(pixel[2] - 21)) > 16


def hue_shape_only(name, x, y):
    for rx, ry, rw, rh in HUE_SHAPE_ONLY.get(name, []):
        if rx <= x < rx + rw and ry <= y < ry + rh:
            return True
    return False


def ignored(name, x, y, w, h):
    # Figma 导出在圆角外面垫了 #F5F5F5，模拟器截图的角是界面本身。
    corner = 55
    if y > h - corner and (x < corner or x > w - corner):
        cx = corner if x < w / 2 else w - corner
        if (x - cx) ** 2 + (y - (h - corner)) ** 2 > corner * corner:
            return True
    if name == "main":
        if y < 84 or y > h - 22:
            return True
        if 100 <= x <= 360 and 295 <= y <= 350:
            return True
    elif name == "main-f2f":
        # 状态栏、机框底边；问候语文字随时间变，只比标志和底栏。
        if y < 84 or y > h - 22:
            return True
        if 100 <= x <= 360 and 395 <= y <= 450:
            return True
    else:
        # 转盘对比只看底栏。问候语在 532 和 393 上本来就不在同一高度。
        if y < int(h * 0.58) or y > h - 22:
            return True
    return False


def components(mask, w, h, name):
    seen = set()
    found = []
    for y in range(h):
        for x in range(w):
            if not mask[y * w + x] or (x, y) in seen or ignored(name, x, y, w, h):
                continue
            stack = [(x, y)]
            seen.add((x, y))
            xs, ys, n = [], [], 0
            while stack:
                cx, cy = stack.pop()
                xs.append(cx)
                ys.append(cy)
                n += 1
                for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
                    nx, ny = cx + dx, cy + dy
                    if 0 <= nx < w and 0 <= ny < h and mask[ny * w + nx] and (nx, ny) not in seen and not ignored(name, nx, ny, w, h):
                        seen.add((nx, ny))
                        stack.append((nx, ny))
            bw, bh = max(xs) - min(xs) + 1, max(ys) - min(ys) + 1
            if n >= 20 and (bw > 2 or bh > 2):
                found.append((min(xs), min(ys), bw, bh, n))
    found.sort(key=lambda item: -item[4])
    return found


def compare(name, shot, ref, align_bottom=False):
    sw, sh, sbpp, srows = load_png(shot)
    rw, rh, rbpp, rrows = load_png(ref)
    # 只接受 3×：截图和参考图都是 1179×2556，像素一一对应，不缩放、不拉伸。
    if (sw, sh) != REF_SIZE or (rw, rh) != REF_SIZE:
        raise ValueError(f"尺寸不是 3×（1179×2556）：截图 {sw}×{sh}，参考图 {rw}×{rh}")
    sw, sh, srows, sbpp = down3(srows, sbpp, sw, sh)
    rw, rh, rrows, rbpp = down3(rrows, rbpp, rw, rh)
    height = min(sh, rh)
    width = 393
    mask = bytearray(width * height)
    rgba = bytearray(width * height * 4)
    for y in range(height):
        sy = (sh - height + y) if align_bottom else y
        ry = (rh - height + y) if align_bottom else y
        for x in range(width):
            a = pix(srows, sbpp, x, sy)
            b = pix(rrows, rbpp, x, ry)
            delta = max(abs(a[0] - b[0]), abs(a[1] - b[1]), abs(a[2] - b[2]))
            i = (y * width + x) * 4
            rgba[i:i + 3] = bytes(b)
            rgba[i + 3] = 255
            if hue_shape_only(name, x, y):
                differs = ink(a) != ink(b)
            else:
                differs = delta > 36
            if differs and not ignored(name, x, y, width, height):
                mask[y * width + x] = 1
                rgba[i] = 255
                rgba[i + 1] = min(255, b[1] // 3)
                rgba[i + 2] = min(255, b[2] // 3)
    regions = components(mask, width, height, name)
    out = SHOTS / f"diff-{name}.png"
    save_png(out, width, height, rgba)
    return regions, sw, sh, rw, rh


def main():
    pairs = [
        ("main", SHOTS / "main.png", REFS / "466-31136@3x.png", False),
        ("main-dial", SHOTS / "main-dial.png", REFS / "21-15142-aligned@3x.png", False),
        # 面对面参考图是 Figma 3× 导出图；21:15492 已按 FIGMA-SPEC §8 从 532 对齐到 393 底栏。
        ("main-f2f", SHOTS / "main-f2f.png", REFS / "466-32400@3x.png", False),
        ("main-f2f-dial", SHOTS / "main-f2f-dial.png", REFS / "21-15492-aligned@3x.png", False),
    ]
    lines = []
    for name, shot, ref, align_bottom in pairs:
        if not shot.exists():
            lines.append(f"{name}: 没有截图 {shot.name}")
            continue
        if not ref.exists():
            lines.append(f"{name}: 没有参考图 {ref.name}")
            continue
        try:
            regions, sw, sh, rw, rh = compare(name, shot, ref, align_bottom)
        except ValueError as error:
            lines.append(f"{name}: {error}")
            continue
        lines.append(f"{name}: 截图缩到 {sw}×{sh}，参考图缩到 {rw}×{rh}，超过 2pt 的区域 {len(regions)} 处")
        for x, y, w, h, n in regions[:25]:
            lines.append(f"  ({x},{y}) {w}×{h}px  差异像素 {n}")
        if len(regions) > 25:
            lines.append(f"  … 还有 {len(regions) - 25} 处")
    report = "\n".join(lines) + "\n"
    (SHOTS / "diff-report.txt").write_text(report, encoding="utf-8")
    print(report)
    summary = Path(sys.argv[1]) if len(sys.argv) > 1 else None
    if summary and summary.exists() or (len(sys.argv) > 1):
        path = Path(sys.argv[1])
        with path.open("a", encoding="utf-8") as handle:
            handle.write("### 和 Figma 的像素差\n```\n")
            handle.write(report)
            handle.write("```\n")


if __name__ == "__main__":
    main()
