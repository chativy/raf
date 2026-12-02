# Reactive Agent Filesystem Plan (RAF)

Status: filesystem, nested identities, and Pi Durable bridge core implemented

## Product

RAF exposes a filesystem-driven agent interface backed by Pi Durable.
A user prepares an agent directory, writes a prompt, watches response files,
continues the agent through one input file, and answers inquiries through that
same input file.

The Go daemon owns the filesystem and event journal. A TypeScript bridge owns Pi
Durable sessions, model calls, tools, and skills.

`raf mount` launches a detached mount daemon. The daemon starts the bridge,
checks it before event dispatch and every five seconds, and restarts it when
needed. Preflight distinguishes active, absent, and stale mountpoints; stale
FSKit mounts are force-unmounted before recreation. `raf unmount` terminates the
daemon group and force-unmounts any remaining mount. `raf list` reports daemon,
bridge, and mount state by scanning macFUSE mountpoints and checking the sibling
`.rafstate/<mount-name>/` state directory, without a registry or marker file.

`raf tui` is a minimal line-oriented client run from an agent directory. It
appends messages to `input`, tails `response.jsonl`, shows status in its prompt,
and supports inquiry answers and basic history/status commands. It does not
write the initial `prompt`.

An external `umount` also stops the bridge and daemon through mount-loss
detection. Daemon metadata and the bridge lock are removed.

## Agent Layout

```text
mount/
├── agents/
│   └── agent-001/
│       ├── .template
│       ├── config.json
│       ├── prompt
│       ├── input
│       ├── crontab
│       ├── cron.jsonl
│       ├── cancel
│       ├── response.jsonl
│       ├── response.md
│       ├── inquiry
│       ├── upper/
│       │   └── crontab
│       ├── status.json
│       ├── done
│       └── agents/
│           └── child-001/
│               ├── config.json
│               ├── prompt
│               └── agents/
└── by-status/
    ├── setup/
    ├── queued/
    ├── running/
    ├── waiting/
    ├── done/
    ├── failed/
    └── canceled/
```

`agents/<agent-id>` is the canonical path. `by-status` is a read-only logical view.
Each agent appears under exactly one current status. The status view must not be
used as the agent's cwd.

Agent identity is hierarchical. A child stored as
`agents/actual/agents/child-001` has the semantic path `actual/child-001` in
events and status views. The reserved `agents/` directory is outside the
working overlay.

## Execution Identity

Each agent receives a persistent UID/GID from the configured pool, currently
`45000-45999`. Allocations live in
`<state-root>/.raf/identities.json`. `npm run up` derives the state root from
the mount basename under `.rafstate/`, for example `.rafstate/mount-a/`.

Creation permission and ownership are separate:

- A user can create a top-level agent or a nested administrative agent.
- A parent agent can create only its direct children.
- The new execution identity owns the agent from creation.
- The creator receives provisioning write access while status is `setup`.
- `prompt` close changes status to `queued`, activates the identity, and
  revokes creator write access.
- The parent can read child status and results after activation, but cannot
  modify or send input to the child.
- A child cannot access its parent or siblings.

The bridge owns all agent runtimes in one process. It launches coding tools
through the installed setuid
`/usr/local/libexec/raf-exec`. The helper accepts no arbitrary command:
it derives the agent path from state, validates the identity range, and starts a
trusted temporary tool runner with the allocated UID/GID. The
macFUSE daemon and bridge always run as the normal user.

FSKit currently mounts with `noowners`. The daemon returns the allocated UID
and GID in FUSE attributes and enforces access using caller UID, but macOS
`stat` may normalize the displayed owner to the mount user. `status.json`
records the authoritative owner and creator identities.

## Configuration

`.template` selects the lower directory and supplies the initial `config.json`:

```json
{
  "version": 1,
  "mode": "one-shot",
  "model": {
    "provider": "openai",
    "modelId": "gpt-5.4-mini",
    "thinkingLevel": "medium",
    "baseUrl": "https://gateway.example",
    "authToken": "optional-bearer-token"
  },
  "tools": ["shell", "read", "image", "write"],
  "skills": "all",
  "maxTurns": 50,
  "stateCommands": {
    "running": ["./hooks/running.sh"],
    "waiting": ["./hooks/waiting.sh"],
    "done": ["./hooks/done.sh"]
  }
}
```

`.template` is an agent-local bootstrap file. Its trimmed, non-empty contents
select the lower directory. The logical agent config resolves from
`upper/config.json` first and the template second. A template may omit
`config.json`, in which case the user creates it in the agent root. An empty file
uses the agent-local working set, where user-created files and config live
directly in `upper/`.

If no config exists, the runtime uses defaults and resolves the model from
`RAF_MODEL_*` or `ANTHROPIC_MODEL`. A non-empty `prompt` in the
selected template is copied to the agent root and committed when `.template`
closes.

`model.baseUrl` selects an Anthropic-compatible endpoint. `model.authToken`
supplies Bearer authentication ahead of `model.apiKey` and ambient
credentials. The file is visible to the agent, so environment credentials
remain preferable for secrets.

