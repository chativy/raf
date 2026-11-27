# ReactiveFuse

ReactiveFuse exposes Pi Durable jobs through a macFUSE filesystem. A job
directory under `jobs/` merges a read-only lower directory with a job-local
upper directory.

The detailed design is in [PLAN.md](PLAN.md).

## Current Scope

Implemented:

- macFUSE FSKit mount
- canonical nested job paths
- persistent per-job execution UID/GID allocation
- creator and execution-owner separation
- parent-created and user-created subjobs
- merged lower/upper job-root overlay with copy-up and whiteouts
- `prompt` write-close trigger and durable event journal
- `steer` write-close virtual message file
- `.template` bootstrap and template-provided `config.json`
- status records and live nested `by-status/` views
- privileged `reactivefuse-exec` launcher for job UIDs
- Pi Durable bridge with persistent cursors and per-job workers
- `response.jsonl`, `response.md`, `inquiry`, and `done` integration

The bridge consumes `<state-root>/.reactivefuse/events.jsonl`; the Go daemon
owns filesystem events and the TypeScript worker owns Durable sessions.

## Requirements

- macOS with macFUSE 5.3 or newer
- FSKit file-system extension enabled in System Settings
- Go 1.25 or newer

## Start

```bash
npm install --ignore-scripts
sudo npm run install-helper
direnv exec .. npm run up
```

`npm run up` creates `.reactivestate/` and `mount/`, starts macFUSE and the Durable
bridge together, and stops both on Ctrl-C. Create a job in another terminal:

Before mounting, the supervisor refuses an active mount and force-unmounts a
stale inaccessible FSKit mount. On shutdown it stops the bridge first, then the
mount daemon, and force-unmounts any remaining mount before exit. A `mkdir`
failure caused by stale mount state triggers the same recovery and one retry.

The helper installer is a one-time step. Do not run `npm run up` with `sudo`:
macFUSE FSKit is registered for the normal user, while only the worker helper
needs root privileges.

```bash
mkdir mount/jobs/job-001
printf '%s\n' '../../../templates/fullset' \
  > mount/jobs/job-001/.template
$EDITOR mount/jobs/job-001/config.json
printf '%s\n' 'Summarize @./README.md' > mount/jobs/job-001/prompt
```

Creating the job directory leaves `.template` empty. This starts a standalone
working set: files and `config.json` created in the job root live in its upper
layer without a template.

To start a job from a template, write its path to the job-local `.template`
file before the prompt:

```bash
printf '%s\n' '~/aa' > mount/jobs/job-001/.template
```

The template files form the read-only lower layer. The logical job
`config.json` is read from `upper/config.json` first and from the template
second. A template may omit `config.json`; in that case the user creates
`config.json` directly in the job root, which stores it in `upper/config.json`.
If no config exists, the worker uses the config defaults and resolves the model
from the environment.
A relative template path resolves from the job directory, and `~/` expands to
the home directory. The bootstrap is selected from the trimmed contents of
`.template`, not from whether the file exists. An empty `.template` selects the
standalone working set instead of a template lower.

If the selected template contains a non-empty `prompt`, closing `.template`
copies that prompt to the job root and commits it through the normal prompt
trigger. Without a template prompt, the job waits for the user to write
`prompt`.

System skills are discovered from `~/.pi/skills` and paths listed in
`REACTIVEFUSE_SYSTEM_SKILLS`. Job skills are discovered from
`skills/**/SKILL.md` in the job view. Their names, descriptions, source, and
paths are added to the agent prompt, and the agent reads the matching
`SKILL.md` with the `read` tool when the task fits.

Runtime paths belonging to ReactiveFuse state and the mount point are
automatically excluded from the merged job view when they are below the
template.

The agent working directory is always the job directory itself. Changes go to
`jobs/<job-id>/upper`; the configured lower directory is never modified.

## config.json

