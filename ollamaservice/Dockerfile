# Ollama for Intel GPUs (used by docker-compose.intel.yml only).
#
# The official image already contains Ollama's Vulkan backend and turns it on
# when the container can reach a GPU, but it ships only the Vulkan loader, not
# a driver. This adds Mesa's Vulkan drivers, which include Intel's (ANV), so
# Ollama can run models on Arc and the integrated Arc graphics of Core Ultra
# CPUs. The official image is Ubuntu 24.04-based.
ARG OLLAMA_TAG=latest
FROM ollama/ollama:${OLLAMA_TAG}

RUN apt-get update \
    && apt-get install -y --no-install-recommends mesa-vulkan-drivers \
    && rm -rf /var/lib/apt/lists/*
