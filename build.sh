#!/bin/bash
# Build gsearch-cli via Taskfile
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

if ! command -v task >/dev/null 2>&1; then
	echo "Error: task is not installed (https://taskfile.dev)" >&2
	echo "  Example: ./build.sh" >&2
	echo "  Or run:  task build" >&2
	exit 1
fi

exec task build "$@"
