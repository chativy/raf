# Reactive Agent Filesystem (RAF)

Reactive Agent Filesystem (RAF) is a filesystem interface for reactive Pi Durable agents. An
agent directory under `agents/` merges a read-only lower directory with an agent-local upper
directory.

## Overview

RAF exists to give agents a uniform way to access the rest of the system. Today, Pi Durable supplies
the underlying agent runtime as an SDK. The long-term goal is to turn that runtime into an
operating-system capability available to every application.

The filesystem is the right abstraction for that role. It is mature, universally available, and
already understood by software written in any language. Agents cannot reasonably absorb every
capability, and turning each one into a built-in tool would produce a closed, ever-growing surface.
RAF instead makes the filesystem the integration boundary: external capabilities appear to agents
as files and directories, while remaining usable by conventional applications.

The detailed design is in [PLAN.md](PLAN.md).

## Current Scope

Implemented:

- macFUSE FSKit mount
- canonical nested agent paths
- persistent per-agent execution UID/GID allocation
- creator and execution-owner separation
- parent-created and user-created subagents
- merged lower/upper agent-root overlay with copy-up and whiteouts
- `prompt` preparation file plus input-triggered durable event journal
- always-visible append-only `input` message file
- per-agent five-field `crontab` scheduling
- `cancel` write-close virtual control for active agents
- `.template` bootstrap and template-provided `config.json`
- user-level, mount-level, and agent-level system instructions
- user-level, mount-level, and agent-level skill discovery
- status records and live nested `by-status/` views
- privileged `raf-exec` launcher for agent UIDs
- single Pi Durable bridge process with in-memory runtimes for all agents
- temporary agent-UID helper processes for coding tool calls
- `response.jsonl`, `response.md`, `context.json`, `inquiry`, and `done` integration

The bridge consumes `<state-root>/.raf/events.jsonl`; the Go daemon owns
filesystem events and the TypeScript bridge owns Durable sessions and runtimes.

## Helpers and Runtime

| Component | Purpose |
| --- | --- |
| `raf` | Public command for `mount`, `unmount`, and `list`. |
| `rafd mount` | Internal detached mount controller that owns the bridge lifecycle. |
| `src/main.ts` | TypeScript bridge owning Durable runtimes for all agents. |
| `src/tool-runner.ts` | Short-lived coding tool executor launched under an agent UID. |
| `src/session-acl.ts` | Grants the bridge access to an agent-owned legacy session directory. |
| `/usr/local/libexec/raf-exec` | Root-owned setuid helper that launches tool and session-access processes under the agent UID/GID. |
| `/usr/local/libexec/raf-node` | Root-owned wrapper that executes the installed Node runtime. |
| `/usr/local/libexec/raf-node-bin` | Root-owned Node binary copied from the Node used during helper installation. |
| macFUSE FSKit extension | macOS kernel integration used by `rafd`. |

Runtime locations:

| Path | Contents |
| --- | --- |
| `mount/agents/` | Canonical agent filesystem namespace. |
| `mount/skills/` | Mount-level skills writable by the mount creator. |
| `mount/by-status/` | Read-only virtual status view. |
| `.rafstate/<mount-name>/agents/` | Persistent agent backing directories for that mount. |
| `.rafstate/<mount-name>/.raf/mount.json` | Canonical mount path bound to the state instance. |
| `.rafstate/<mount-name>/.raf/identities.json` | Allocated creator and execution identities. |
| `.rafstate/<mount-name>/.raf/events.jsonl` | Filesystem trigger journal. |
| `.rafstate/<mount-name>/.raf/bridge-cursor.json` | Last committed journal offset. |
| `.rafstate/<mount-name>/.raf/bridge.lock` | Single bridge instance lock. |
| `.rafstate/<mount-name>/.raf/bridge.sock` | Process listing and kill control socket. |
| `.rafstate/<mount-name>/.raf/processes.json` | Background process records and restart policy. |
| `.rafstate/<mount-name>/.raf/system.md` | Backing file for the mount-level system prompt. |
| `.rafstate/<mount-name>/.raf/skills/` | Backing store for mount-level skills. |
| `.rafstate/<mount-name>/.raf/sessions/` | Pi Durable JSONL session stores. |
| `.rafstate/<mount-name>/.raf/contexts/` | Provider-context snapshots exposed as `context.json`. |
| `.rafstate/<mount-name>/.raf/rafd` | Built mount-controller binary for the instance. |
| `.rafstate/<mount-name>/.raf/daemon.json` | Daemon PID, mount path, start time, and log path. |
| `.rafstate/<mount-name>/.raf/daemon.log` | Detached mount-controller and bridge log. |
| `.rafstate/<mount-name>/agents/.../cron.jsonl` | Cron execution start, completion, exit code, and output records. |
| `.rafstate/<mount-name>/agents/.../inquiries/current.json` | Backing data for the read-only `inquiry` view. |

