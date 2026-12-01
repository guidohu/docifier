"""Adds an invisible OCR text layer to scanned pages of a PDF, so the file can
be searched and its text selected and copied in any PDF viewer.

The pages themselves are not touched (no re-rendering, no re-encoding of the
scanned images): each page gets extra content drawn on top of it, text in
rendering mode 3 (neither filled nor stroked, so invisible), positioned and
stretched to cover the line it was read from. This is the same approach as
Tesseract's PDF output and OCRmyPDF, including the "glyphless" font: one
empty glyph, 500/1000 em wide, that every character code maps to, so the
font needs no real glyphs, and a ToUnicode map that turns each code back
into the character it stands for when text is searched or copied.

Positions arrive in pixels of the page as docifier rendered it (MuPDF,
rotation and crop box applied, origin top left) and are mapped back onto
the page's own coordinate system here.
"""

from __future__ import annotations

import io
import re
from functools import lru_cache

import pikepdf
from pikepdf import Array, Dictionary, Name, Stream

# Width of the one glyph, in 1/1000 em. Each UTF-16 code unit is one glyph.
_GLYPH_WIDTH = 500
# The font's ascent and descent (1/1000 em): a line's box spans exactly one
# font size from descent to ascent, so the baseline sits this far up from
# the bottom of the box.
_ASCENT, _DESCENT = 800, -200
_FONT_NAME = "DocifierGlyphLess"

# Surya marks up some of what it reads (<b>, <i>, <sup>, <br>, <math>…);
# the text layer gets the plain text.
_TAG = re.compile(r"</?[A-Za-z][^<>]*>")

_TO_UNICODE = b"""/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def
/CMapName /Adobe-Identity-UCS def
/CMapType 2 def
1 begincodespacerange
<0000> <FFFF>
endcodespacerange
1 beginbfrange
<0000> <FFFF> <0000>
endbfrange
endcmap
CMapName currentdict /CMap defineresource pop
end
end
"""


class Unsupported(Exception):
    """The PDF can't be given a text layer without harming it (encrypted,
    signed, ...). The caller keeps the original file."""


@lru_cache(maxsize=1)
def _glyphless_ttf() -> bytes:
    from fontTools.fontBuilder import FontBuilder
    from fontTools.pens.ttGlyphPen import TTGlyphPen

    fb = FontBuilder(1000, isTTF=True)
    fb.setupGlyphOrder([".notdef", "blank"])
    fb.setupCharacterMap({0x20: "blank"})
    empty = TTGlyphPen(None).glyph()
    fb.setupGlyf({".notdef": empty, "blank": empty})
    fb.setupHorizontalMetrics({".notdef": (_GLYPH_WIDTH, 0), "blank": (_GLYPH_WIDTH, 0)})
    fb.setupHorizontalHeader(ascent=_ASCENT, descent=_DESCENT)
    fb.setupNameTable({"familyName": _FONT_NAME, "styleName": "Regular"})
    fb.setupOS2(sTypoAscender=_ASCENT, sTypoDescender=_DESCENT, usWinAscent=_ASCENT, usWinDescent=-_DESCENT)
    fb.setupPost()
    out = io.BytesIO()
    fb.save(out)
    return out.getvalue()


def _make_font(pdf: pikepdf.Pdf) -> pikepdf.Object:
    ttf = _glyphless_ttf()
    font_file = Stream(pdf, ttf)
    font_file.Length1 = len(ttf)
    descriptor = Dictionary(
        Type=Name.FontDescriptor,
        FontName=Name("/" + _FONT_NAME),
        Flags=4,  # symbolic
        FontBBox=Array([0, _DESCENT, _GLYPH_WIDTH, _ASCENT]),
        ItalicAngle=0,
        Ascent=_ASCENT,
        Descent=_DESCENT,
        CapHeight=_ASCENT,
        StemV=80,
        FontFile2=font_file,
    )
    cid_font = Dictionary(
        Type=Name.Font,
        Subtype=Name.CIDFontType2,
        BaseFont=Name("/" + _FONT_NAME),
        CIDSystemInfo=Dictionary(Registry=pikepdf.String("Adobe"), Ordering=pikepdf.String("Identity"), Supplement=0),
        FontDescriptor=descriptor,
        DW=_GLYPH_WIDTH,
        # Every character code (CID) is drawn with glyph 1, the empty one.
        CIDToGIDMap=Stream(pdf, b"\x00\x01" * 65536),
    )
    font = Dictionary(
        Type=Name.Font,
        Subtype=Name.Type0,
        BaseFont=Name("/" + _FONT_NAME),
        Encoding=Name("/Identity-H"),
        DescendantFonts=Array([cid_font]),
        ToUnicode=Stream(pdf, _TO_UNICODE),
    )
    return pdf.make_indirect(font)


def _inherited(obj: pikepdf.Object, key: str):
    """A page attribute that may be set on the page or any of its parents
    in the page tree (Resources, MediaBox, CropBox, Rotate)."""
    seen = 0
    while obj is not None and seen < 64:
        if key in obj:
            return obj[key]
        obj = obj.get("/Parent")
        seen += 1
    return None


def _box(page: pikepdf.Page) -> tuple[float, float, float, float]:
    """The visible area of the page (crop box, else media box), normalized."""
    box = _inherited(page.obj, "/CropBox") or _inherited(page.obj, "/MediaBox")
    if box is None:
        box = [0, 0, 612, 792]
    x0, y0, x1, y1 = (float(v) for v in box)
    return min(x0, x1), min(y0, y1), max(x0, x1), max(y0, y1)


