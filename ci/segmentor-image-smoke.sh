#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${1:?Provide the segmentor image to test}"
docker run --rm --network none --tmpfs /tmp:rw,nosuid,nodev,size=1g \
  --mount "type=bind,src=${root_dir}/config/readiness-smoke.png.base64,dst=/tmp/fixture.base64,readonly" \
  --entrypoint /bin/sh "$image" -ec '
    base64 -d /tmp/fixture.base64 > /tmp/layout-smoke.png
    paddleocr layout_detection -i /tmp/layout-smoke.png \
      --model_name PP-DocLayoutV3 --model_dir /models/pp-doclayout-v3 \
      --device cpu --save_path /tmp/layout-smoke
    grep -q "\"boxes\"" /tmp/layout-smoke/*.json
    for model in /models/kraken/*.mlmodel; do
      if [ "$model" = "/models/kraken/${KRAKEN_SEGMENTATION_MODEL}" ]; then continue; fi
      timeout 240 kraken --threads 1 --no-subline-segmentation \
        -t /app/kraken-ocr.json.jinja -i /tmp/layout-smoke.png /tmp/kraken-smoke.json \
        segment -bl -i "/models/kraken/${KRAKEN_SEGMENTATION_MODEL}" ocr -m "$model"
      grep -q "\"cuts\"" /tmp/kraken-smoke.json
      grep -q "\"text\"" /tmp/kraken-smoke.json
    done
  '