## Requirements

- macOS with macFUSE 5.3 or newer
- FSKit file-system extension enabled in System Settings
- Node.js 22.19 or newer
- Go 1.25 or newer only for development or building the package

## Install

Install macFUSE 5.3 or newer and enable its FSKit extension in System Settings
before installing RAF.

### Homebrew

```bash
brew tap chativy/raf https://github.com/chativy/raf
brew install chativy/raf/raf
```

Upgrade with:

```bash
brew upgrade chativy/raf/raf
```

### Release tarball

```bash
curl -LO https://github.com/chativy/raf/releases/download/v0.1.0/chativy-raf-0.1.0.tgz
npm install -g ./chativy-raf-0.1.0.tgz
```

For a tarball already on disk:

```bash
npm install -g /path/to/chativy-raf-0.1.0.tgz
```

### Source checkout

Go 1.25 or newer is required for a source checkout.

```bash
git clone https://github.com/chativy/raf.git
cd raf
npm install --ignore-scripts
./raf mount
```

### First launch

After installation, start a mount:

```bash
raf mount
raf list
```

The package includes universal macOS arm64/amd64 `rafd` and `raf-exec`
binaries. The root-owned setuid helper is installed automatically through a
single sudo prompt on the first `raf mount`.

The helper installation copies the active Node executable to
`/usr/local/libexec/raf-node-bin` and installs
`/usr/local/libexec/raf-node` as a root-owned wrapper that executes it. This
supports Homebrew, nvm, asdf, and other version-manager layouts because the
daemon, bridge, and temporary helper processes use the installed copy instead
of a version-manager path under the user's home directory. After changing Node
versions, rerun `sudo raf install-helper` and remount to refresh the copied
runtime.

The prompt runs before mounting because this helper drops each tool invocation
to the owning agent's isolated UID. Without it, RAF cannot enforce per-agent
filesystem and process permissions and will not mount.

To preinstall the helper manually:

```bash
sudo raf install-helper
```

`RAF_DISABLE_HELPER=1` is a development-only fallback: RAF runs tool calls
under the bridge user UID and prints a warning. Normal mounts require a
root-owned setuid helper.

Release packaging:

```bash
npm run formula:update
gh release create v0.1.0 chativy-raf-0.1.0.tgz
```

`formula:update` builds the release tarball, updates `Formula/raf.rb` to the
GitHub Release URL, and refreshes its SHA-256 checksum. Publishing to the npm
registry is optional. The repository itself can serve as a Homebrew tap.

## Start

```bash
raf mount
```

`raf mount` uses the mount basename as its state instance. The default `mount/`
therefore uses `.rafstate/mount/`. It builds and launches `rafd` in the
background, waits until the mount and bridge are ready, then returns to the
shell. `npm run up` is an alias for `raf mount`. Create an agent in another
terminal.

Finder displays the mounted volume using the mountpoint basename, for example
`mount` for the default mountpoint.

Multiple independent mounts can run in separate terminals:

```bash
./raf mount ./mount-a
./raf mount ./mount-b
```

Their state roots are the sibling paths `.rafstate/mount-a/` and
`.rafstate/mount-b/`. A mount basename may not collide with another canonical
mount path; the binding is stored in each instance's `.raf/mount.json`.
Templates are not managed under the state base; `.template` may point to any
user-managed directory. The mountpoint defaults to `./mount`; `--mount-root`
is also supported as the option form.

Mount control commands:

```bash
./raf mount ./mount-a
./raf list
./raf unmount ./mount-a
```

Background process commands:

```bash
./raf ps ./mount-a
./raf ps --all ./mount-a
./raf ps --exited ./mount-a
./raf kill agent-001 <job-id> ./mount-a
```

