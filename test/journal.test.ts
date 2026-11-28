import assert from "node:assert/strict";
import { appendFile, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { JournalTail } from "../src/journal.ts";

test("journal reads complete lines and commits its cursor explicitly", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-journal-"));
  const journal = join(root, "events.jsonl");
  const tail = new JournalTail(journal, join(root, "cursor.json"));
  const event = {
    id: "event-1",
    kind: "input",
    agentId: "agent-1",
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "hello",
    createdAt: new Date().toISOString(),
  };

  await writeFile(journal, `${JSON.stringify(event).slice(0, -1)}`);
  assert.deepEqual((await tail.read()).events, []);
  await appendFile(journal, "}\n");

  const first = await tail.read();
  assert.equal(first.events.length, 1);
  assert.deepEqual((await tail.read()).events, first.events);
  await first.commit();
  assert.deepEqual((await tail.read()).events, []);

  await appendFile(journal, `${JSON.stringify({ ...event, id: "event-2" })}\n`);
  const second = await tail.read();
  assert.deepEqual(second.events.map((item) => item.id), ["event-2"]);
  await second.commit();

  await appendFile(journal, `${JSON.stringify({ ...event, id: "event-3", kind: "answer", inquiryId: "inquiry-1" })}\n`);
  const third = await tail.read();
  assert.equal(third.events[0]?.inquiryId, "inquiry-1");
  await third.commit();
});
