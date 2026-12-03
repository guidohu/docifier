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

# Ubuntu rather than Debian: Intel builds its current GPU drivers (needed for
# recent integrated GPUs such as Arrow Lake's Arc 140T) against Ubuntu.
FROM ubuntu:24.04 AS base-xpu
# Intel's GPU user-space driver, as the .deb packages Intel attaches to its
# GitHub releases, pinned by version and sha256. (Not the kobuk-team Launchpad
# PPA: its package downloads went down with 503s for hours and broke CI.)
# Their remaining dependencies (ocl-icd-libopencl1, libzstd1, ...) come from
# Ubuntu.
#
# To update: take the newest compute-runtime release
# (https://github.com/intel/compute-runtime/releases); its notes name the
# intel-graphics-compiler (IGC) release it was built with, and its wwNN.sum
# lists the sha256 sums of its own packages. Take IGC's from that release's
# page and libze1 (the Level Zero loader, +u24.04 build) from
# https://github.com/oneapi-src/level-zero/releases.
WORKDIR /tmp/intel-gpu
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && cr=https://github.com/intel/compute-runtime/releases/download/26.44.40734.8 \
    && igc=https://github.com/intel/intel-graphics-compiler/releases/download/v2.43.9 \
    && lz=https://github.com/oneapi-src/level-zero/releases/download/v1.36.0 \
    && for url in \
        "$cr/libze-intel-gpu1_26.44.40734.8-0_amd64.deb" \
        "$cr/intel-opencl-icd_26.44.40734.8-0_amd64.deb" \
        "$cr/libigdgmm12_22.10.2_amd64.deb" \
        "$igc/intel-igc-core-2_2.43.9+23453_amd64.deb" \
        "$igc/intel-igc-opencl-2_2.43.9+23453_amd64.deb" \
        "$lz/libze1_1.36.0+u24.04_amd64.deb"; \
       do curl -fsSL --retry 5 --retry-all-errors -O "$url" || exit 1; done \
    && printf '%s  %s\n' \
        9e0a335ffeee6d38974b275d074ef2a95c48ddddbd507af810418857278e8142 libze-intel-gpu1_26.44.40734.8-0_amd64.deb \
        9d54a23957cb695a9602d389e70d124b3734331a732e7e20074bb6894e221d22 intel-opencl-icd_26.44.40734.8-0_amd64.deb \
        053fceadb84a1d2f9a30a0d1bc9b16424b3f1a90cc49900fcd80aadcf25c8a4d libigdgmm12_22.10.2_amd64.deb \
        552916f771d8ec69a04e88f7c5a760f29c9cb2302dbf721ebde2144eae94817f intel-igc-core-2_2.43.9+23453_amd64.deb \
        aec09bf2e1f30f6bfb79597a42b3f7d9935c5835c5cfbf863f28ceff48fc88d6 intel-igc-opencl-2_2.43.9+23453_amd64.deb \
        28ad4a3ac9dd429265729eb935e33300ba6ca4212f8b24b36b14339d83b9c33f libze1_1.36.0+u24.04_amd64.deb \
        | sha256sum -c - \
    && apt-get install -y --no-install-recommends ./*.deb python3 python3-venv \
    && apt-get purge -y curl \
    && apt-get autoremove -y \
    && cd / && rm -rf /tmp/intel-gpu /var/lib/apt/lists/*
WORKDIR /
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