`raf ps` hides exited jobs by default. `--all` includes both active and exited
jobs; `--exited` shows only exited jobs. Job IDs are shown as the first UUID
block, and `raf kill` accepts any unique ID prefix. Outside a RAF mount, running
`raf ps` without a mountpoint queries every discovered RAF mount; inside a mount
it defaults to that mount.

For a source checkout, run `npm install --ignore-scripts` and then `./raf
mount`. The first mount prompts for sudo if the execution helper is missing.

`raf list` reads the system mount table and, for each macFUSE mountpoint,
checks the sibling `.rafstate/<mount-name>/` directory. Matching instances are
printed with their daemon and bridge state. This discovers RAF mounts without a
separate registry or marker file. `raf unmount` terminates the detached daemon
process group, waits for cleanup, and removes the instance daemon metadata.

### Agent chat TUI

Run the minimal chat client from an already bootstrapped agent directory:

```bash
cd mount/agents/agent-001
raf tui
```

Outside an agent directory, `raf tui` lists agents from the containing RAF
mount, or from all RAF mounts when run outside every mount. Use the arrow keys
and Enter to select one; `q` exits. While chatting, `Ctrl+G` or `/agents` opens
the same selector.

The prompt shows the current status, for example `[done] you>`. Every submitted
message is appended to `input`; the TUI never writes the initial `prompt`.
Responses, questions, tool commands and results, and errors are read from
`response.jsonl`. Use `/history`, `/status`, `/agents`, or `/exit` while chatting.
`raf tui --print` prints existing history and exits.

Enter submits the message. Shift+Enter or Ctrl+J inserts a newline. A multiline
paste remains one message and is submitted only when Enter is pressed. The TUI
enables bracketed paste and modified-key reporting; terminals that cannot
distinguish Shift+Enter can use Ctrl+J.

Ghostty users with a Korean IME can map the physical keys before IME handling:

```ini
keybind = shift+enter=text:\n
keybind = ctrl+c=text:\x03
keybind = ctrl+d=text:\x04
keybind = ctrl+g=text:\x07
```

Using the system unmount command is also safe:

```bash
umount /path/to/mount
```

The mount controller detects the disappeared mount, stops the bridge, removes
the bridge lock and daemon metadata, and exits. `raf unmount` remains idempotent
for a stopped instance.

Before mounting, the launcher refuses an active mount and force-unmounts a stale
inaccessible FSKit mount. `rafd` owns the bridge lifecycle: it checks the bridge
before event dispatch and every five seconds, restarting it if it exited. On
SIGINT or SIGTERM it stops the bridge, unmounts FUSE, and exits. Repeated
interrupts remain in the same idempotent cleanup path. The launcher provides
fallback bridge-lock and mountpoint cleanup. A `mkdir` failure caused by stale
mount state triggers recovery and one retry.

The helper installer is a one-time step and runs automatically before the first
mount. Do not run `raf mount` itself with `sudo`: macFUSE FSKit is registered
for the normal user, while only the execution helper needs root privileges.

```bash
mkdir mount/agents/agent-001
printf '%s\n' '../../../templates/fullset' \
  > mount/agents/agent-001/.template
$EDITOR mount/agents/agent-001/config.json
printf '%s\n' 'Summarize @./README.md' > mount/agents/agent-001/prompt
printf '%s\n' 'Start with the current request.' >> mount/agents/agent-001/input
```

Creating the agent directory leaves `.template` empty. This starts a standalone
working set: files and `config.json` created in the agent root live in its upper
layer without a template.

Delete an agent with `rm -rf mount/agents/<agent-id>`. Deletion removes the
agent workspace, its durable session under `.raf/sessions/`, and its allocated
identity. Active agents in `queued`, `running`, or `waiting` state must be
canceled first. Deleting a parent agent also removes its nested agents and
sessions.

To start an agent from a template, write its path to the agent-local `.template`
file before the prompt:

```bash
printf '%s\n' '~/aa' > mount/agents/agent-001/.template
```

The template files form the read-only lower layer. The logical agent
`config.json` is read from `upper/config.json` first and from the template
second. A template may omit `config.json`; in that case the user creates
`config.json` directly in the agent root, which stores it in `upper/config.json`.
If no config exists, the agent runtime uses the config defaults and resolves the model
from the environment.
A relative template path resolves from the agent directory, and `~/` expands to
the home directory. The bootstrap is selected from the trimmed contents of
`.template`, not from whether the file exists. An empty `.template` selects the
standalone working set instead of a template lower.

