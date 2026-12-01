"""Tests for textlayer.py. Needs pikepdf, fonttools, pytest and PyMuPDF
(only to read the result back, not used by the service):

    pip install pikepdf fonttools pytest pymupdf && pytest test_textlayer.py
"""

import io

import pikepdf
import pytest

import textlayer

fitz = pytest.importorskip("fitz")

DPI = 150
# Sizes and positions keep every line inside the crop box used below, at
# every rotation: text cut off at its edge couldn't be compared.
TEXTS = [("Rechnung Nr. 4711 vom 12.03.2026", 12), ("Grüße aus Musterhausen – 100 €", 14)]


def scan(rotate=0, crop=None):
    """A scanned-looking PDF (one page that is only an image of text,
    reading upright once the page's /Rotate is applied) and the lines on it
    as docifier's OCR would report them: in pixels of the page rendered at
    DPI, rotation and crop box applied."""
    src = fitz.open()
    page = src.new_page(width=595, height=842)
    for (text, size), at in zip(TEXTS, [fitz.Point(297, 300), fitz.Point(297, 500)]):
        page.insert_text(at, text, fontsize=size, rotate=rotate)
    image = page.get_pixmap(dpi=DPI).tobytes("png")

    doc = fitz.open()
    scanned = doc.new_page(width=595, height=842)
    scanned.insert_image(scanned.rect, stream=image)
    for p in (page, scanned):
        if crop:
            p.set_cropbox(fitz.Rect(*crop))
        p.set_rotation(rotate)

    scale = DPI / 72
    lines = []
    for block in page.get_text("dict")["blocks"]:
        for line in block["lines"]:
            r = fitz.Rect(line["bbox"]) * page.rotation_matrix
            text = "".join(span["text"] for span in line["spans"]).strip()
            lines.append({"text": text, "bbox": [r.x0 * scale, r.y0 * scale, r.x1 * scale, r.y1 * scale]})
    rendered = fitz.open(stream=doc.tobytes())[0].get_pixmap(dpi=DPI)
    return doc.tobytes(), {"page": 0, "width": rendered.width, "height": rendered.height, "lines": lines}


@pytest.mark.parametrize("rotate", [0, 90, 180, 270])
@pytest.mark.parametrize("crop", [None, (20, 30, 575, 812)])
def test_text_lands_on_the_words(rotate, crop):
    data, layout = scan(rotate, crop)
    out = textlayer.add_text_layer(data, [layout])

    page = fitz.open(stream=out)[0]
    got = {}
    for block in page.get_text("dict")["blocks"]:
        for line in block.get("lines", []):
            got["".join(s["text"] for s in line["spans"]).strip()] = fitz.Rect(line["bbox"]) * page.rotation_matrix
    scale = DPI / 72
    for line in layout["lines"]:
        assert line["text"] in got, f"{line['text']!r} not in {list(got)}"
        want = [v / scale for v in line["bbox"]]
        have = got[line["text"]]
        assert max(abs(a - b) for a, b in zip(want, [have.x0, have.y0, have.x1, have.y1])) < 3
    assert page.search_for("4711")


def test_markup_is_stripped():
    data, layout = scan()
    layout["lines"] = [dict(line, text=f"<b>{line['text']}</b>") for line in layout["lines"]]
    text = fitz.open(stream=textlayer.add_text_layer(data, [layout]))[0].get_text()
    assert "<b>" not in text and "Grüße aus Musterhausen" in text


def test_nothing_to_add_returns_the_input():
    data, layout = scan()
    assert textlayer.add_text_layer(data, [dict(layout, lines=[])]) is data


def test_encrypted_pdf_is_refused():
    data, layout = scan()
    out = io.BytesIO()
    pikepdf.open(io.BytesIO(data)).save(out, encryption=pikepdf.Encryption(owner="owner", user=""))
    with pytest.raises(textlayer.Unsupported):
        textlayer.add_text_layer(out.getvalue(), [layout])


def test_page_out_of_range():
    data, layout = scan()
    with pytest.raises(ValueError):
        textlayer.add_text_layer(data, [dict(layout, page=3)])
