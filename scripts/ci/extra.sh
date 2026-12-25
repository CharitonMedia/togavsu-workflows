#!/bin/sh
set -eu
# A real browser: the links to core pages, in a frame with the core's sandbox list.
node --test scripts/ci/frame-links.browser.test.cjs
# Documents is imported by the acceptance tests only: the shipped binary must not depend on it.
if go list -deps ./cmd/workflows | grep -q 'togavsu-documents'; then
  echo 'cmd/workflows depends on togavsu-documents' >&2
  exit 1
fi