If the selected template contains a non-empty `prompt`, closing `.template`
copies that prompt to the agent root as preparation text. It does not start a
model request. The first complete line appended to `input` starts the agent,
whether or not `prompt` exists.

System skills are discovered from `~/.pi/skills` and paths listed in
`RAF_SYSTEM_SKILLS`. Agent skills are discovered from
`skills/**/SKILL.md` in the agent view. Their names, descriptions, source, and
paths are added to the agent prompt, and the agent reads the matching
`SKILL.md` with the `read` tool when the task fits.

Runtime paths belonging to RAF state and the mount point are
automatically excluded from the merged agent view when they are below the
template.

The agent directory remains the overlay root. Tool calls run with
`agents/<agent-id>/work` as cwd; `work` is created automatically and its changes
go to `agents/<agent-id>/upper`. State commands still run with the agent root as
cwd. The configured lower directory is never modified.

### POSIX Permissions on FSKit

RAF enforces file modes on the operation that performs the work: `open` checks
read and write access, directory creation checks the parent write and execute
bits, and removal checks the parent directory rather than the removed file.
`chmod` remains available to the owning execution identity.

FSKit also sends permission probes before `stat` and `unlink`, and those probes
cannot be distinguished from an application's `access(2)` call. Treat
`access(2)` as advisory on RAF mounts. Actual reads, writes, creates, renames,
and removals are still checked by RAF.

## System Prompts

RAF composes system instructions in this order:

1. Built-in RAF execution and tool instructions from `<RAF installation>/prompts/system.md`
2. User-level instructions from `~/.raf/system.md`
3. Mount-level instructions from `<mount>/system.md`
4. Agent-level preparation text from `<agent>/prompt`
5. The advertised skill index

All instruction files are optional, but a blank file contributes no section.
The user-level file applies to every RAF mount started by that user:

```bash
mkdir -p ~/.raf
cat > ~/.raf/system.md <<'EOF'
Prefer concise answers and cite repository paths.
EOF
```

The mount-level file applies only to one mount. RAF creates it as a regular file:

```bash
cat > mount/system.md <<'EOF'
This mount contains production support material.
Never modify files outside the current agent workspace.
EOF
```

The mount creator can write `system.md`; agents can read it but cannot change
it. Each file is read immediately before every model request, so edits apply
from the next request without a restart. Writing `prompt` only prepares this
agent-level instruction section; it does not submit a request.

## config.json

Each agent can have a control file at `<agent>/config.json`. It is optional; an
absent file uses the defaults below. Unknown fields are rejected. Edits made
with a direct write or atomic rename are picked up on the next agent view access.
When neither `upper/config.json` nor a selected template provides the file, the
agent view exposes a virtual regular file containing the default configuration.
Reading it does not create a backing file; opening it for writing materializes
`upper/config.json` first. Environment-derived model credentials are not written
into this generated view.

```json
{
  "version": 1,
  "mode": "one-shot",
  "model": {
    "provider": "anthropic",
    "modelId": "claude-sonnet-4-5",
    "thinkingLevel": "medium",
    "baseUrl": "https://gateway.example",
    "authToken": "optional-bearer-token"
  },
  "tools": ["shell", "read", "image", "write"],
  "skills": "all",
  "maxTurns": 50,
  "stateCommands": {
    "running": ["./hooks/running.sh"],
    "waiting": ["./hooks/waiting.sh", "--notify"],
    "failed": ["./hooks/failed.sh"],
    "done": ["./hooks/done.sh"]
  }
}
```

