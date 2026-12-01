"""docifier-ocr: a small HTTP wrapper around Surya so the Go side can get
page text back over a plain POST, without embedding a Python/PyTorch
runtime in the main docifier process.

Surya's predictors load their model weights once at startup (several
seconds to a couple of minutes on first boot, while weights are downloaded
and cached) and are then reused for every request — recreating them per
request would reload the models every time.

Hardware is configured through environment variables, all optional:

  OCR_DEVICE   auto (default), cpu, xpu (Intel GPU) or cuda. "auto" uses an
               Intel or NVIDIA GPU when the image has a PyTorch build for it
               and the container can reach it, otherwise the CPU. If the GPU
               fails to load the models or to read a test page, the service
               falls back to the CPU instead of not starting.
  OCR_CPUS     Which CPUs PyTorch may run on: "auto" (default), "all", or a
               list such as "0-5" or "0,2,4-7". "auto" keeps to the
               performance cores on Intel CPUs that mix performance and
               efficiency cores, and uses every CPU elsewhere.
  OCR_THREADS  Number of PyTorch CPU threads (default: one per CPU above).
"""

import io
import json
import logging
import os
import threading

from fastapi import FastAPI, File, Form, HTTPException, Response, UploadFile
from fastapi.responses import JSONResponse
from PIL import Image

import textlayer

logging.basicConfig(level=logging.INFO)
log = logging.getLogger("ocrservice")


def parse_cpu_list(spec: str) -> set[int]:
    """Parses a Linux CPU list ("0-5,8,10-11") into a set of CPU numbers."""
    cpus: set[int] = set()
    for part in spec.strip().split(","):
        part = part.strip()
        if not part:
            continue
        if "-" in part:
            lo, hi = part.split("-", 1)
            cpus.update(range(int(lo), int(hi) + 1))
        else:
            cpus.add(int(part))
    return cpus


# The kernel lists an Intel hybrid CPU's performance cores here (and its
# efficiency cores, low-power ones included, under cpu_atom). Containers see
# the host's /sys, so this works inside Docker too. Absent on other CPUs.
_PERFORMANCE_CORES = "/sys/devices/cpu_core/cpus"


def performance_cores() -> set[int]:
    try:
        with open(_PERFORMANCE_CORES) as f:
            return parse_cpu_list(f.read())
    except (OSError, ValueError):
        return set()


def choose_cpus(spec: str, allowed: set[int], perf: set[int]) -> set[int]:
    """Returns the CPUs to run on: those named by spec ("auto", "all" or a
    CPU list), always within allowed (what the container may use, e.g. after
    Docker's cpuset). Never returns an empty set."""
    spec = spec.strip().lower()
    if spec in ("", "all"):
        return allowed
    if spec == "auto":
        wanted = perf
    else:
        wanted = parse_cpu_list(spec)
    chosen = wanted & allowed
    return chosen or allowed


def configure_cpus() -> int:
    """Pins this process to the chosen CPUs and returns how many PyTorch
    threads to use.

    On a hybrid Intel CPU (e.g. Core Ultra 7 255H: 6 performance, 8
    efficiency and 2 low-power cores), PyTorch otherwise starts one thread
    per core and every step waits for the slowest one, so the performance
    cores spend much of their time idle.

    Runs at import time, before uvicorn and PyTorch start any threads: new
    threads inherit the CPUs of the thread that starts them.
    """
    if not hasattr(os, "sched_setaffinity"):  # not Linux
        return int(os.environ.get("OCR_THREADS") or 0)

    allowed = os.sched_getaffinity(0)
    spec = os.environ.get("OCR_CPUS", "auto")
    try:
        cpus = choose_cpus(spec, allowed, performance_cores())
    except ValueError:
        log.warning("OCR_CPUS=%r is not a CPU list; using all CPUs", spec)
        cpus = allowed
    if cpus != allowed:
        os.sched_setaffinity(0, cpus)
    log.info("running on CPUs %s", ",".join(str(c) for c in sorted(cpus)))
    return int(os.environ.get("OCR_THREADS") or len(cpus))


_threads = configure_cpus()


