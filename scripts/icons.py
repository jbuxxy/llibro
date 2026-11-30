#!/usr/bin/env python3
"""Generate llibro's web icons from assets/brand/icon-source.jpg (1024x1024).

    python3 -I scripts/icons.py

Writes into web/public/:
  icon-192.png, icon-512.png   rounded squircle, transparent corners ("any")
  icon-maskable-512.png        full-bleed, art shrunk into the 80% safe zone
  apple-touch-icon.png         180x180 full square (iOS rounds it itself)
  favicon.ico                  16/32/48, rounded
  logo-64.png                  small mark for the sidebar
"""
import pathlib
import sys

from PIL import Image, ImageDraw

ROOT = pathlib.Path(__file__).resolve().parent.parent
SRC = ROOT / "assets/brand/icon-source.jpg"
OUT = ROOT / "web/public"
CANVAS = (0x16, 0x19, 0x1E)  # --bg-canvas, matches the source background
RADIUS = 0.225  # squircle-ish corner radius, as a fraction of the size


def rounded(img: Image.Image, size: int) -> Image.Image:
    big = size * 4  # draw the mask large, then downsample for smooth corners
    mask = Image.new("L", (big, big), 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, big - 1, big - 1), radius=int(big * RADIUS), fill=255)
    mask = mask.resize((size, size), Image.LANCZOS)
    out = img.resize((size, size), Image.LANCZOS).convert("RGBA")
    out.putalpha(mask)
    return out


def maskable(img: Image.Image, size: int, scale: float = 0.82) -> Image.Image:
    bg = Image.new("RGB", (size, size), CANVAS)
    inner = int(size * scale)
    art = img.resize((inner, inner), Image.LANCZOS)
    off = (size - inner) // 2
    bg.paste(art, (off, off))
    return bg


def main() -> int:
    src = Image.open(SRC).convert("RGB")
    if src.size != (1024, 1024):
        print(f"expected a 1024x1024 source, got {src.size}", file=sys.stderr)
        return 1
    OUT.mkdir(parents=True, exist_ok=True)
    opt = {"optimize": True}
    rounded(src, 192).save(OUT / "icon-192.png", **opt)
    rounded(src, 512).save(OUT / "icon-512.png", **opt)
    rounded(src, 64).save(OUT / "logo-64.png", **opt)
    maskable(src, 512).save(OUT / "icon-maskable-512.png", **opt)
    src.resize((180, 180), Image.LANCZOS).save(OUT / "apple-touch-icon.png", **opt)
    rounded(src, 48).save(OUT / "favicon.ico", sizes=[(16, 16), (32, 32), (48, 48)])
    for f in sorted(OUT.glob("*.png")) + [OUT / "favicon.ico"]:
        print(f"{f.relative_to(ROOT)}  {f.stat().st_size // 1024} KB")
    return 0


if __name__ == "__main__":
    sys.exit(main())