The lower directory is read-only. The current agent receives a writable upper
layer and the agent directory itself is the merged view. `~/` is expanded before
resolution. If the lower tree contains the state root or mount point, those
runtime paths are excluded from lookup, listing, copy-up, creation, and rename.
A template inside either runtime path is rejected.

Creating an agent leaves `.template` empty and starts in the standalone working
set mode.

The filesystem exposes the agent directory as a live overlay. Reads fall through
to lower; writes copy the affected path into upper. Deletions create whiteout
markers in upper instead of modifying lower.

After a status transition, the command configured under `stateCommands[target]`
runs with the agent directory as cwd. It receives the standard state arguments
and matching `RAF_*` environment variables.

Worker-bound configuration (`model`, `tools`, and `skills`) is fixed when the
runtime starts. `stateCommands` is re-read from the logical config on every
status transition, so hook changes apply from the next transition.

The cached overlay records the `.template` bootstrap and effective config
source metadata. A write or atomic rename is detected on the next namespace
access, which rebuilds the layers once; ordinary file operations reuse the
cache.

## Control File Semantics

### prompt

`prompt` is a persistent normal file.

```text
open/write
→ final flush/close
→ validate referenced files
→ set status queued
→ start one Durable run
```

The prompt remains readable after the run starts. A prompt close is idempotent
by agent ID, content hash, and run ID.

### input

`input` is the single append-only control file for user messages after the
initial prompt.

```text
append/write
→ daemon observes each complete newline
→ route by current state
→ append one journal event
```

During an inquiry wait, the next complete line appends an answer event carrying
the current inquiry ID. In `queued`, `running`, or a parked-tool `waiting`
state, it appends a normal input event. After `done`, it removes the completion
marker, sets status to `running`, and starts another Durable turn in the same
conversation. `input` is unavailable in `setup`, `failed`, and `canceled`.
Valid JSON is preserved as structured data; other content is wrapped as
`{"text": "<contents>"}`.

The daemon tails the physical append file and commits complete lines in file
order. Concurrent producers must use append mode and emit one complete
newline-delimited record per message. This avoids relying on FSKit open/close
handle boundaries, which can be shared across concurrent writers.

### cancel

`cancel` is visible only for `queued`, `running`, or `waiting`. A non-empty
write-close supplies the cancellation reason; an empty write uses `user
canceled`. The daemon records `status=canceled`, appends a cancel event, and
the bridge aborts the active Durable conversation before closing its runtime.

### inquiry

The agent-level `inquiry` file is a read-only view of the current `ask_user`
question. It is visible only during an inquiry wait. Answers are written to
`input`: one JSON value, as in a single JSONL record, passes the parsed value to
the tool; other content is wrapped as `{"text": "<contents>"}`. Every question
and answer is recorded in `response.jsonl`, and `inquiry` is hidden after the
wait ends.

### done

`done` is written atomically only after the final response, overlay outputs,
usage, and Durable run state are committed. Durable state remains authoritative.

### crontab

`crontab` is a logical overlay file. Lookup order is `upper/crontab`, template
lower, the legacy agent-root file, then a comments-only built-in template.
Writes and atomic replacement copy the result into `upper` without modifying
the lower directory.

The bridge parses standard five-field entries with lists, ranges, steps, month
and weekday names. `@reboot` and the common `@hourly` through `@yearly` aliases
are supported. It reloads each agent's file on its next minute check. An
invalid file is ignored as a whole and the parse error goes to the daemon log.

Scheduled commands run in `work/` under the agent execution identity. Crontab
environment assignments apply to later entries, and RAF adds `RAF_AGENT` and
`RAF_AGENT_DIR`. Execution start/end records append to `cron.jsonl`; cron does
not change agent status or submit a Durable prompt. Missed runs are not replayed
while the bridge is down.

## Status

User-visible statuses:

- `setup`: configuration and files are being prepared
- `queued`: prompt committed, waiting for runtime or attachments
- `running`: the agent is active
- `waiting`: waiting for a client tool, inquiry, approval, or retry
- `done`: completed successfully
- `failed`: terminal failure
- `canceled`: canceled by a user or system policy

Detailed waiting reasons live in `status.json` and do not create additional
top-level folders.

Status views preserve the agent hierarchy. Each agent node is a directory whose
`.agent` entry links to the canonical agent:

```text
by-status/queued/actual/child-001/.agent
→ ../../../../agents/actual/agents/child-001
```

Only the owning identity, its creator while provisioning, its parent for
read-only access, and the administrator can see the node.

## Trigger Rules

- File creation alone does not start an agent.
- `prompt` starts on final write-close after all explicit `@path` references
  validate.
- A generic `@path` resolves only inside the agent or its configured lower view.
- A missing or ambiguous attachment leaves the agent in `queued`; the host never
  guesses silently.
- The agent may use the shell tool to resolve an unqualified filename mentioned
  in prose.
- FUSE write callbacks stage bytes; close callbacks commit control events.
- FUSE callbacks never wait synchronously for a model or Pi Durable run.
- The bridge evaluates `crontab` independently of prompt events, once per
  matching local minute.

