"""docifier-ocr: a small HTTP wrapper around Surya so the Go side can get
page text back over a plain POST, without embedding a Python/PyTorch
runtime in the main docifier process.

Surya's predictors load their model weights once at startup (several
seconds to a couple of minutes on first boot, while weights are downloaded
and cached) and are then reused for every request — recreating them per
request would reload the models every time.
"""

import io
import logging

from fastapi import FastAPI, File, HTTPException, UploadFile
from PIL import Image

logging.basicConfig(level=logging.INFO)
log = logging.getLogger("ocrservice")

app = FastAPI(title="docifier-ocr")

_foundation_predictor = None
_recognition_predictor = None
_detection_predictor = None


@app.on_event("startup")
def load_models():
    global _foundation_predictor, _recognition_predictor, _detection_predictor
    # Imported here rather than at module scope: importing surya triggers
    # torch's own startup cost, which should happen once the server process
    # has already bound its port, not before.
    from surya.detection import DetectionPredictor
    from surya.foundation import FoundationPredictor
    from surya.recognition import RecognitionPredictor

    log.info("loading Surya OCR models...")
    _foundation_predictor = FoundationPredictor()
    _recognition_predictor = RecognitionPredictor(_foundation_predictor)
    _detection_predictor = DetectionPredictor()
    log.info("Surya OCR models loaded")


@app.get("/health")
def health():
    ready = _recognition_predictor is not None and _detection_predictor is not None
    return {"status": "ok" if ready else "loading"}


@app.post("/ocr")
async def ocr(file: UploadFile = File(...)):
    if _recognition_predictor is None or _detection_predictor is None:
        raise HTTPException(status_code=503, detail="models still loading")

    data = await file.read()
    try:
        image = Image.open(io.BytesIO(data)).convert("RGB")
    except Exception as exc:
        raise HTTPException(status_code=400, detail=f"invalid image: {exc}")

    # task_names omitted (not [None]): Surya's RecognitionPredictor only
    # fills in its default task (ocr_with_boxes) when the whole argument is
    # None, not when it's a list containing None — passing [None] propagates
    # an invalid task name straight into its internal task validation and
    # crashes. Letting it default also sidesteps committing to one language
    # before any text has been read — this pipeline doesn't know a
    # document's language until after OCR produces text for a downstream
    # model to classify.
    [result] = _recognition_predictor([image], det_predictor=_detection_predictor)
    text = "\n".join(line.text for line in result.text_lines)
    return {"text": text}