| Field | Accepted values | Default | Behavior |
| --- | --- | --- | --- |
| `version` | `1` | `1` | Only config schema version 1 is supported. |
| `mode` | `"one-shot"`, `"interactive"` | `"one-shot"` | Both modes currently use the same prompt/input event model. |
| `skills` | `"all"`, `"agent-only"`, `"system-only"` | `"all"` | Selects system and mount skills, agent skills, or all sources. |
| `maxTurns` | Integer `>= 0` | `0` | Validated and retained for the future turn limit; the current runtime does not forward it to Durable yet. |
| `tools` | Unique non-empty strings | `["shell", "read", "image", "write"]` | Parsed and validated; the current runtime installs helper-backed coding tools. |
| `model.provider` | `"openai"`, `"anthropic"` | `RAF_MODEL_PROVIDER`, otherwise `"anthropic"` when `ANTHROPIC_MODEL` is set, else `"openai"` | Selects the installed provider. |
| `model.modelId` | Non-empty string | `RAF_MODEL_ID` or `ANTHROPIC_MODEL` | Required here or through the environment. |
| `model.thinkingLevel` | `"off"`, `"minimal"`, `"low"`, `"medium"`, `"high"`, `"xhigh"`, `"max"` | Omitted or generated as `"medium"` | Passed to Durable when present. |
| `model.baseUrl` | URL string | `ANTHROPIC_BASE_URL` or Anthropic default | Overrides the Anthropic-compatible endpoint. |
| `model.apiKey` | Non-empty string | Environment credentials | Explicit Anthropic API key. Takes precedence over ambient credentials. |
| `model.authToken` | Non-empty string | `ANTHROPIC_AUTH_TOKEN` | Explicit Bearer token. Takes precedence over `model.apiKey` and ambient credentials. |
| `stateCommands` | Status-to-argv map | Empty | Runs a command after the target status is written. |

`model.apiKey` and `model.authToken` are readable by the agent's agent because
`config.json` is part of the agent view. Prefer environment-based credentials
when secrets must remain hidden from the agent.

### Config-only Anthropic-compatible model

The model endpoint and credentials can be fully specified in `config.json`.
No model-related environment variables are required.

```json
{
  "model": {
    "provider": "anthropic",
    "modelId": "claude-sonnet-4-5",
    "baseUrl": "https://gateway.example",
    "authToken": "gateway-bearer-token"
  }
}
```

Use `authToken` for `Authorization: Bearer`. Use `apiKey` instead when the
gateway expects Anthropic's `x-api-key` authentication. Resolution order is:

```text
baseUrl:  model.baseUrl  -> ANTHROPIC_BASE_URL -> Anthropic default
modelId:  model.modelId  -> RAF_MODEL_ID -> ANTHROPIC_MODEL
auth:     model.authToken -> model.apiKey -> ambient credentials
```

### Skills

Skill discovery uses system, mount, and agent sources by default.

| Source | Location |
| --- | --- |
| Bundled | `<RAF installation>/skills` |
| System | `~/.pi/skills` |
| System | Each directory in `RAF_SYSTEM_SKILLS` |
| Mount | `<mount>/skills` |
| Agent | `<agent>/skills` |

`RAF_SYSTEM_SKILLS` uses the platform path separator, which is `:` on macOS:

```bash
export RAF_SYSTEM_SKILLS="$HOME/shared-skills:$HOME/team-skills"
```

Configured paths are added to the default `~/.pi/skills` path. Codex-specific
directories are not searched.

The installed package's `skills/` directory is added automatically when the
bridge starts, after `RAF_SYSTEM_SKILLS` and `~/.pi/skills`. This makes bundled
skills such as `raf-usage` available to every agent without putting them in a
template.

The `skills` config field controls which sources are visible:

| Value | Behavior |
| --- | --- |
| `"all"` | System, mount, and agent skills. This is the default. |
| `"system-only"` | System and mount skills only. |
| `"agent-only"` | Agent skills only. |

Skills are files named `SKILL.md`. Frontmatter `name` and `description` are
shown in the agent prompt with `[system]`, `[mount]`, or `[agent]` and the
source path. The agent reads a matching skill through the normal `read` tool.
Reading an advertised system or mount skill outside the agent directory is
explicitly allowed.

The mount creator can add skills shared by every agent in that mount:

```bash
mkdir -p mount/skills/release-check
cat > mount/skills/release-check/SKILL.md <<'EOF'
---
name: release-check
description: Validate RAF release artifacts.
---

Run the documented checks before publishing a release.
EOF
```

Agents can read mount skills but cannot modify them. Skill discovery runs when
an agent runtime opens; restart the bridge or agent runtime to advertise newly
added mount skills.

The fullset template includes an example agent skill:

```text
templates/fullset/skills/source-summary/SKILL.md
```

`stateCommands` accepts only these target keys:

```text
setup, queued, running, waiting, done, failed, canceled
```

Each value is an argv array. The first item is the executable and the remaining
items are fixed arguments. No shell parsing is performed.

`stateCommands` is reloaded from the current logical `config.json` for every
status transition. Hook edits therefore apply from the next transition without
restarting the runtime. Runtime-bound settings such as `model`, `tools`, and
`skills` remain pinned to the agent runtime generation; changing them requires
a new runtime or bridge restart.

