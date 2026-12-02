import assert from "node:assert/strict";
import test from "node:test";
import { cronMatches, parseCrontab } from "../src/crontab.ts";

test("five-field crontab expressions support ranges, lists, steps, and names", () => {
  const [entry] = parseCrontab(`
PATH=/custom/bin
TOKEN="scheduled"
*/5 9-17 * JAN MON-FRI printf '%s' "$TOKEN"
`);
  assert(entry !== undefined);
  assert.equal(entry.environment.PATH, "/custom/bin");
  assert.equal(entry.environment.TOKEN, "scheduled");
  assert.equal(entry.command, `printf '%s' "$TOKEN"`);
  assert.equal(cronMatches(entry, new Date(2026, 0, 5, 9, 5)), true);
  assert.equal(cronMatches(entry, new Date(2026, 0, 5, 9, 6)), false);
  assert.equal(cronMatches(entry, new Date(2026, 0, 4, 9, 5)), false);
});

test("day-of-month and day-of-week use cron OR semantics when both are restricted", () => {
  const [entry] = parseCrontab("0 0 1 * MON monthly-or-monday\n");
  assert(entry !== undefined);
  assert.equal(cronMatches(entry, new Date(2026, 0, 1, 0, 0)), true);
  assert.equal(cronMatches(entry, new Date(2026, 0, 5, 0, 0)), true);
  assert.equal(cronMatches(entry, new Date(2026, 0, 6, 0, 0)), false);
});

test("aliases and Sunday 7 are parsed", () => {
  const entries = parseCrontab(`
@reboot start-worker
0 0 * * 7 sunday
`);
  assert.equal(entries[0]?.reboot, true);
  assert.equal(entries[1]?.schedule, "0 0 * * 7");
  assert.equal(cronMatches(entries[1]!, new Date(2026, 0, 4, 0, 0)), true);
});

test("an invalid crontab reports its line", () => {
  assert.throws(
    () => parseCrontab("60 * * * * invalid\n"),
    /crontab line 1: invalid minute value 60/,
  );
  assert.throws(
    () => parseCrontab("*/0 * * * * invalid\n"),
    /crontab line 1: invalid minute step 0/,
  );
  assert.throws(
    () => parseCrontab("/5 * * * * invalid\n"),
    /crontab line 1: invalid minute value/,
  );
});