def choose_device(requested: str) -> str:
    """Resolves OCR_DEVICE to a device PyTorch can use here."""
    import torch

    requested = requested.strip().lower() or "auto"
    xpu = hasattr(torch, "xpu") and torch.xpu.is_available()
    cuda = torch.cuda.is_available()
    if requested == "auto":
        return "xpu" if xpu else "cuda" if cuda else "cpu"
    if requested == "xpu" and not xpu:
        log.warning("OCR_DEVICE=xpu but no Intel GPU is available to PyTorch "
                    "(is this the xpu image, and is /dev/dri passed in?); using the CPU")
        return "cpu"
    if requested == "cuda" and not cuda:
        log.warning("OCR_DEVICE=cuda but no NVIDIA GPU is available; using the CPU")
        return "cpu"
    if requested not in ("cpu", "xpu", "cuda"):
        log.warning("unknown OCR_DEVICE=%r; using the CPU", requested)
        return "cpu"
    return requested


app = FastAPI(title="docifier-ocr")

_device = "cpu"
_recognition_predictor = None
_detection_predictor = None
# Surya keeps per-call state on its predictors (e.g. the decoder's KV cache),
# so only one OCR call may run at a time.
_ocr_lock = threading.Lock()


def _load(device: str):
    from surya.detection import DetectionPredictor
    from surya.foundation import FoundationPredictor
    from surya.recognition import RecognitionPredictor
    from surya.settings import settings

    # Surya picks dtypes and batch sizes from settings.TORCH_DEVICE, but its
    # predictors' default device was fixed when surya was imported, so set
    # both.
    settings.TORCH_DEVICE = device
    foundation = FoundationPredictor(device=device)
    recognition = RecognitionPredictor(foundation)
    detection = DetectionPredictor(device=device)
    return recognition, detection


def _test_page() -> Image.Image:
    from PIL import ImageDraw

    image = Image.new("RGB", (400, 100), "white")
    ImageDraw.Draw(image).text((10, 40), "docifier OCR test", fill="black")
    return image


@app.on_event("startup")
def load_models():
    global _device, _recognition_predictor, _detection_predictor
    # Imported here rather than at module scope: importing torch and surya
    # takes a while, which should happen once the server process has already
    # bound its port, not before.
    import torch

    if _threads > 0:
        torch.set_num_threads(_threads)
    device = choose_device(os.environ.get("OCR_DEVICE", "auto"))
    # Read by surya.settings when surya is first imported (in _load).
    os.environ["TORCH_DEVICE"] = device

    log.info("loading Surya OCR models on %s (%d CPU threads)...", device, torch.get_num_threads())
    if device != "cpu":
        # A GPU that PyTorch can see may still lack an operation Surya needs,
        # or run out of memory; read one small page now rather than fail on
        # the first real document.
        try:
            recognition, detection = _load(device)
            recognition([_test_page()], det_predictor=detection)
        except Exception:
            log.exception("Surya does not work on %s; falling back to the CPU", device)
            recognition = detection = None
            device = "cpu"
    if device == "cpu":
        recognition, detection = _load("cpu")

    _device = device
    _recognition_predictor, _detection_predictor = recognition, detection
    log.info("Surya OCR models loaded on %s", device)


@app.get("/health")
def health():
    if _device_failed:
        return JSONResponse({"status": "failed", "device": _device}, status_code=503)
    ready = _recognition_predictor is not None and _detection_predictor is not None
    return {"status": "ok" if ready else "loading", "device": _device}


# Set once the GPU stopped working (see _recognize); the process then exits
# so the container is restarted.
_device_failed = False
# How long the 503 answer gets to reach the caller before the process exits.
_EXIT_DELAY = 1.0


def _device_works() -> bool:
    """Reads the small test page again: whether the device still works at
    all, after an OCR call failed on it."""
    try:
        _recognition_predictor([_test_page()], det_predictor=_detection_predictor)
        return True
    except Exception:
        log.exception("the test page fails on %s too", _device)
        return False


def _exit_for_restart():
    # os._exit, not sys.exit: this runs in a worker thread, and uvicorn's
    # graceful shutdown would wait for requests stuck on the broken GPU.
    log.error("exiting so the container is restarted with a fresh %s context", _device)
    logging.shutdown()
    os._exit(1)


def _read_image(data: bytes, name: str) -> Image.Image:
    try:
        return Image.open(io.BytesIO(data)).convert("RGB")
    except Exception as exc:
        raise HTTPException(status_code=400, detail=f"invalid image {name}: {exc}")


