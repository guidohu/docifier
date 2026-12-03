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
               falls back to the CPU instead of not starting; the GPU is first
               tried in a child process, so one that crashes PyTorch outright
               (a segfault) does so too.
  OCR_CPUS     Which CPUs PyTorch may run on: "auto" (default), "all", or a
               list such as "0-5" or "0,2,4-7". "auto" keeps to the
               performance cores on Intel CPUs that mix performance and
               efficiency cores, and uses every CPU elsewhere.
  OCR_THREADS  Number of PyTorch CPU threads (default: one per CPU above).
  OCR_RECYCLE_PAGES
               Restart after this many pages, 0 for never (default: 500 on
               a GPU, never on the CPU); see _recycle_pages.

The service restarts itself after OCR_RECYCLE_PAGES pages, and when the GPU
stops working while running (see _recognize): it answers 503, reports
itself unhealthy and exits, so Docker starts it afresh; docifier waits for
it meanwhile.
"""

import io
import json
import logging
import os
import signal
import subprocess
import sys
import threading

from fastapi import FastAPI, File, Form, Header, HTTPException, Response, UploadFile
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


# Run in a child process by gpu_works: brings up the GPU runtime and runs one
# small computation on it. Exit code 3: PyTorch sees no such GPU.
_GPU_PROBE = """
import sys
import torch
device = sys.argv[1]
if not getattr(torch, device).is_available():
    sys.exit(3)
