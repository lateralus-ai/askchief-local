#!/bin/sh
# The Windows program's icon and version resource (cmd/askchief-bridge/
# rsrc_windows_*.syso, which go build links into the .exe): the Ask Chief
# logo (assets/askchief.ico), "Ask Chief bridge" by Lateralus, and the
# version given (the release's tag; 0.0.0 for the committed files).
set -eu
version="${1:-0.0.0}"
version="${version#v}"
cd "$(dirname "$0")/../cmd/askchief-bridge"
go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json --out rsrc \
  --arch amd64,arm64 --product-version "$version" --file-version "$version"
