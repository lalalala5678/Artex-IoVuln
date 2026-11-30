#!/usr/bin/env python3
"""Generate every brand image of Artex-IoVuln from the vector mark and the wordmark.

usage: python3 generate-brand-assets.py [<repository root>]   (needs Pillow)

The mark is drawn here: a chip sending a signal from its free corner. The wordmark is the
product name set in Geist Bold, the interface font, which `npm install` puts under
web/node_modules/geist (SIL Open Font License 1.1). Nothing is derived from another
project's logo. The script reads only the font file and writes:

  web/src/app/favicon.ico      16, 32 and 48 px in the small variant, 64 px in the full one
  web/src/app/icon.png         512 px app icon
  web/src/app/apple-icon.png   180 px, opaque square (iOS applies its own mask)
  web/public/logo-mark.png     512 px, the mark on its tile: what the sidebar shows
  web/public/logo.png          640 px square, the mark above the wordmark: login and setup pages
  images/logo.png             README logo: the mark and the wordmark on one dark plate
  images/logo-mark.svg        the same mark as vectors, for anything else

The tile is dark with a light mark, so it reads on light and dark interfaces alike. Below
about 48 px the pins and the three waves run into each other, so the small variant draws
two waves and thicker strokes.

The README logo carries its own dark plate because the page cannot choose a variant for
it: a colour-scheme query follows the browser, and GitHub's theme need not follow the
browser. A light wordmark would vanish on a dark theme, a dark one on a light theme."""
import math
import os
import struct
import sys

from PIL import Image, ImageChops, ImageDraw, ImageFont

ROOT = os.path.abspath(sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(__file__), "..", ".."))
FONT = os.path.join(ROOT, "web", "node_modules", "geist", "dist", "fonts", "geist-sans", "Geist-Bold.ttf")
LAYOUT = ImageFont.Layout.RAQM if ImageFont.core.HAVE_RAQM else ImageFont.Layout.BASIC   # RAQM keeps the kerning

NAME = "Artex-IoVuln"
HEAD = "Artex-"          # set in the ink colour
TAIL = "IoVuln"          # set in a tint of the accent

TILE_TOP, TILE_BOTTOM = (0x15, 0x1B, 0x24), (0x0A, 0x0D, 0x12)
STRUCTURE = (0xE9, 0xEE, 0xF5)
ACCENT = (0xB7, 0xF5, 0x42)
# The wordmark on a page. Lime itself is unreadable on white, so light pages use a dark tint.
INK = {"light": (0x10, 0x14, 0x18), "dark": STRUCTURE}
TINT = {"light": (0x3F, 0x62, 0x12), "dark": ACCENT}

SUPERSAMPLE = 4         # shapes are drawn 4x the 512 box and reduced once
TILE_RADIUS = 115       # of 512


def mark_shapes(small):
    """The mark inside the 512 x 512 box: (structure shapes, accent shapes).

    A shape is ("box", x, y, width, height, radius), ("pin", x1, y1, x2, y2, stroke) for a
    line with round ends, or ("arc", cx, cy, radius, start, end, stroke) with the angles in
    degrees, clockwise from 3 o'clock."""
    pin = 26 if small else 22
    wave = 38 if small else 32
    radii = (64, 128, 192) if small else (52, 104, 156)
    structure = [
        ("pin", 82, 280, 100, 280, pin), ("pin", 82, 328, 100, 328, pin), ("pin", 82, 376, 100, 376, pin),
        ("pin", 134, 412, 134, 432, pin), ("pin", 184, 412, 184, 432, pin), ("pin", 234, 412, 234, 432, pin),
        ("box", 100, 244, 168, 168, 34),
    ]
    structure += [("arc", 268, 244, radius, -80, 12, wave) for radius in radii]   # leaving the chip's top-right corner
    accent = [("box", 150, 294, 68, 68, 16)]
    return structure, accent


def paint(shapes, k):
    """Shapes scaled by k, as a coverage mask."""
    size = 512 * k
    mask = Image.new("L", (size, size), 0)
    draw = ImageDraw.Draw(mask)

    def dot(x, y, r):
        draw.ellipse([round(x - r), round(y - r), round(x + r), round(y + r)], fill=255)

    def arc_points(cx, cy, r, angles):
        return [(k * (cx + r * math.cos(math.radians(a))), k * (cy + r * math.sin(math.radians(a)))) for a in angles]

    for shape in shapes:
        kind, *n = shape
        if kind == "box":
            x, y, width, height, radius = n
            draw.rounded_rectangle([round(x * k), round(y * k), round((x + width) * k), round((y + height) * k)],
                                   radius=round(radius * k), fill=255)
        elif kind == "pin":
            x1, y1, x2, y2, stroke = n
            (ax, ay), (bx, by) = [(round(x * k), round(y * k)) for x, y in ((x1, y1), (x2, y2))]
            r = stroke * k / 2
            length = math.hypot(bx - ax, by - ay)
            nx, ny = -(by - ay) / length * r, (bx - ax) / length * r
            draw.polygon([(round(ax + nx), round(ay + ny)), (round(bx + nx), round(by + ny)),
                          (round(bx - nx), round(by - ny)), (round(ax - nx), round(ay - ny))], fill=255)
            dot(ax, ay, r)
            dot(bx, by, r)
        else:
            cx, cy, radius, start, end, stroke = n
            angles = [start + (end - start) * i / round(abs(end - start)) for i in range(round(abs(end - start)) + 1)]
            outer = [(round(x), round(y)) for x, y in arc_points(cx, cy, radius + stroke / 2, angles)]
            inner = [(round(x), round(y)) for x, y in arc_points(cx, cy, radius - stroke / 2, reversed(angles))]
            draw.polygon(outer + inner, fill=255)
            for x, y in arc_points(cx, cy, radius, (start, end)):
                dot(x, y, stroke * k / 2)
    return mask