Status transitions can run commands configured in `stateCommands`. Commands
run with the agent directory as cwd and receive `--agent`, `--state`,
`--previous-state`, `--reason`, and `--agent-dir`, plus equivalent
`RAF_*` environment variables.

```json
{
  "stateCommands": {
    "running": ["./hooks/running.sh"],
    "waiting": ["./hooks/waiting.sh", "--notify"],
    "done": ["./hooks/done.sh"]
  }
}
```

## Subagents and Identity

A user or a running parent agent can create direct children under the parent's
reserved `agents/` directory:

```text
mount/agents/actual/
├── README.md
├── config.json
├── prompt
└── agents/
    └── child/
        ├── README.md
        ├── config.json
        └── agents/
```

Each agent receives a persistent UID/GID from the `45000-45999` range. The
creator keeps provisioning access while status is `setup`. On the first
`input` record, the agent becomes `queued`; creator write access is revoked and
the execution identity owns the agent. A parent retains read access to child
status, response, and completion files.

The allocated owner is recorded in `status.json`:

```json
{
  "status": "queued",
  "ownerUid": 45001,
  "ownerGid": 45001,
  "creatorUid": 501
}
```

The installed helper is root-owned and setuid. It accepts only a state root,
mount root, agent path, Node executable, and trusted execution script. It reads the
agent UID from `.raf/identities.json` and drops privileges before starting a
short-lived tool or session-access process.

```bash
sudo raf install-helper
```

FSKit currently mounts with `noowners`, so macOS `stat` may display the mount
user even though the FUSE protocol returns the allocated identity. The
authoritative identity remains in `status.json`; filesystem access is checked
against the caller UID by the daemon.

## Control Files

- `prompt` persists after write-close as agent-level preparation text. A
  non-empty close validates referenced `@path` files but does not submit a
  request or change the agent out of `setup`.
- `input` is the submission channel. Append one complete
  newline-terminated JSON or text record per message. The daemon tails the file
  and commits each complete line independently. During an inquiry wait the next
  line answers the current question; in `queued`, `running`, or parked-tool
  `waiting` it appends an input event; in `setup` it starts the first request;
  in `done` it starts another Durable turn. It is hidden only in `failed` and
  `canceled`.
- `crontab` schedules shell commands for the agent using standard five-field
  cron syntax. Commands run in `work/` under the agent execution identity.
- `cron.jsonl` records scheduled command start and end events, including the
  exit code and retained output.
- `inquiry` is a read-only virtual file. It shows the current `ask_user`
  question only during an inquiry wait. Write answers to `input`, not here.
- `context.json` is a read-only virtual file containing the exact committed
  `messages` array that Durable will pass to the next provider request. The
  bridge refreshes an atomic snapshot as context changes; each new open reads
  the latest snapshot. It includes system instructions, retained user messages,
  assistant content, tool calls, and tool results without RAF reformatting
  them. An already-open descriptor remains fixed to the snapshot it opened.
- `.template` is an agent-local bootstrap file. Its trimmed, non-empty contents
  select the overlay lower directory and make the template's `config.json` the
  initial logical agent config. If that template has a non-empty `prompt`, it is
  copied to the agent prompt as preparation text and waits for `input`. An
  empty value uses the agent-local working set.
- `cancel` is visible only while status is `queued`, `running`, or `waiting`.
  Write and close a reason, or write an empty file, to move the agent to
  `canceled` and abort its active Durable run. Reads return EOF.
- `status.json` includes status, owner identity, and creator identity.
- `config.json` edits via direct write or atomic rename are detected by
  mtime/size; the next agent-root access rebuilds the cached overlay once.
- Each status tree exposes `.agent` as the symlink for that agent. For example,
  `by-status/queued/actual/child/.agent`.

`prompt` is created automatically on first agent lookup. `input` is a physical
append file exposed from `setup` onward, so an agent can start without a prompt.
Existing input lines remain readable for inspection; they are not truncated by
prompt edits.

Answer an inquiry with either plain text:

```bash
printf '%s\n' 'choose b' >> mount/agents/agent-001/input
```

or one JSON value:

```bash
printf '%s\n' '{"selected":"b","approved":true}' \
  >> mount/agents/agent-001/input
```

Always use append mode for follow-up inputs, including multiple concurrent
writers:

```bash
printf '%s\n' '{"selected":"b"}' >> mount/agents/agent-001/input
printf '%s\n' 'continue with the second option' >> mount/agents/agent-001/input
```

To cancel an active agent:

```bash
printf '%s\n' 'stop requested' > mount/agents/agent-001/cancel
```

## Periodic Commands

Each agent has an editable `crontab` file:

```cron
# Run every five minutes.
*/5 * * * * ./scripts/collect.sh

# Run at 09:00 on weekdays.
0 9 * * MON-FRI ./scripts/daily-report.sh
```

Write or replace entries with a normal file update:

```bash
cat > mount/agents/agent-001/crontab <<'EOF'
*/5 * * * * ./scripts/collect.sh
0 9 * * MON-FRI ./scripts/daily-report.sh
EOF
```

`crontab` uses overlay precedence: an agent edit in `upper/crontab`, then a
template lower `crontab`, then the legacy agent-root file. When none exists, RAF
shows a comments-only default containing the field syntax, supported shorthand,
environment assignment format, and examples. Editing that default creates
`upper/crontab`; the lower file is never modified.

Supported syntax includes lists, ranges, steps, month and weekday names,
environment assignments, and these aliases:

```text
@reboot @hourly @daily @midnight @weekly @monthly @yearly @annually
```

The bridge reloads `crontab` once per minute. Changes take effect on the next
minute check. An invalid file is ignored as a whole and the parse error is
written to the mount daemon log. Commands use the bridge's local timezone and
run once per matching minute. Missed runs are not replayed while the mount or
bridge is stopped. Editors that update by writing a temporary file and renaming
it over `crontab` are supported.

Commands run through the agent helper with `work/` as cwd and the agent
execution identity. Environment assignments apply to later entries in the same
file. RAF also sets `RAF_AGENT` and `RAF_AGENT_DIR`. Standard cron's unescaped
`%`-to-stdin conversion is not applied; the command is passed to the shell
unchanged.

Execution records are appended to `cron.jsonl`:

```json
{"type":"cron.start","line":2,"schedule":"*/5 * * * *","command":"./scripts/collect.sh"}
{"type":"cron.end","line":2,"status":"done","exitCode":0,"output":"..."}
```

Inspect recent executions with:

```bash
tail -n 20 mount/agents/agent-001/cron.jsonl
```

Cron execution does not change the agent status or submit a Durable prompt.
Append to `input` from the command itself if the agent should observe a
completed result.

## Status Lifecycle

`status.json` records the current state:

| Status | Entered by |
| --- | --- |
| `setup` | Agent creation or discovery; prompt preparation does not leave setup. |
| `queued` | First `input` record committed from setup. |
| `running` | The bridge dispatches a prompt or input to the agent runtime, or an inquiry answer resumes it. |
| `waiting` | `ask_user` or a tool parked in a waiting/sleeping state. |
| `done` | Every active submission settled successfully. |
| `failed` | Prompt/config/reference validation error, runtime failure, or model/tool exception. |
| `canceled` | Writing and closing `cancel` while the agent is active. |

`done`, `failed`, and `canceled` are terminal. A new input can reactivate a
`done` agent. `cancel` is visible only in `queued`, `running`, or `waiting`;
writing an empty cancel file uses `user canceled` as the reason.

## Bridge

### Runtime Block Diagram

```mermaid
flowchart TB
  Client["User, TUI, or other application"]

  Mount["Go mount daemon<br/>control-file commits and live filesystem view"]

  Journal[("Trigger journal<br/>events.jsonl")]

  Bridge["Pi Durable bridge<br/>event routing, recovery, and lifecycle"]
  Durable["Pi Durable runtime<br/>conversation and model execution"]
  Execution["Tools, processes, and cron"]

  State[("Durable sessions and agent outputs<br/>status, response, inquiry, done, and cron log")]

  Client --> Mount
  Mount --> Journal
  Journal --> Bridge
  Bridge <--> Durable
  Durable <--> Execution
  Bridge --> State
  Durable --> State
  Execution --> State
  State -->|"readable through the agent view"| Mount
  Mount --> Client
```

The mount daemon owns filesystem triggers and visibility. The bridge consumes
committed events and owns model runs, tools, processes, and scheduled commands.
Durable sessions and result files form the state observed through the mounted
agent view.

