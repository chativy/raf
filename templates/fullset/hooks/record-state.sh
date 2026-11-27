#!/bin/sh
set -eu

printf '%s\t%s\t%s\t%s\t%s\n' \
  "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" \
  "$REACTIVEFUSE_JOB" \
  "$REACTIVEFUSE_PREVIOUS_STATE" \
  "$REACTIVEFUSE_STATE" \
  "$REACTIVEFUSE_REASON" \
  >> state-history.log