def _rotation(page: pikepdf.Page) -> int:
    rot = _inherited(page.obj, "/Rotate")
    try:
        return int(rot) % 360 if rot is not None else 0
    except (TypeError, ValueError):
        return 0


def _display_to_page(rotate: int, box: tuple[float, float, float, float]) -> tuple[list[float], float, float]:
    """Returns the matrix (a b c d e f) mapping the displayed page — in
    points, origin bottom left, as a viewer shows it after rotation — onto
    the page's own coordinates, and the displayed width and height."""
    x0, y0, x1, y1 = box
    w, h = x1 - x0, y1 - y0
    if rotate == 90:
        return [0, 1, -1, 0, x1, y0], h, w
    if rotate == 180:
        return [-1, 0, 0, -1, x1, y1], w, h
    if rotate == 270:
        return [0, -1, 1, 0, x0, y1], h, w
    return [1, 0, 0, 1, x0, y0], w, h


def _num(v: float) -> str:
    s = f"{v:.3f}".rstrip("0").rstrip(".")
    return "0" if s in ("", "-0") else s


def _page_content(lines: list[dict], image_w: float, image_h: float, rotate: int,
                  box: tuple[float, float, float, float], font: str) -> bytes:
    matrix, disp_w, disp_h = _display_to_page(rotate, box)
    sx, sy = disp_w / image_w, disp_h / image_h
    ops = ["q", " ".join(_num(v) for v in matrix) + " cm", "BT", "3 Tr"]
    drawn = 0
    for line in lines:
        text = _TAG.sub("", str(line.get("text", ""))).strip()
        bbox = line.get("bbox")
        if not text or not bbox or len(bbox) != 4:
            continue
        bx0, by0, bx1, by1 = (float(v) for v in bbox)
        width = (bx1 - bx0) * sx
        size = (by1 - by0) * sy
        if width <= 0 or size <= 0:
            continue
        encoded = text.encode("utf-16-be")
        units = len(encoded) // 2
        natural = units * _GLYPH_WIDTH / 1000 * size
        stretch = 100 * width / natural
        baseline = disp_h - by1 * sy - _DESCENT / 1000 * size
        ops.append(f"/{font} {_num(size)} Tf {_num(stretch)} Tz "
                   f"1 0 0 1 {_num(bx0 * sx)} {_num(baseline)} Tm <{encoded.hex()}> Tj")
        drawn += 1
    if not drawn:
        return b""
    ops += ["ET", "Q", ""]
    return "\n".join(ops).encode("ascii")


def _own_resources(page: pikepdf.Page) -> pikepdf.Dictionary:
    """The page's own /Resources, copied from its parents if it inherits
    them, so adding the font changes no other page."""
    res = page.obj.get("/Resources")
    if res is None:
        inherited = _inherited(page.obj, "/Resources")
        res = Dictionary({k: v for k, v in inherited.items()}) if inherited is not None else Dictionary()
        page.obj.Resources = res
    fonts = res.get("/Font")
    if fonts is None:
        res.Font = Dictionary()
    elif fonts.is_indirect:
        # Shared with other pages: give this page a copy.
        res.Font = Dictionary({k: v for k, v in fonts.items()})
    return res


def _check(pdf: pikepdf.Pdf):
    if pdf.is_encrypted:
        raise Unsupported("the PDF is encrypted")
    acro = pdf.Root.get("/AcroForm")
    if acro is not None:
        try:
            signed = int(acro.get("/SigFlags", 0)) & 1
        except (TypeError, ValueError):
            signed = 0
        if signed:
            raise Unsupported("the PDF is digitally signed, and changing it would break the signature")


def add_text_layer(data: bytes, pages: list[dict]) -> bytes:
    """Returns data (a PDF) with an invisible text layer on the given pages.

    pages: [{"page": 0-based index, "width": px, "height": px,
             "lines": [{"text": str, "bbox": [x0, y0, x1, y1]}]}]
    with width and height those of the image the boxes were read from.
    Raises Unsupported if the PDF must not be changed, ValueError if the
    input doesn't fit the PDF.
    """
    try:
        pdf = pikepdf.open(io.BytesIO(data))
    except pikepdf.PasswordError:
        raise Unsupported("the PDF is password protected")
    except pikepdf.PdfError as exc:
        raise ValueError(f"not a readable PDF: {exc}")
    with pdf:
        _check(pdf)
        font = None
        changed = False
        for spec in pages:
            index = int(spec["page"])
            if not 0 <= index < len(pdf.pages):
                raise ValueError(f"page {index + 1} is not in the PDF ({len(pdf.pages)} pages)")
            image_w, image_h = float(spec["width"]), float(spec["height"])
            if image_w <= 0 or image_h <= 0:
                raise ValueError(f"page {index + 1}: image size must be positive")
            page = pdf.pages[index]
            if font is None:
                font = _make_font(pdf)
            res = _own_resources(page)
            name = "FDocifierOCR"
            n = 0
            while ("/" + name) in res.Font:
                n += 1
                name = f"FDocifierOCR{n}"
            content = _page_content(spec.get("lines") or [], image_w, image_h, _rotation(page), _box(page), name)
            if not content:
                continue
            res.Font["/" + name] = font
            # Wrap what is there in q/Q so a graphics state it leaves behind
            # (a transformation, a clip) doesn't move or hide the text.
            page.contents_add(Stream(pdf, b"q\n"), prepend=True)
            page.contents_add(Stream(pdf, b"\nQ\n" + content), prepend=False)
            changed = True
        if not changed:
            return data
        out = io.BytesIO()
        pdf.save(out)
        return out.getvalue()
