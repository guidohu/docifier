# Two variants, chosen with the build argument TORCH_VARIANT:
#   cpu (default)  runs anywhere (x86-64 and arm64, incl. Docker Desktop on
#                  macOS); PyTorch on the CPU only.
#   xpu            Intel GPUs (Arc, and the integrated Arc graphics of Core
#                  Ultra CPUs) on Linux hosts: PyTorch's XPU build plus Intel's
#                  GPU user-space driver. Needs /dev/dri passed into the
#                  container; see docker-compose.intel.yml. x86-64 only. Falls
#                  back to the CPU when no usable GPU is found.
ARG TORCH_VARIANT=cpu

FROM python:3.11-slim AS base-cpu
ENV TORCH_INDEX_URL=https://download.pytorch.org/whl/cpu

# Ubuntu rather than Debian: Intel publishes current GPU drivers (needed for
# recent integrated GPUs such as Arrow Lake's Arc 140T) for Ubuntu, in the
# PPA that Intel's client GPU documentation points to.
FROM ubuntu:24.04 AS base-xpu
# The Launchpad PPA intermittently answers 503 for single files; apt's default
# of 3 retries isn't always enough. Retries back off exponentially (capped at
# 30 s), so 10 rides out a few minutes of flakiness. Applies to the apt-get
# update run by add-apt-repository too.
RUN echo 'Acquire::Retries "10";' > /etc/apt/apt.conf.d/80-retries \
    && apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates gpg-agent software-properties-common \
    && add-apt-repository -y ppa:kobuk-team/intel-graphics \
    && apt-get install -y --no-install-recommends \
        libze1 libze-intel-gpu1 intel-opencl-icd \
        python3 python3-venv \
    && apt-get purge -y software-properties-common gpg-agent \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/*
# Ubuntu's Python refuses system-wide pip installs (PEP 668).
RUN python3 -m venv /opt/venv
ENV PATH=/opt/venv/bin:$PATH \
    TORCH_INDEX_URL=https://download.pytorch.org/whl/xpu

FROM base-${TORCH_VARIANT}

WORKDIR /app

# torch first, from its own index (CPU or XPU build, see above): letting pip
# resolve torch as a transitive dependency of surya-ocr would pull the much
# larger CUDA-enabled build, useless on the hosts this is meant to run on.
RUN pip install --no-cache-dir torch --index-url "$TORCH_INDEX_URL"

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY app.py textlayer.py ./

EXPOSE 8000

# Generous start_period: first boot downloads and caches Surya's model
# weights (persisted via the STORAGE_DIR/ocr-models folder in docker-compose.yml so
# only the very first start pays for it).
HEALTHCHECK --interval=10s --timeout=5s --retries=30 --start-period=180s \
    CMD python3 -c "import urllib.request; urllib.request.urlopen('http://localhost:8000/health', timeout=3)" || exit 1

CMD ["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "8000"]