def layer(colour, mask):
    """A transparent image of one colour, uncovered where the mask is dark."""
    out = Image.new("RGBA", mask.size, colour + (0,))
    out.putalpha(mask)
    return out


def plate(width, height, radius):
    """The tile's gradient on a rounded shape with a faint edge, at the supersampled scale."""
    column = Image.new("RGB", (1, height))
    column.putdata([tuple(round(top + (bottom - top) * y / (height - 1)) for top, bottom in zip(TILE_TOP, TILE_BOTTOM))
                    for y in range(height)])
    out = column.resize((width, height), Image.BILINEAR).convert("RGBA")
    shape = Image.new("L", (width, height), 0)
    ImageDraw.Draw(shape).rounded_rectangle([0, 0, width - 1, height - 1], radius=radius, fill=255)
    out.putalpha(shape)
    if radius:
        # A faint edge keeps the outline on dark surfaces; it fades out below about 64 px.
        edge = Image.new("L", (width, height), 0)
        ImageDraw.Draw(edge).rounded_rectangle([0, 0, width - 1, height - 1], radius=radius,
                                               outline=26, width=SUPERSAMPLE)
        out.alpha_composite(layer((255, 255, 255), edge))
    return out


def mark_image(small=False):
    """The mark alone, cropped to its ink, at the supersampled scale."""
    masks = [paint(shapes, SUPERSAMPLE) for shapes in mark_shapes(small)]
    out = Image.new("RGBA", (512 * SUPERSAMPLE,) * 2, (0, 0, 0, 0))
    for mask, colour in zip(masks, (STRUCTURE, ACCENT)):
        out.alpha_composite(layer(colour, mask))
    return out.crop(ImageChops.lighter(*masks).getbbox())


def tile(small=False, radius=TILE_RADIUS):
    """The mark on a dark tile of the 512 box, at the supersampled size."""
    out = plate(512 * SUPERSAMPLE, 512 * SUPERSAMPLE, round(radius * SUPERSAMPLE))
    for shapes, colour in zip(mark_shapes(small), (STRUCTURE, ACCENT)):
        out.alpha_composite(layer(colour, paint(shapes, SUPERSAMPLE)))
    return out


def reduced(image, size):
    return image.resize((size, size), Image.LANCZOS)


def text_mask(size, text):
    """`text` set at `size` px, cropped to its ink."""
    font = ImageFont.truetype(FONT, size, layout_engine=LAYOUT)
    canvas = Image.new("L", (size * 12, size * 2), 0)
    ImageDraw.Draw(canvas).text((size, size), text, font=font, fill=255, anchor="ls")
    return canvas.crop(canvas.getbbox())


def wordmark(height, ink, tint):
    """The name with its ink `height` px tall, on a transparent background."""
    size = round(200 * height / text_mask(200, NAME).size[1])
    full = text_mask(size, NAME)
    # The colours meet where the "I" begins. Setting the name as one string keeps the kerning.
    split = text_mask(size, HEAD + "I").size[0] - text_mask(size, "I").size[0]
    head = Image.new("L", full.size, 0)
    head.paste(full.crop((0, 0, split, full.size[1])), (0, 0))
    tail = Image.new("L", full.size, 0)
    tail.paste(full.crop((split, 0, full.size[0], full.size[1])), (split, 0))
    out = layer(ink, head)
    out.alpha_composite(layer(tint, tail))
    return out


