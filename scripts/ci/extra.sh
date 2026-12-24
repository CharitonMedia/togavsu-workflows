#!/bin/sh
set -eu
# A real browser: the links to core pages, in a frame with the core's sandbox list.
node --test scripts/ci/frame-links.browser.test.cjs
