# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS go-base
FROM islandora/scyllaridae:7@sha256:60cdaf50484ec1f6ec1d62626d682acb6bdd38d309591bc33a47e5075b66ad53 AS scyllaridae
FROM gcr.io/cloud-sql-connectors/cloud-sql-proxy:2.28.2@sha256:e2f76afa419dafa07229fdfe7dfaf5814f68c6e4b82658669ef187d90c9c55d0 AS cloudsql

# Repeated containerized tests reuse this prepared toolchain instead of
# resolving Alpine packages for every test invocation. This stage is not a
# dependency of the production image.
FROM go-base AS test-runner
ARG SCRIBE_TEST_RUNNER_FINGERPRINT
WORKDIR /app
RUN apk add --no-cache \
    build-base=0.5-r4 \
    libxml2-utils=2.13.9-r5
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
    && CGO_ENABLED=0 GOOS=linux go build -o /out/scribe-pdf-export ./cmd/pdf-export

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
WORKDIR /app
RUN apk add --no-cache \
    ca-certificates=20261020-r0 \
    curl=8.23.0-r0 \
    jq=1.8.2-r0 \
    openssl=3.5.10-r0 \
    python3=3.14.11-r0 \
    py3-pip=26.1.2-r1 \
    poppler-utils=25.12.0-r1 \
    tesseract-ocr=5.5.2-r0
COPY config/tesseract-language-packages.txt /tmp/tesseract-language-packages.txt
RUN xargs apk add --no-cache </tmp/tesseract-language-packages.txt \
    && rm /tmp/tesseract-language-packages.txt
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
