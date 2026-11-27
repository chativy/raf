#!/bin/sh
set -eu

printf '%s\t%s\t%s\t%s\t%s\n' \
  "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" \
  "$RAF_AGENT" \
  "$RAF_PREVIOUS_STATE" \
  "$RAF_STATE" \
  "$RAF_REASON" \
  >> state-history.log