x = torch.ones(64, 64, device=device)
(x @ x).sum().item()
"""
_GPU_PROBE_TIMEOUT = 180


def gpu_works(device: str, command: list[str] | None = None) -> bool:
    """Whether the GPU is usable, found out in a child process: a broken GPU
    runtime can crash the process that first touches it (a segfault, e.g.
    right after "Can't initialize Level Zero Sysman"), which no except
    clause catches, so trying it here would leave the container restarting
    forever instead of falling back to the CPU."""
    command = command or [sys.executable, "-c", _GPU_PROBE, device]
    try:
        r = subprocess.run(command, capture_output=True, text=True, timeout=_GPU_PROBE_TIMEOUT)
    except subprocess.TimeoutExpired:
        log.warning("the %s did not answer within %ds", device, _GPU_PROBE_TIMEOUT)
        return False
    if r.returncode == 0:
        return True
    if r.returncode == 3:
        return False
    if r.returncode < 0:
        try:
            why = f"crashed with {signal.Signals(-r.returncode).name}"
        except ValueError:
            why = f"was killed by signal {-r.returncode}"
    else:
        why = f"failed with exit code {r.returncode}"
    output = (r.stderr or r.stdout).strip()
    log.warning("trying the %s %s%s", device, why, f":\n{output[-2000:]}" if output else "")
    return False


def _hide_gpus(torch):
    """Keeps PyTorch, and libraries asking it (transformers, surya), from
    touching a GPU that crashed the probe: they would crash this process."""
    for name in ("xpu", "cuda"):
        mod = getattr(torch, name, None)
        if mod is not None:
            mod.is_available = lambda: False
            mod.device_count = lambda: 0


def choose_device(requested: str) -> str:
    """Resolves OCR_DEVICE to a device PyTorch can use here."""
    import torch

    requested = requested.strip().lower() or "auto"
    # Only GPUs this PyTorch build supports are tried, so the CPU image
    # doesn't pay for starting a probe.
    built_for = {"xpu": bool(getattr(torch.version, "xpu", None)), "cuda": bool(torch.version.cuda)}
    wanted = [d for d in (["xpu", "cuda"] if requested == "auto" else [requested]) if built_for.get(d)]
    working = {d: gpu_works(d) for d in wanted}
    if not any(working.values()):
        _hide_gpus(torch)
    xpu = working.get("xpu", False)
    cuda = working.get("cuda", False)
    if requested == "auto":
        return "xpu" if xpu else "cuda" if cuda else "cpu"
    if requested == "xpu" and not xpu:
        log.warning("OCR_DEVICE=xpu but no working Intel GPU is available to PyTorch "
                    "(is this the xpu image, is /dev/dri passed in, see above); using the CPU")
        return "cpu"
    if requested == "cuda" and not cuda:
        log.warning("OCR_DEVICE=cuda but no working NVIDIA GPU is available; using the CPU")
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
    if _restarting:
        return JSONResponse({"status": "restarting", "reason": _restarting, "device": _device}, status_code=503)
    ready = _recognition_predictor is not None and _detection_predictor is not None
    return {"status": "ok" if ready else "loading", "device": _device}


# Why the process is about to exit so the container is restarted (see
# _recognize), or "" while it serves requests.
_restarting = ""
# How long the 503 answer gets to reach the caller before the process exits.
_EXIT_DELAY = 1.0
# Pages read since the models were loaded.
_pages_read = 0
# How often the memory in use is logged, in pages.
_MEMORY_LOG_EVERY = 100


def _recycle_pages() -> int:
    """OCR_RECYCLE_PAGES: after how many pages the service restarts itself,
    0 for never. On a GPU the memory PyTorch and the GPU runtime hold keeps
    growing with every page of a new size (an integrated GPU's memory is the
    computer's RAM: 18 GB after a few thousand pages was seen), until the
    runtime fails. A restart every few hundred pages gives it all back.
    Default 500 on a GPU, 0 (never) on the CPU."""
    value = os.environ.get("OCR_RECYCLE_PAGES", "").strip()
    if value:
        try:
            return max(int(value), 0)
        except ValueError:
            log.warning("OCR_RECYCLE_PAGES=%r is not a number; using the default", value)
    return 0 if _device == "cpu" else 500


def _memory_in_use() -> str:
    """The container's memory in use (its cgroup's count, which includes an
    integrated GPU's buffers), or else this process's peak."""
    try:
        with open("/sys/fs/cgroup/memory.current") as f:
            return f"{int(f.read()) / 2**30:.1f} GiB"
    except (OSError, ValueError):
        import resource

        return f"{resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 2**20:.1f} GiB peak"


def _free_device_cache():
    """Hands memory PyTorch keeps cached on the GPU back to the runtime, so
    it isn't held in blocks of every page size seen so far."""
    if _device == "cpu":
        return
    try:
        import torch

        getattr(torch, _device).empty_cache()
    except Exception:
        log.exception("could not free the %s memory cache", _device)


def _device_works() -> bool:
    """Reads the small test page again: whether the device still works at
    all, after an OCR call failed on it."""
    try:
        _recognition_predictor([_test_page()], det_predictor=_detection_predictor)
        return True
    except Exception:
        log.exception("the test page fails on %s too", _device)
        return False


def _restart(reason: str, failed: bool):
    """Stops taking requests (they and /health get 503, which docifier
    waits out) and exits shortly, after the current answer went out, so
    Docker (restart: unless-stopped) starts the container afresh."""
    global _restarting
    _restarting = reason

    def exit_now():
        # os._exit, not sys.exit: this runs in a worker thread, and
        # uvicorn's graceful shutdown would wait for requests stuck on a
        # broken GPU.
        log.warning("exiting so the container is restarted: %s", reason)
        logging.shutdown()
        os._exit(1 if failed else 0)

    threading.Timer(_EXIT_DELAY, exit_now).start()


def _read_image(data: bytes, name: str) -> Image.Image:
    try:
        return Image.open(io.BytesIO(data)).convert("RGB")
    except Exception as exc:
        raise HTTPException(status_code=400, detail=f"invalid image {name}: {exc}")


# Header with which a caller asks for 429 instead of a place in the queue
# while another OCR call runs (see _recognize).
_REJECT_WHEN_BUSY = "X-Reject-When-Busy"


def _acquire(reject_when_busy: bool):
    """Takes _ocr_lock. A caller that set the reject-when-busy header gets
    429 at once while another call holds it, rather than waiting here: its
    own timeout would run out meanwhile, before its pages are even started.
    docifier sends one call at a time, but one it gave up on (timed out) is
    still being read here — threads can't be cancelled — and the next one
    would queue behind it. Told "busy", docifier waits on its side, where no
    timeout runs, and tries again."""
    if not reject_when_busy:
        _ocr_lock.acquire()
    elif not _ocr_lock.acquire(blocking=False):
        raise HTTPException(status_code=429, detail="busy reading other pages", headers={"Retry-After": "5"})


def _recognize(images: list[Image.Image], reject_when_busy: bool = False) -> list[dict]:
    """Reads the images and returns, for each, its text and the lines it was
    read from: {"text", "width", "height", "lines": [{"text", "bbox"}]},
    with bbox [x0, y0, x1, y1] in pixels of the image (origin top left)."""
    global _pages_read
    if _recognition_predictor is None or _detection_predictor is None:
        raise HTTPException(status_code=503, detail="models still loading")
    _acquire(reject_when_busy)
    try:
        if _restarting:
            raise HTTPException(status_code=503, detail=f"the OCR service is restarting: {_restarting}")
        try:
            # task_names omitted (not [None]): Surya's RecognitionPredictor
            # only fills in its default task (ocr_with_boxes) when the whole
            # argument is None, not when it's a list containing None —
            # passing [None] propagates an invalid task name straight into
            # its internal task validation and crashes. Letting it default
            # also sidesteps committing to one language before any text has
            # been read — this pipeline doesn't know a document's language
            # until after OCR produces text for a downstream model to
            # classify.
            results = _recognition_predictor(images, det_predictor=_detection_predictor)
        except Exception:
            # After thousands of pages an Intel GPU can stop working for
            # good: every later call then fails at once with "level_zero
            # backend failed with error: ... (UR_RESULT_ERROR_UNKNOWN)",
            # while /health would still say ok. Nothing short of a new
            # process recovers from that. If the test page still reads, the
            # problem was these pages (too large, say), not the device.
            if _device == "cpu" or _device_works():
                raise
            log.exception("OCR failed on %s and the device no longer works", _device)
            _restart(f"the {_device} stopped working", failed=True)
            raise HTTPException(status_code=503, detail=f"the {_device} stopped working; the OCR service is restarting")
        finally:
            _free_device_cache()

        before, _pages_read = _pages_read, _pages_read + len(images)
        if _pages_read // _MEMORY_LOG_EVERY > before // _MEMORY_LOG_EVERY:
            log.info("%d pages read since start, memory in use: %s", _pages_read, _memory_in_use())
        limit = _recycle_pages()
        if limit and _pages_read >= limit:
            _restart(f"{_pages_read} pages read (OCR_RECYCLE_PAGES={limit}), "
                     f"memory in use: {_memory_in_use()}", failed=False)
    finally:
        _ocr_lock.release()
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
def ocr(file: UploadFile = File(...), reject_when_busy: str = Header("", alias=_REJECT_WHEN_BUSY)):
    image = _read_image(file.file.read(), file.filename or "file")
    [page] = _recognize([image], reject_when_busy == "1")
    return {"text": page["text"]}


@app.post("/ocr/batch")
def ocr_batch(files: list[UploadFile] = File(...), reject_when_busy: str = Header("", alias=_REJECT_WHEN_BUSY)):
    """Reads several pages in one call: Surya batches them through its
    models together, which keeps the CPU (or GPU) busier than one page per
    request. Returns the texts in the order the files were sent, and under
    "pages" each page's lines with their positions, which is what a text
    layer is made from (see /pdf/text-layer)."""
    images = [_read_image(f.file.read(), f.filename or f"file {i + 1}") for i, f in enumerate(files)]
    pages = _recognize(images, reject_when_busy == "1")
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
    if _restarting:
        raise HTTPException(status_code=503, detail=f"the OCR service is restarting: {_restarting}")
    try:
        out = textlayer.add_text_layer(file.file.read(), pages)
    except textlayer.Unsupported as exc:
        raise HTTPException(status_code=422, detail=str(exc))
    except (ValueError, KeyError, TypeError) as exc:
        raise HTTPException(status_code=400, detail=str(exc))
    return Response(content=out, media_type="application/pdf")