Each job can have a control file at `<job>/config.json`. It is optional; an
absent file uses the defaults below. Unknown fields are rejected. Edits made
with a direct write or atomic rename are picked up on the next job view access.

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
  "overlay": true,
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
| `mode` | `"one-shot"`, `"interactive"` | `"one-shot"` | Both modes currently use the same prompt/steer event model. |
| `overlay` | `true` | `true` | Must currently be `true`; lower files remain unchanged and writes go to `upper/`. |
| `skills` | `"all"`, `"job-only"`, `"system-only"` | `"all"` | Selects system skills, job skills, or both. |
| `maxTurns` | Integer `>= 0` | `0` | Validated and retained for the future turn limit; the current worker does not forward it to Durable yet. |
| `tools` | Unique non-empty strings | `["shell", "read", "image", "write"]` | Parsed and validated; the current worker installs the built-in coding tools. |
| `model.provider` | `"openai"`, `"anthropic"` | `REACTIVEFUSE_MODEL_PROVIDER`, otherwise `"anthropic"` when `ANTHROPIC_MODEL` is set, else `"openai"` | Selects the installed provider. |
| `model.modelId` | Non-empty string | `REACTIVEFUSE_MODEL_ID` or `ANTHROPIC_MODEL` | Required here or through the environment. |
| `model.thinkingLevel` | `"off"`, `"minimal"`, `"low"`, `"medium"`, `"high"`, `"xhigh"`, `"max"` | Omitted or generated as `"medium"` | Passed to Durable when present. |
| `model.baseUrl` | URL string | `ANTHROPIC_BASE_URL` or Anthropic default | Overrides the Anthropic-compatible endpoint. |
| `model.apiKey` | Non-empty string | Environment credentials | Explicit Anthropic API key. Takes precedence over ambient credentials. |
| `model.authToken` | Non-empty string | `ANTHROPIC_AUTH_TOKEN` | Explicit Bearer token. Takes precedence over `model.apiKey` and ambient credentials. |
| `stateCommands` | Status-to-argv map | Empty | Runs a command after the target status is written. |

`model.apiKey` and `model.authToken` are readable by the job's agent because
`config.json` is part of the job view. Prefer environment-based credentials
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
modelId:  model.modelId  -> REACTIVEFUSE_MODEL_ID -> ANTHROPIC_MODEL
auth:     model.authToken -> model.apiKey -> ambient credentials
```

### Skills

Skill discovery uses both system and job sources by default.

| Source | Location |
| --- | --- |
| System | `~/.pi/skills` |
| System | Each directory in `REACTIVEFUSE_SYSTEM_SKILLS` |
| Job | `<job>/skills` |

`REACTIVEFUSE_SYSTEM_SKILLS` uses the platform path separator, which is `:` on macOS:

```bash
export REACTIVEFUSE_SYSTEM_SKILLS="$HOME/shared-skills:$HOME/team-skills"
```

Configured paths are added to the default `~/.pi/skills` path. Codex-specific
directories are not searched.

The `skills` config field controls which sources are visible:

| Value | Behavior |
| --- | --- |
| `"all"` | System and job skills. This is the default. |
| `"system-only"` | System skills only. |
| `"job-only"` | Job skills only. |

Skills are files named `SKILL.md`. Frontmatter `name` and `description` are
shown in the agent prompt with `[system]` or `[job]` and the source path. The
agent reads a matching skill through the normal `read` tool. Reading an
advertised system skill outside the job directory is explicitly allowed.

The fullset template includes an example job skill:

```text
templates/fullset/skills/source-summary/SKILL.md
```

`stateCommands` accepts only these target keys:

```text
setup, queued, running, waiting, done, failed, canceled
```

Each value is an argv array. The first item is the executable and the remaining
items are fixed arguments. No shell parsing is performed.

Status transitions can run commands configured in `stateCommands`. Commands
run with the job directory as cwd and receive `--job`, `--state`,
`--previous-state`, `--reason`, and `--job-dir`, plus equivalent
`REACTIVEFUSE_*` environment variables.

```json
{
  "stateCommands": {
    "running": ["./hooks/running.sh"],
    "waiting": ["./hooks/waiting.sh", "--notify"],
    "done": ["./hooks/done.sh"]
  }
}
```

## Subjobs and Identity

A user or a running parent job can create direct children under the parent's
reserved `jobs/` directory:

```text
mount/jobs/actual/
├── README.md
├── config.json
├── prompt
└── jobs/
    └── child/
        ├── README.md
        ├── config.json
        └── jobs/
