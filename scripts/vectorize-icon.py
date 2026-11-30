# Trace assets/brand/icon-source.jpg into assets/brand/icon.svg (flat colors).
# vtracer's Python bindings crash on Python 3.14, so run it in a 3.12 container:
#
#   docker run --rm -u $(id -u):$(id -g) -e HOME=/tmp -v "$PWD":/w -w /tmp python:3.12-slim sh -c \
#     'python -m venv /tmp/v && /tmp/v/bin/pip -q install vtracer pillow numpy resvg-py && \
#      /tmp/v/bin/python /w/scripts/vectorize-icon.py /w/assets/brand/icon-source.jpg /w/assets/brand/icon.svg /tmp/compare.png'
#
# web/public/icon.svg is the same file wrapped in <clipPath id="r"><rect width="4096" height="4096" rx="922"/></clipPath>
# <g clip-path="url(#r)"> … </g> for rounded corners.
# Defaults are the settings picked by comparison: 98.65% of pixels within 16/255 of
# the source, 74 KB. Override with env vars WORK, BLUR, MODEK, SPECK, PP, CT, LT, ST.
import io
import os
E=os.environ
WORK=int(E.get("WORK","4096")); BLUR=float(E.get("BLUR","0")); MODEK=int(E.get("MODEK","11")); SPECK=int(E.get("SPECK","40")); PP=int(E.get("PP","0")); CT=int(E.get("CT","60")); LT=float(E.get("LT","10")); ST=int(E.get("ST","60"))
import re
import sys

import resvg_py
import vtracer
from PIL import Image, ImageFilter, ImageChops, ImageStat

SRC, OUT, PREVIEW = sys.argv[1:4]

PALETTE = [
    "#16191E",  # background + all outlines
    "#303539",  # headphone cups / band (dark gray)
    "#5C4A36",  # band side shading
    "#9A7540",  # band brown
    "#F6F2E7",  # cream fur
    "#E4D4BA",  # page / light beige
    "#CEA573",  # tan (ear, face shading)
    "#EAC388",  # light tan
    "#E89523",  # orange
    "#BE6921",  # dark orange
    "#4D2F13",  # deep brown
    "#F1DBB6",  # mouth (warm peach)
]
rgb = [tuple(int(h[i:i + 2], 16) for i in (1, 3, 5)) for h in PALETTE]

src = Image.open(SRC).convert("RGB")
# Kill JPEG noise, then work at 2x so traced curves come out smooth.
work = src.filter(ImageFilter.MedianFilter(5)).resize((WORK, WORK), Image.LANCZOS)
if BLUR: work = work.filter(ImageFilter.GaussianBlur(BLUR))
import numpy as np
a = np.asarray(work, dtype=np.int32)
p = np.asarray(rgb, dtype=np.int32)
idx = ((a[:, :, None, :] - p[None, None, :, :]) ** 2).sum(-1).argmin(-1)
snapped = Image.fromarray(p[idx].astype(np.uint8), "RGB")
# Remove specks left at color boundaries.
snapped = snapped.filter(ImageFilter.ModeFilter(MODEK))

import os
tmp_in = "/tmp/snapped.png"
tmp_out = "/tmp/traced.svg"
snapped.save(tmp_in)
vtracer.convert_image_to_svg_py(
    tmp_in,
    tmp_out,
    colormode="color",
    hierarchical="stacked",
    mode="spline",
    filter_speckle=SPECK,
    color_precision=8,
    layer_difference=8,
    corner_threshold=CT,
    length_threshold=LT,
    max_iterations=10,
    splice_threshold=ST,
    path_precision=PP,
)
svg = open(tmp_out).read()

# Back to a 1024 coordinate space so the file reads naturally.
svg = re.sub(r'<svg[^>]*>', '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d"' % (WORK, WORK) + ' width="1024" height="1024">', svg, count=1)
# Drop vtracer's comment/header line, if any.
svg = re.sub(r"<\?xml[^>]*>\s*", "", svg)
svg = re.sub(r"<!--.*?-->\s*", "", svg, flags=re.S)
open(OUT, "w").write(svg)

png = bytes(resvg_py.svg_to_bytes(svg_string=svg, width=1024, height=1024))
rendered = Image.open(io.BytesIO(png)).convert("RGB")
diff = ImageChops.difference(rendered, src)
mean = sum(ImageStat.Stat(diff).mean) / 3
paths = svg.count("<path")
d=diff.convert("L").histogram(); w16=100*sum(d[:16])/(1024*1024)
print(f"w16={w16:.2f}% paths={paths} size={len(svg)//1024}KB mean_abs_diff={mean:.2f}/255")

side = Image.new("RGB", (2048 + 16, 1024), (128, 128, 128))
side.paste(src, (0, 0))
side.paste(rendered, (1024 + 16, 0))
side.save(PREVIEW)