## Overlay

```text
lower: directory named by `.template` (read-only)
upper: agents/<agent-id>/upper
view:  agents/<agent-id>
```

Required operations:

- fallback lookup: upper, then lower
- copy-up on write, truncate, metadata change, or rename
- whiteouts for lower-only deletion
- merged directory listings
- lower path and symlink escape protection
- pinned lower snapshot ID and content hash per run

Logical `config.json` and `crontab` use the overlay. Runtime control files
remain outside it and are hidden from the agent.

## Tools and Pi Durable

Each agent is a Pi Durable conversation. The prompt creates the primary run.

- Server tools execute in `ToolTask` with `cwd=agents/<id>/work`; `work` is
  created automatically.
- Client tools park on typed signals.
- Client results contain artifact IDs, not large binary values.
- Server and client executor endpoints default to built-in implementations.
- Executor role and version are pinned in the tool-call record.

## Bridge

The TypeScript bridge owns a durable cursor over
`.raf/events.jsonl`. A complete JSONL record is acknowledged only after
it is admitted by the bridge. One bridge process owns every agent's Durable
runtime and session; coding tool calls use short-lived helper processes.

`raf mount` builds and launches the Go mount controller. The controller mounts
the filesystem, starts the bridge, checks it before event dispatch and every
five seconds, and restarts it when needed. On shutdown the controller stops the
bridge before unmounting. The launcher only provides fallback mountpoint and
bridge-lock cleanup.

- Prompt and input event IDs are Durable `requestId` values.
- The bridge opens JSONL storage under `.raf/sessions/`.
- `LiveDoc` updates `response.md`; committed tool start, status, and end records
  append to `response.jsonl`.
- Settled submissions append answers and write `done` when all active work ends.
- `ask_user` writes the hidden current question, exposes it through the
  read-only `inquiry` view, records the question in `response.jsonl`, parks on a
  typed Durable signal, and wakes when `input` submits its answer.
- Coding tools are launched through `raf-exec` when a privileged launch path is
  configured.
- Bash-created processes that remain after the tool call are tracked by agent
  UID in `.raf/processes.json`.
- Process exit appends an `input` message to the owning agent; intentional
  unmount stops jobs and the next bridge start restores desired-running jobs.
- `raf ps` and `raf kill` use the bridge control socket.
- A bridge cron scheduler reads agent `crontab` files, executes due commands
  through the agent identity, and records results in `cron.jsonl`.

## Skills

System skills come from `~/.pi/skills` and `RAF_SYSTEM_SKILLS`; agent
skills come from `skills/**/SKILL.md` in the agent view. The default policy
combines both sources. The system prompt lists each source, name, description,
and path; the agent reads the matching file with the normal `read` tool when
needed.

## Images and Other Blobs

- Images in the lower directory are read-only; generated or modified images go
  to the upper layer.
- The FUSE daemon validates MIME, size, dimensions, and content hash.
- Image bytes are stored as artifacts; signals and JSON events carry artifact
  IDs.
- Vision-capable models receive normalized images. Other models receive OCR or
  captions, or use a tool to inspect the artifact.
- Shell can locate files but does not make image pixels visible to the model.

## Failure and Recovery

- FUSE operations append a change journal record after completion.
- The bridge maintains a durable cursor.
- Prompt and input partial writes never trigger work.
- Reopening the mount reconciles the status view from Durable and local status
  records.
- Unmount stops new triggers, drains current filesystem operations, commits the
  journal, and then detaches the runtime. It does not erase the session.

## Implementation Phases

1. Complete: configuration, status model, control buffers, reference parsing
2. Complete: agent preparation and isolated upper workspace
3. Complete: FSKit mount and close-triggered prompt/input events
4. Complete: logical `by-status` views in the FUSE namespace
5. Complete: live lower/upper overlay with copy-up and whiteouts
6. Complete: nested agents, execution identities, provisioning revocation
7. Complete: Pi Durable bridge, prompt/input routing, inquiry answers, done output
8. Complete: per-agent cron parsing, execution, overlay defaults, and logs
9. Next: privileged end-to-end launch validation and client/server tool routing
10. Then: artifacts, image processors, and recovery failure injection

## Filesystem Slice Acceptance

- `.template` contents resolve safely.
- `.template` directory contents appear through the merged agent view.
- Modifying the agent workspace does not modify the configured lower directory.
- Copy-up changes only upper; deletion uses a whiteout.
- status records are written atomically.
- status aliases expose agents under their current status.
- explicit `@path` references are parsed without claiming ownership of arbitrary
  prose paths.
- prompt commits after writer close.
- input commits each complete newline record in file order.
- crontab uses upper, then lower, then the comments-only fallback.
- crontab writes copy up without changing lower.
- due cron commands run under the agent identity and append start/end records.
- user-created and parent-created agents allocate distinct execution identities.
- creator write access is revoked when the prompt is committed.
- nested agents appear under their semantic paths in events and status views.
