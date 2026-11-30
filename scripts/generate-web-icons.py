#!/usr/bin/env python3
"""Generate full-bleed web/PWA icons for the Tailnet portal from the desktop app icon.

The desktop icon is a rounded plate with transparent corners. Home-screen icons
must be opaque squares (iOS fills transparency with black and applies its own
mask), so this script rebuilds the plate's vertical gradient as a full-bleed
background and lays the tile grid from the original icon on top of it.

Usage: python3 scripts/generate-web-icons.py   (requires Pillow)
"""

from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter

ROOT = Path(__file__).resolve().parent.parent
SOURCE = ROOT / "src-wails/build/appicon.png"
OUT = ROOT / "src-wails/webicons"

# Geometry of the 1024px source icon.
GRID_CENTER = (513.5, 524.0)  # center of the 2x2 tile grid
GRID_SIZE = 568  # width/height of the tile grid
SAMPLE_X = 120  # plate column left of the grid, used to sample the gradient
PLATE_TOP, PLATE_BOTTOM = 140, 900  # rows where the plate is flat (no rim shading)
CONTENT = (150, 160, 877, 885)  # plate interior that contains the grid with margin
FEATHER = 36


def gradient_row(src: Image.Image, y: float) -> tuple[int, int, int]:
    y = int(min(max(y, PLATE_TOP), PLATE_BOTTOM))
    return src.getpixel((SAMPLE_X, y))[:3]


def render(src: Image.Image, grid_ratio: float, size: int) -> Image.Image:
    side = GRID_SIZE / grid_ratio  # canvas side in source pixels
    left = GRID_CENTER[0] - side / 2
    top = GRID_CENTER[1] - side / 2
    canvas_px = round(side)

    background = Image.new("RGB", (canvas_px, canvas_px))
    draw = ImageDraw.Draw(background)
    for row in range(canvas_px):
        draw.line([(0, row), (canvas_px, row)], fill=gradient_row(src, top + row))

    content = src.crop(CONTENT).convert("RGB")
    mask = Image.new("L", content.size, 0)
    ImageDraw.Draw(mask).rectangle(
        (FEATHER, FEATHER, content.width - FEATHER, content.height - FEATHER), fill=255
    )
    mask = mask.filter(ImageFilter.GaussianBlur(FEATHER / 2))
    background.paste(content, (round(CONTENT[0] - left), round(CONTENT[1] - top)), mask)
    return background.resize((size, size), Image.Resampling.LANCZOS)


def main() -> None:
    src = Image.open(SOURCE).convert("RGBA")
    OUT.mkdir(exist_ok=True)
    targets = {
        # Same tile proportion as the desktop icon.
        "apple-touch-icon.png": (0.595, 180),
        "icon-192.png": (0.595, 192),
        "icon-512.png": (0.595, 512),
        # Android adaptive masks may crop to a circle of 80%; keep the grid inside it.
        "icon-maskable-512.png": (0.5, 512),
    }
    for name, (ratio, size) in targets.items():
        render(src, ratio, size).save(OUT / name, optimize=True)
        print(OUT / name)
    render(src, 0.595, 32).save(OUT / "favicon-32.png", optimize=True)
    print(OUT / "favicon-32.png")


if __name__ == "__main__":
    main()
