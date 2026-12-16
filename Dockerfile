# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS go-base
FROM islandora/scyllaridae:7@sha256:bce112baa98a29d0a0130bd7d024d292565c41423bd41bae71c3e5bb78493f8d AS scyllaridae
FROM gcr.io/cloud-sql-connectors/cloud-sql-proxy:2.28.2@sha256:e2f76afa419dafa07229fdfe7dfaf5814f68c6e4b82658669ef187d90c9c55d0 AS cloudsql

# Repeated containerized tests reuse this prepared toolchain instead of
# resolving Alpine packages for every test invocation. This stage is not a
# dependency of the production image.
FROM go-base AS test-runner
ARG SCRIBE_TEST_RUNNER_FINGERPRINT
WORKDIR /app
# renovate: datasource=repology depName=alpine_3_25/build-base
ARG BUILD_BASE_VERSION=0.5-r4
# renovate: datasource=repology depName=alpine_3_25/libxml2-utils
ARG LIBXML2_UTILS_VERSION=2.13.9-r5
RUN apk add --no-cache \
    build-base="${BUILD_BASE_VERSION}" \
    libxml2-utils="${LIBXML2_UTILS_VERSION}"
LABEL org.libops.scribe.test-runner-fingerprint=${SCRIBE_TEST_RUNNER_FINGERPRINT}

FROM go-base AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    go mod download

COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build,sharing=locked \
    --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    CGO_ENABLED=0 GOOS=linux go build -tags remoteocr -o /out/scribe-api ./cmd/api \
    && CGO_ENABLED=0 GOOS=linux go build -tags remoteocr -o /out/scribe-worker ./cmd/worker \
    && CGO_ENABLED=0 GOOS=linux go build -tags remoteocr -o /out/scribe-migrate ./cmd/migrate \
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-rewrite-iiif-origin ./cmd/rewrite-iiif-origin \
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-cloudsql ./cmd/cloudsql \
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-readiness ./cmd/readiness \
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-onprem-env ./cmd/onprem-env \
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-pdf-export ./cmd/pdf-export

FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
WORKDIR /app
# renovate: datasource=repology depName=alpine_3_25/tesseract-ocr
ARG TESSERACT_VERSION=5.5.5-r0
# renovate: datasource=repology depName=alpine_3_25/ca-certificates
ARG CA_CERTIFICATES_VERSION=20261020-r0
# renovate: datasource=repology depName=alpine_3_25/curl
ARG CURL_VERSION=8.24.0-r0
# renovate: datasource=repology depName=alpine_3_25/jq
ARG JQ_VERSION=1.8.2-r0
# renovate: datasource=repology depName=alpine_3_25/openssl
ARG OPENSSL_VERSION=3.5.10-r0
# renovate: datasource=repology depName=alpine_3_25/python3
ARG PYTHON3_VERSION=3.14.11-r0
# renovate: datasource=repology depName=alpine_3_25/py3-pip
ARG PY3_PIP_VERSION=26.2.1-r1
# renovate: datasource=repology depName=alpine_3_25/poppler-utils
ARG POPPLER_UTILS_VERSION=25.12.0-r1
RUN apk add --no-cache \
    ca-certificates="${CA_CERTIFICATES_VERSION}" \
    curl="${CURL_VERSION}" \
    jq="${JQ_VERSION}" \
    openssl="${OPENSSL_VERSION}" \
    python3="${PYTHON3_VERSION}" \
    py3-pip="${PY3_PIP_VERSION}" \
    poppler-utils="${POPPLER_UTILS_VERSION}" \
    tesseract-ocr="${TESSERACT_VERSION}" \
    tesseract-ocr-data-afr="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ara="${TESSERACT_VERSION}" \
    tesseract-ocr-data-aze="${TESSERACT_VERSION}" \
    tesseract-ocr-data-bel="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ben="${TESSERACT_VERSION}" \
    tesseract-ocr-data-bul="${TESSERACT_VERSION}" \
    tesseract-ocr-data-cat="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ces="${TESSERACT_VERSION}" \
    tesseract-ocr-data-chi_sim="${TESSERACT_VERSION}" \
    tesseract-ocr-data-chi_tra="${TESSERACT_VERSION}" \
    tesseract-ocr-data-chr="${TESSERACT_VERSION}" \
    tesseract-ocr-data-dan="${TESSERACT_VERSION}" \
    tesseract-ocr-data-deu="${TESSERACT_VERSION}" \
    tesseract-ocr-data-eng="${TESSERACT_VERSION}" \
    tesseract-ocr-data-enm="${TESSERACT_VERSION}" \
    tesseract-ocr-data-epo="${TESSERACT_VERSION}" \
    tesseract-ocr-data-equ="${TESSERACT_VERSION}" \
    tesseract-ocr-data-est="${TESSERACT_VERSION}" \
    tesseract-ocr-data-eus="${TESSERACT_VERSION}" \
    tesseract-ocr-data-fin="${TESSERACT_VERSION}" \
    tesseract-ocr-data-fra="${TESSERACT_VERSION}" \
    tesseract-ocr-data-frk="${TESSERACT_VERSION}" \
    tesseract-ocr-data-frm="${TESSERACT_VERSION}" \
    tesseract-ocr-data-glg="${TESSERACT_VERSION}" \
    tesseract-ocr-data-grc="${TESSERACT_VERSION}" \
    tesseract-ocr-data-heb="${TESSERACT_VERSION}" \
    tesseract-ocr-data-hin="${TESSERACT_VERSION}" \
    tesseract-ocr-data-hrv="${TESSERACT_VERSION}" \
    tesseract-ocr-data-hun="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ind="${TESSERACT_VERSION}" \
    tesseract-ocr-data-isl="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ita="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ita_old="${TESSERACT_VERSION}" \
    tesseract-ocr-data-jpn="${TESSERACT_VERSION}" \
    tesseract-ocr-data-kan="${TESSERACT_VERSION}" \
    tesseract-ocr-data-kat="${TESSERACT_VERSION}" \
    tesseract-ocr-data-khm="${TESSERACT_VERSION}" \
    tesseract-ocr-data-kor="${TESSERACT_VERSION}" \
    tesseract-ocr-data-lat="${TESSERACT_VERSION}" \
    tesseract-ocr-data-lav="${TESSERACT_VERSION}" \
    tesseract-ocr-data-lit="${TESSERACT_VERSION}" \
    tesseract-ocr-data-mal="${TESSERACT_VERSION}" \
    tesseract-ocr-data-mkd="${TESSERACT_VERSION}" \
    tesseract-ocr-data-mlt="${TESSERACT_VERSION}" \
    tesseract-ocr-data-msa="${TESSERACT_VERSION}" \
    tesseract-ocr-data-nld="${TESSERACT_VERSION}" \
    tesseract-ocr-data-nor="${TESSERACT_VERSION}" \
    tesseract-ocr-data-osd="${TESSERACT_VERSION}" \
    tesseract-ocr-data-pol="${TESSERACT_VERSION}" \
    tesseract-ocr-data-por="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ron="${TESSERACT_VERSION}" \
    tesseract-ocr-data-rus="${TESSERACT_VERSION}" \
    tesseract-ocr-data-slk="${TESSERACT_VERSION}" \
    tesseract-ocr-data-slv="${TESSERACT_VERSION}" \
    tesseract-ocr-data-spa="${TESSERACT_VERSION}" \
    tesseract-ocr-data-spa_old="${TESSERACT_VERSION}" \
    tesseract-ocr-data-sqi="${TESSERACT_VERSION}" \
    tesseract-ocr-data-srp="${TESSERACT_VERSION}" \
    tesseract-ocr-data-swa="${TESSERACT_VERSION}" \
    tesseract-ocr-data-swe="${TESSERACT_VERSION}" \
    tesseract-ocr-data-tam="${TESSERACT_VERSION}" \
    tesseract-ocr-data-tel="${TESSERACT_VERSION}" \
    tesseract-ocr-data-tgl="${TESSERACT_VERSION}" \
    tesseract-ocr-data-tha="${TESSERACT_VERSION}" \
    tesseract-ocr-data-tur="${TESSERACT_VERSION}" \
    tesseract-ocr-data-ukr="${TESSERACT_VERSION}" \
    tesseract-ocr-data-vie="${TESSERACT_VERSION}"
COPY config/pdf/requirements.txt /app/pdf-requirements.txt
RUN python3 -m venv /opt/pdf \
    && /opt/pdf/bin/pip install --no-cache-dir --require-hashes --only-binary=:all: -r /app/pdf-requirements.txt
RUN addgroup -g 10001 appuser && adduser -D -u 100 -G appuser appuser
COPY --from=builder /out/scribe-api /app/scribe-api
COPY --from=builder /out/scribe-worker /app/scribe-worker
COPY --from=builder /out/scribe-migrate /app/scribe-migrate
COPY --from=builder /out/scribe-rewrite-iiif-origin /app/scribe-rewrite-iiif-origin
COPY --from=builder /out/scribe-cloudsql /app/scribe-cloudsql
COPY --from=builder /out/scribe-readiness /app/scribe-readiness
COPY --from=builder /out/scribe-onprem-env /app/scribe-onprem-env
COPY --from=cloudsql /cloud-sql-proxy /cloud-sql-proxy
COPY --from=builder /out/scribe-pdf-export /app/scribe-pdf-export
COPY --from=scyllaridae /app/scyllaridae /app/scyllaridae
COPY config/pdf/scyllaridae.yml /app/scyllaridae.yml
COPY docker-entrypoint.sh /app/docker-entrypoint.sh
RUN chmod 755 /app/docker-entrypoint.sh \
    && mkdir -p /app/uploads /app/cache \
    && chown -R appuser:appuser /app
COPY config.yaml /etc/scribe/config.yaml
USER appuser
EXPOSE 8080
ENTRYPOINT ["/app/docker-entrypoint.sh"]
