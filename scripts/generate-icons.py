#!/usr/bin/env python3
"""Generate crisp anti-aliased PNG app icons for Synology DSM 7 SPK using stdlib only."""
import math
import os
import struct
import zlib

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT_UI = os.path.join(ROOT, "spk", "package", "ui", "images")
os.makedirs(OUT_UI, exist_ok=True)


def write_png(path, size, pixels):
    raw = bytearray()
    for y in range(size):
        raw.append(0)
        row = pixels[y * size * 4 : (y + 1) * size * 4]
        raw.extend(row)

    def chunk(tag, data):
        crc = zlib.crc32(tag + data) & 0xFFFFFFFF
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(bytes(raw), 9)) + chunk(b"IEND", b"")
    with open(path, "wb") as f:
        f.write(png)


def clamp(v, lo=0.0, hi=1.0):
    return max(lo, min(hi, v))


def blend(dst, src):
    sa = src[3]
    da = dst[3]
    oa = sa + da * (1.0 - sa)
    if oa <= 1e-6:
        return (0.0, 0.0, 0.0, 0.0)
    r = (src[0] * sa + dst[0] * da * (1.0 - sa)) / oa
    g = (src[1] * sa + dst[1] * da * (1.0 - sa)) / oa
    b = (src[2] * sa + dst[2] * da * (1.0 - sa)) / oa
    return (r, g, b, oa)


def rounded_rect_sdf(x, y, cx, cy, hw, hh, r):
    dx = abs(x - cx) - hw + r
    dy = abs(y - cy) - hh + r
    return math.hypot(max(dx, 0.0), max(dy, 0.0)) + min(max(dx, dy), 0.0) - r


def dist_segment(px, py, ax, ay, bx, by):
    vx, vy = bx - ax, by - ay
    wx, wy = px - ax, py - ay
    c1 = vx * wx + vy * wy
    if c1 <= 0:
        return math.hypot(px - ax, py - ay)
    c2 = vx * vx + vy * vy
    if c2 <= c1:
        return math.hypot(px - bx, py - by)
    t = c1 / c2
    return math.hypot(px - (ax + t * vx), py - (ay + t * vy))


def sample_icon(u, v):
    # u, v in [0, 1]
    col = (0.0, 0.0, 0.0, 0.0)

    # Rounded square Synology blue background with subtle gradient
    sd = rounded_rect_sdf(u, v, 0.5, 0.5, 0.46, 0.46, 0.21)
    bg_a = clamp(0.5 - sd * 64.0)
    if bg_a > 0:
        t = clamp(v * 0.85 + u * 0.15)
        r = 0.05 + 0.02 * (1.0 - t)
        g = 0.34 + 0.21 * (1.0 - t)
        b = 0.68 + 0.20 * (1.0 - t)
        col = blend(col, (r, g, b, bg_a))

    # Subtle top shine
    if bg_a > 0 and v < 0.48:
        shine = (1.0 - v / 0.48) * 0.10 * bg_a
        col = blend(col, (1.0, 1.0, 1.0, shine))

    # SQL Database cylinder stack (white)
    def ellipse_a(cx, cy, rx, ry):
        d = math.hypot((u - cx) / rx, (v - cy) / ry) - 1.0
        return clamp(0.5 - d * 24.0)

    # Cylinder body
    if 0.24 <= u <= 0.72 and 0.27 <= v <= 0.69:
        body_a = clamp(min(u - 0.24, 0.72 - u) * 60.0)
        # Slightly darker side shade
        shade = 0.88 + 0.12 * math.sin((u - 0.24) / 0.48 * math.pi)
        col = blend(col, (0.94 * shade, 0.97 * shade, 1.0 * shade, body_a * 0.96))

    # Bottom cap
    col = blend(col, (0.92, 0.96, 1.0, ellipse_a(0.48, 0.69, 0.24, 0.075)))

    # Blue separator arcs for stacked SQL discs
    for cy in (0.41, 0.55):
        d = abs(math.hypot((u - 0.48) / 0.24, (v - cy) / 0.075) - 1.0)
        if v >= cy:
            arc_a = clamp(1.0 - d * 18.0) * 0.85
            col = blend(col, (0.06, 0.36, 0.72, arc_a))

    # Top cap bright white
    col = blend(col, (1.0, 1.0, 1.0, ellipse_a(0.48, 0.27, 0.24, 0.075)))
    # Top cap inner ring
    d_inner = abs(math.hypot((u - 0.48) / 0.18, (v - 0.27) / 0.045) - 1.0)
    col = blend(col, (0.12, 0.48, 0.86, clamp(1.0 - d_inner * 12.0) * 0.55))

    # Green backup badge + white checkmark (bottom-right)
    cx, cy, rad = 0.71, 0.71, 0.19
    cd = math.hypot(u - cx, v - cy)
    # White halo
    col = blend(col, (1.0, 1.0, 1.0, clamp((rad + 0.032 - cd) * 55.0)))
    # Green circle
    col = blend(col, (0.09, 0.64, 0.29, clamp((rad - cd) * 55.0)))
    # Checkmark
    d1 = dist_segment(u, v, 0.625, 0.715, 0.69, 0.78)
    d2 = dist_segment(u, v, 0.69, 0.78, 0.80, 0.64)
    chk_a = clamp((0.030 - min(d1, d2)) * 75.0)
    col = blend(col, (1.0, 1.0, 1.0, chk_a))

    return col


def render(size):
    pixels = bytearray(size * size * 4)
    ss = 2 if size <= 72 else 1
    for y in range(size):
        for x in range(size):
            r = g = b = a = 0.0
            for sy in range(ss):
                for sx in range(ss):
                    u = (x + (sx + 0.5) / ss) / size
                    v = (y + (sy + 0.5) / ss) / size
                    pr, pg, pb, pa = sample_icon(u, v)
                    r += pr
                    g += pg
                    b += pb
                    a += pa
            n = float(ss * ss)
            idx = (y * size + x) * 4
            pixels[idx] = int(clamp(r / n) * 255 + 0.5)
            pixels[idx + 1] = int(clamp(g / n) * 255 + 0.5)
            pixels[idx + 2] = int(clamp(b / n) * 255 + 0.5)
            pixels[idx + 3] = int(clamp(a / n) * 255 + 0.5)
    return pixels


def main():
    sizes = [16, 24, 32, 48, 64, 72, 256]
    for sz in sizes:
        px = render(sz)
        out = os.path.join(OUT_UI, f"synosqlbackup-{sz}.png")
        write_png(out, sz, px)
        if sz == 72:
            write_png(os.path.join(ROOT, "spk", "PACKAGE_ICON.PNG"), sz, px)
        elif sz == 256:
            write_png(os.path.join(ROOT, "spk", "PACKAGE_ICON_256.PNG"), sz, px)
    print(f"Generated icons in {OUT_UI} and spk/PACKAGE_ICON*.PNG")


if __name__ == "__main__":
    main()
