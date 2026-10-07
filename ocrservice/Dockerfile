FROM python:3.11-slim

WORKDIR /app

# CPU-only torch wheel first, from its own index: letting pip resolve torch
# as a transitive dependency of surya-ocr would pull the much larger
# CUDA-enabled build, which is useless on the CPU-only hosts this is meant
# to run on (see docker-compose.yml).
RUN pip install --no-cache-dir torch --index-url https://download.pytorch.org/whl/cpu

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY app.py .

EXPOSE 8000

# Generous start_period: first boot downloads and caches Surya's model
# weights (persisted via the ocr_models volume in docker-compose.yml so
# only the very first start pays for it).
HEALTHCHECK --interval=10s --timeout=5s --retries=30 --start-period=180s \
    CMD python3 -c "import urllib.request; urllib.request.urlopen('http://localhost:8000/health', timeout=3)" || exit 1

CMD ["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "8000"]