def logo(height):
    """The mark and the wordmark on one dark plate, `height` px tall: the README logo."""
    mark = mark_image()
    mark = mark.resize((round(mark.size[0] * height * 0.72 / mark.size[1]), round(height * 0.72)), Image.LANCZOS)
    word = wordmark(round(height * 0.47), INK["dark"], TINT["dark"])
    pad = gap = round(height * 0.19)
    width = pad + mark.size[0] + gap + word.size[0] + pad
    out = plate(width * SUPERSAMPLE, height * SUPERSAMPLE, round(height * 0.22) * SUPERSAMPLE)
    out = out.resize((width, height), Image.LANCZOS)
    out.alpha_composite(mark, (pad, (height - mark.size[1]) // 2))
    out.alpha_composite(word, (pad + mark.size[0] + gap, (height - word.size[1]) // 2))
    return out


def square_logo(size):
    """The mark above the wordmark, centred in a `size` px square: the login and setup pages."""
    mark = reduced(tile(), round(size * 0.56))
    word = wordmark(round(size * 0.105), INK["light"], TINT["light"])
    gap = round(size * 0.06)
    top = (size - mark.size[1] - gap - word.size[1]) // 2
    out = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    out.alpha_composite(mark, ((size - mark.size[0]) // 2, top))
    out.alpha_composite(word, ((size - word.size[0]) // 2, top + mark.size[1] + gap))
    return out


def mark_svg():
    def hex_colour(rgb):
        return "#%02x%02x%02x" % rgb

    def path(shape, colour):
        kind, *n = shape
        if kind == "box":
            x, y, width, height, radius = n
            return f'<rect x="{x}" y="{y}" width="{width}" height="{height}" rx="{radius}" fill="{hex_colour(colour)}"/>'
        if kind == "pin":
            x1, y1, x2, y2, stroke = n
            return f'<path d="M{x1} {y1}L{x2} {y2}" stroke="{hex_colour(colour)}" stroke-width="{stroke}" stroke-linecap="round"/>'
        cx, cy, radius, start, end, stroke = n
        (x1, y1), (x2, y2) = [(cx + radius * math.cos(math.radians(a)), cy + radius * math.sin(math.radians(a))) for a in (start, end)]
        return (f'<path d="M{x1:.1f} {y1:.1f}A{radius} {radius} 0 0 1 {x2:.1f} {y2:.1f}" '
                f'stroke="{hex_colour(colour)}" stroke-width="{stroke}" stroke-linecap="round"/>')

    shapes = "".join(path(shape, colour) for group, colour in zip(mark_shapes(False), (STRUCTURE, ACCENT)) for shape in group)
    return ('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">'
            '<defs><linearGradient id="tile" x1="0" y1="0" x2="0" y2="1">'
            f'<stop offset="0" stop-color="{hex_colour(TILE_TOP)}"/><stop offset="1" stop-color="{hex_colour(TILE_BOTTOM)}"/>'
            f'</linearGradient></defs><rect width="512" height="512" rx="{TILE_RADIUS}" fill="url(#tile)"/>'
            f'{shapes}</svg>\n')


def ico(images):
    """A Windows icon file; every image is stored as 32-bit pixels plus a 1-bit transparency mask."""
    frames, offset = [], 6 + 16 * len(images)
    for image in images:
        width, height = image.size
        pixels = image.load()
        xor = bytearray()
        and_mask = bytearray()
        stride = (width + 31) // 32 * 4
        for y in range(height - 1, -1, -1):           # bottom-up, as the format wants
            row = bytearray(stride)
            for x in range(width):
                red, green, blue, alpha = pixels[x, y]
                xor += bytes((blue, green, red, alpha))
                if alpha == 0:
                    row[x // 8] |= 0x80 >> (x % 8)
            and_mask += row
        header = struct.pack("<IiiHHIIiiII", 40, width, height * 2, 1, 32, 0, len(xor) + len(and_mask), 0, 0, 0, 0)
        frames.append((struct.pack("<BBBBHHII", width % 256, height % 256, 0, 0, 1, 32, len(header) + len(xor) + len(and_mask), offset),
                       header + xor + and_mask))
        offset += len(header) + len(xor) + len(and_mask)
    return struct.pack("<HHH", 0, 1, len(images)) + b"".join(entry for entry, _ in frames) + b"".join(data for _, data in frames)


def main():
    if not os.path.exists(FONT):
        sys.exit(f"font not found: {FONT} (run npm install in web/, or pass the repository root)")
    icon = tile()
    files = {
        "web/src/app/favicon.ico": ico([reduced(tile(small=True), px) for px in (16, 32, 48)] + [reduced(icon, 64)]),
        "web/src/app/icon.png": reduced(icon, 512),
        "web/src/app/apple-icon.png": reduced(tile(radius=0), 180).convert("RGB"),
        "web/public/logo-mark.png": reduced(icon, 512),
        "web/public/logo.png": square_logo(640),
        "images/logo.png": logo(256),
        "images/logo-mark.svg": mark_svg().encode("utf-8"),
    }

    for path, content in files.items():
        full = os.path.join(ROOT, path)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        if isinstance(content, bytes):
            with open(full, "wb") as handle:
                handle.write(content)
            print(f"wrote {path} ({len(content)} bytes)")
        else:
            content.save(full)
            print(f"wrote {path} {content.size} {content.mode}")


if __name__ == "__main__":
    main()
