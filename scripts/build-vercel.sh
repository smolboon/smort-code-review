#!/usr/bin/env bash

# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 smolboon / smort-code-review Contributors

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

npm --prefix pages install --no-audit --no-fund
npm --prefix pages run build

rm -rf _site
mkdir -p _site
cp -r pages/dist/* _site/
cp pages/logo.svg _site/logo.svg
cp install.sh _site/install.sh
cp install.ps1 _site/install.ps1

if [ -d schema ]; then
  cp -r schema _site/schema
fi

test -f _site/index.html
test -f _site/install.sh
test -f _site/install.ps1
sh -n _site/install.sh
echo "Vercel output assembled in _site/"