def _recognize(images: list[Image.Image]) -> list[dict]:
    """Reads the images and returns, for each, its text and the lines it was
    read from: {"text", "width", "height", "lines": [{"text", "bbox"}]},
    with bbox [x0, y0, x1, y1] in pixels of the image (origin top left)."""
    if _recognition_predictor is None or _detection_predictor is None:
        raise HTTPException(status_code=503, detail="models still loading")
    # task_names omitted (not [None]): Surya's RecognitionPredictor only
    # fills in its default task (ocr_with_boxes) when the whole argument is
    # None, not when it's a list containing None — passing [None] propagates
    # an invalid task name straight into its internal task validation and
    # crashes. Letting it default also sidesteps committing to one language
    # before any text has been read — this pipeline doesn't know a
    # document's language until after OCR produces text for a downstream
    # model to classify.
    global _device_failed
    with _ocr_lock:
        if _device_failed:
            raise HTTPException(status_code=503, detail=f"the {_device} stopped working; the OCR service is restarting")
        try:
            results = _recognition_predictor(images, det_predictor=_detection_predictor)
        except Exception:
            # After thousands of pages an Intel GPU can stop working for
            # good, e.g. after a GPU hang the driver bans the context: every
            # later call then fails at once with "level_zero backend failed
            # with error: ... (UR_RESULT_ERROR_UNKNOWN)", while /health would
            # still say ok. Nothing short of a new process recovers from
            # that. If the test page still reads, the problem was these
            # pages (too large, say), not the device.
            if _device == "cpu" or _device_works():
                raise
            log.exception("OCR failed on %s and the device no longer works", _device)
            _device_failed = True
            threading.Timer(_EXIT_DELAY, _exit_for_restart).start()
            raise HTTPException(status_code=503, detail=f"the {_device} stopped working; the OCR service is restarting")
    pages = []
    for image, r in zip(images, results):
        lines = [{"text": line.text, "bbox": [float(v) for v in line.bbox]} for line in r.text_lines]
        pages.append({
            "text": "\n".join(line["text"] for line in lines),
            "width": image.width,
            "height": image.height,
            "lines": lines,
        })
    return pages


# Plain `def` endpoints: FastAPI runs them in a worker thread, so a long OCR
# run doesn't block /health.


@app.post("/ocr")
def ocr(file: UploadFile = File(...)):
    image = _read_image(file.file.read(), file.filename or "file")
    [page] = _recognize([image])
    return {"text": page["text"]}


@app.post("/ocr/batch")
def ocr_batch(files: list[UploadFile] = File(...)):
    """Reads several pages in one call: Surya batches them through its
    models together, which keeps the CPU (or GPU) busier than one page per
    request. Returns the texts in the order the files were sent, and under
    "pages" each page's lines with their positions, which is what a text
    layer is made from (see /pdf/text-layer)."""
    images = [_read_image(f.file.read(), f.filename or f"file {i + 1}") for i, f in enumerate(files)]
    pages = _recognize(images)
    return {"texts": [p["text"] for p in pages], "pages": pages}


@app.post("/pdf/text-layer")
def pdf_text_layer(file: UploadFile = File(...), layout: str = Form(...)):
    """Returns the uploaded PDF with an invisible text layer on the pages in
    layout, so it can be searched and its text copied (see textlayer.py).
    layout is JSON: {"pages": [{"page": 0-based index, "width": px,
    "height": px, "lines": [{"text", "bbox"}]}]}, as /ocr/batch returned
    them for the page images. Answers 422 for a PDF that must not be
    changed (encrypted, signed); the caller then keeps the original."""
    try:
        pages = json.loads(layout)["pages"]
        if not isinstance(pages, list):
            raise ValueError("pages must be a list")
    except (ValueError, KeyError, TypeError) as exc:
        raise HTTPException(status_code=400, detail=f"invalid layout: {exc}")
    try:
        out = textlayer.add_text_layer(file.file.read(), pages)
    except textlayer.Unsupported as exc:
        raise HTTPException(status_code=422, detail=str(exc))
    except (ValueError, KeyError, TypeError) as exc:
        raise HTTPException(status_code=400, detail=str(exc))
    return Response(content=out, media_type="application/pdf")
