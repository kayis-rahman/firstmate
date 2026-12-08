#!/usr/bin/env bash
# Run 3D mesh, 3D texture, or video models on an on-demand Colab GPU.
# Usage: fm-colab-gpu.sh <mesh|texture|video|sweep> [options]  (--help for all)
# Build once with bin/fm-go-pilot-build.sh. Doc: docs/colab-gpu.md.
set -eu
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
exec "$SCRIPT_DIR/go-pilot/colab-gpu" "$@"
