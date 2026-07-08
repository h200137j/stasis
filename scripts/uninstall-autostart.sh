#!/usr/bin/env bash
set -euo pipefail
FILE="$HOME/.config/autostart/stasis.desktop"
if [ -f "$FILE" ]; then
    rm "$FILE"
    echo "Removed $FILE"
else
    echo "No autostart entry found at $FILE"
fi