The bridge tails committed events in one process and owns a Durable runtime per
agent. Coding tool calls run in temporary `raf-exec` processes under the calling
agent UID. Runtimes use JSONL Durable storage under
`<state-root>/.raf/sessions/`.

After each bash call, service processes that remain under the agent execution
UID are recorded in `.raf/processes.json`. The bridge monitors them and appends a
single-line JSON message to the agent's `input` when a job exits, including
normal exits. The object has `type: "background_process_exit"` plus the job
`processId`, `command`, `cwd`, `pids`, start and detection timestamps, status,
and last retained output. `raf kill <agent> <processId>` marks a job stopped so it does not
restart after remount. Unmount terminates recorded jobs; the next mount restarts
jobs whose desired state is still `running`.

Only detached, non-zombie processes that survive the toolcall are registered.
The completed tool shell and its short-lived helpers are ignored, so ordinary
commands do not generate background-process exit notifications.

Each agent also exposes its process registry through a read-only virtual view:

```text
<agent>/jobs/<processId>/pid
<agent>/jobs/<processId>/cmd
<agent>/jobs/<processId>/stdout
```

Only running jobs are visible under `jobs/`. `pid` contains all numeric process
IDs for the job, one per line. `cmd` contains the recorded launch command, and
`stdout` contains the retained output stored with the process record. Exited and
failed jobs remain available through `raf ps --all`.

Supported provider names are currently `openai` and `anthropic`. The Anthropic
provider also accepts an Anthropic-compatible gateway:

```bash
direnv exec .. ./raf mount
```

Anthropic-compatible endpoints can be selected by `model.baseUrl` in
`config.json`, or by `ANTHROPIC_BASE_URL`/`ANTHROPIC_MODEL` in the environment.
`direnv exec ..` loads the parent `.envrc` so `ANTHROPIC_AUTH_TOKEN` is available
to both the bridge and its temporary helper processes.

Input-triggered requests are submitted with their event ID as the Durable
`requestId`. Worker output is written to:

- `response.jsonl`: start, inquiry, inquiry answer, tool start/status/end, final
  answer, and error records
- `response.md`: only the latest assistant response text. It is cleared when a
  new request starts, replaced as partial text arrives, and replaced again with
  the final answer. Responses are not appended.
- `inquiry`: read-only while waiting on an `ask_user` question; write the answer
  to `input`
- `context.json`: exact provider-facing `messages` array from the committed
  Durable context. It is read-only and reflects the latest bridge snapshot when
  reopened.
- `done`: final usage and completion record

Each complete `input` line is one message. Valid JSON is parsed and preserved;
other non-empty content is delivered as `{"text": "<contents>"}`. This applies
to normal follow-up input and inquiry answers. The read-only `inquiry` file
disappears from the agent view outside the waiting state; inquiry history
remains in `response.jsonl`.
Use `response.md` for the current answer and `response.jsonl` when earlier
answers, tool calls, inquiries, or errors are needed.

Inspect the actual model context with:

```bash
jq -r '.[] | .role' mount/agents/agent-001/context.json
jq '.[-3:]' mount/agents/agent-001/context.json
```

When `/usr/local/libexec/raf-exec` exists, the bridge uses it automatically for
tool calls. Without the helper, coding tools run directly under the bridge
process UID for development.
For split debugging, `npm run bridge -- --state-root ./.rafstate/mount --mount-root ./mount`
starts only the bridge.

Tool calls on macOS put the selected Xcode or Command Line Tools Git directory
before `/usr/bin` in `PATH`. This avoids the `/usr/bin/git` `xcrun` wrapper,
which can block under synthetic agent UIDs. RAF also adds the tool cwd, agent
root, selected template, and RAF installation directory to Git's
`safe.directory` command configuration. Additional repositories can be listed
in `RAF_GIT_SAFE_DIRECTORIES`, separated by `:`.

Use `git ...` rather than an absolute `/usr/bin/git` path inside agent tools.
If a Git process was already blocked before this environment was applied, cancel
that tool or restart the agent; new tool calls use the corrected environment.

## Verify

```bash
ls mount/agents/agent-001
ls -la mount/by-status/queued/agent-001
tail -n 1 .rafstate/mount/.raf/events.jsonl
```

Run unit tests with:

```bash
go test ./...
```

Set `RAF_DEBUG=1` before `mount` to log FUSE requests.

## License

RAF is licensed under the [MIT License](LICENSE).