```

Each job receives a persistent UID/GID from the `45000-45999` range. The
creator keeps provisioning access while status is `setup`. On `prompt`
write-close, the job becomes `queued`; creator write access is revoked and the
execution identity owns the job. A parent retains read access to child status,
response, and completion files.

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
mount root, job path, Node executable, and worker script. It reads the job UID
from `.reactivefuse/identities.json` and drops privileges before starting the
worker.

```bash
sudo npm run install-helper
```

FSKit currently mounts with `noowners`, so macOS `stat` may display the mount
user even though the FUSE protocol returns the allocated identity. The
authoritative identity remains in `status.json`; filesystem access is checked
against the caller UID by the daemon.

## Control Files

- `prompt` persists after write-close. A non-empty close validates referenced
  `@path` files, sets status to `queued`, and appends one prompt event.
- `.template` is a job-local bootstrap file. Its trimmed, non-empty contents
  select the overlay lower directory and make the template's `config.json` the
  initial logical job config. If that template has a non-empty `prompt`, it is
  copied to the job prompt and committed on close. An empty value uses the
  job-local working set.
- `steer` is a virtual regular file. Write and close one message at a time. A
  steer on a `done` job removes `done`, changes status to `running`, and starts
  a new Durable run. Its backing remains empty and read returns EOF.
- `status.json` includes status, owner identity, and creator identity.
- `config.json` edits via direct write or atomic rename are detected by
  mtime/size; the next job-root access rebuilds the cached overlay once.
- Each status tree exposes `.job` as the symlink for that job. For example,
  `by-status/queued/actual/child/.job`.

`prompt` and `steer` are created automatically on first job lookup.
FSKit may briefly cache the last write size or bytes immediately after close;
the inode content is invalidated asynchronously, after which `stat` is zero and
`cat steer` emits nothing.

## Bridge

The bridge tails committed events and starts one persistent worker per job.
Workers use JSONL Durable storage under
`<state-root>/.reactivefuse/sessions/`.

Supported provider names are currently `openai` and `anthropic`. The Anthropic
provider also accepts an Anthropic-compatible gateway:

```bash
direnv exec .. npm run up
```

Anthropic-compatible endpoints can be selected by `model.baseUrl` in
`config.json`, or by `ANTHROPIC_BASE_URL`/`ANTHROPIC_MODEL` in the environment.
`direnv exec ..` loads the parent `.envrc` so `ANTHROPIC_AUTH_TOKEN` is available
to both the bridge and workers.

Prompts and steers are submitted with their event ID as the Durable
`requestId`. Worker output is written to:

- `response.jsonl`: start, inquiry, inquiry answer, tool start/status/end, final
  answer, and error records
- `response.md`: latest response text
- `inquiry`: visible only while waiting on an `ask_user` question; writing a
  replacement value answers it
- `done`: final usage and completion record

Writing JSON to `inquiry` passes that JSON value to the tool. Other non-empty
content is delivered as `{"text": "<contents>"}`. The file disappears from the
job view outside the waiting state; inquiry history remains in `response.jsonl`.

When `/usr/local/libexec/reactivefuse-exec` exists, the bridge uses it
automatically. Without the helper, workers run under the bridge process UID for
development.
For split debugging, `npm run bridge -- --state-root ./.reactivestate --mount-root ./mount`
starts only the bridge.

## Verify

```bash
ls mount/jobs/job-001
ls -la mount/by-status/queued/job-001
tail -n 1 .reactivestate/.reactivefuse/events.jsonl
```

Run unit tests with:

```bash
go test ./...
```

Set `REACTIVEFUSE_DEBUG=1` before `mount` to log FUSE requests.
