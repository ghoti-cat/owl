# Stage 1: Build the React + MUI frontend bundle
FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS frontend-builder

WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build the static Go binary with embedded frontend assets
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS backend-builder

ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN find web/dist -mindepth 1 ! -name '.keep' -delete
COPY --from=frontend-builder /src/frontend/dist/ ./web/dist/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/owl ./cmd/owl \
    && mkdir -p /out/owl-detector \
    && if [ -d tools/owl-detector ]; then cp -a tools/owl-detector/. /out/owl-detector/; fi

# Stage 3: Ubuntu 24.04 LTS runtime with FFmpeg, Intel VAAPI + OpenCL iGPU drivers, and Python 3
FROM ubuntu:24.04 AS runtime

ARG WITH_DETECTOR=true
ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    ffmpeg \
    python3 \
    python3-venv \
    tini \
    && if [ "$(dpkg --print-architecture)" = "amd64" ]; then \
        apt-get install -y --no-install-recommends \
            intel-media-va-driver-non-free \
            intel-opencl-icd; \
    fi \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /etc/owl /usr/local/share/owl /var/lib/owl/recordings /var/lib/owl/snapshots /var/lib/owl/models /var/lib/owl/model-cache

COPY --from=backend-builder /out/owl /usr/local/bin/owl
COPY --from=backend-builder /out/owl-detector/ /usr/local/share/owl/
COPY configs/owl.example.toml /etc/owl/owl.toml

RUN if [ "${WITH_DETECTOR}" = "true" ] && [ -f /usr/local/share/owl/requirements.txt ]; then \
        python3 -m venv /opt/owl-venv \
        && /opt/owl-venv/bin/pip install --no-cache-dir -r /usr/local/share/owl/requirements.txt; \
    fi

ENV PATH="/opt/owl-venv/bin:${PATH}"

EXPOSE 8080 8554

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["curl", "-fsS", "http://127.0.0.1:8080/api/v1/healthz"]

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/owl"]
CMD ["-config", "/etc/owl/owl.toml"]
