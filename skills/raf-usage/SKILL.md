---
name: raf-usage
description: Explain or operate Reactive Agent Filesystem (RAF) mounts, prompts, skills, agents, control files, statuses, TUI, subagents, and background processes.
---

# RAF Usage

RAF exposes Pi Durable agents as directories under a macFUSE mount.

```text
mount/
├── system.md
├── skills/<mount-skill>/SKILL.md
├── agents/<agent>/
│   ├── config.json
│   ├── prompt
│   ├── input
│   ├── crontab
│   ├── cron.jsonl
│   ├── status.json
│   ├── response.jsonl
│   ├── response.md
│   ├── context.json
│   ├── work/
│   └── agents/<child>/
└── by-status/<status>/<agent>/
```

## Start and inspect

Run RAF commands outside the agent filesystem:

```bash
raf mount [mountpoint]
raf list
raf unmount [mountpoint]
raf ps [mountpoint]
raf kill <agent> <job-id> [mountpoint]
raf tui
```

`raf ps` hides exited background jobs. Use `--all` or `--exited` when needed.
Run `raf tui` from an agent directory to connect directly, or elsewhere to
choose an agent interactively.

In chat, Enter submits. Ctrl+J inserts a newline, or end a line with `\` before
pressing Enter. Shift+Enter also works when the terminal reports it distinctly.
Multiline terminal paste stays in the input buffer until submitted with Enter.
If a killed TUI left modified-key or bracketed-paste modes enabled, run
`raf reset-terminal` from a normal shell in that terminal.

## Mount instructions and skills

`system.md` applies instructions to every agent in that mount. The mount
creator may also add skills under `skills/`; every agent can read them. Changes
to `system.md` apply from the next model request. Newly added skills are
advertised when an agent runtime opens.

User-level instructions apply to every mount from `~/.raf/system.md`.

## Periodic commands

`crontab` uses standard five fields:

```text
minute hour day-of-month month day-of-week command
```

Example:

```bash
cat > ../crontab <<'EOF'
*/5 * * * * ./scripts/collect.sh
0 9 * * MON-FRI ./scripts/daily-report.sh
EOF
```

Lists, ranges, steps, `JAN-DEC`, `SUN-SAT`, environment assignments, and
`@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly`/`@reboot` are supported.
Changes are read on the next minute check. Commands run in `work/` as the agent
identity; start/end, output, and exit-code records append to `../cron.jsonl`.

A template lower `crontab` is used when present. Writing the logical file
creates `upper/crontab` without changing lower. If neither layer has one, RAF
shows a comments-only syntax and example file. Cron entries run only while the
bridge is mounted, and missed minutes are not replayed after restart.

## Agent status

Statuses are `setup`, `queued`, `running`, `waiting`, `done`, `failed`, and
`canceled`. `done`, `failed`, and `canceled` are terminal. Sending to `input`
can reactivate a `done` agent. Canceled or failed agents require a new agent.

## Control files

- `prompt` is agent-level preparation text. Write it and close the file; it does
  not start a request. A template prompt is materialized when bootstrap
  completes.
- `input` is append-only and visible from `setup`. The first complete line
  starts the first request; later lines are follow-up messages.
- `crontab` contains standard five-field cron entries. Commands run in `work/`
  as the agent identity and log start/end records to `cron.jsonl`. A template
  lower `crontab` is used when present; edits copy up to `upper/crontab`.
  Otherwise a comments-only syntax and example file is shown.
- `config.json` controls the model, tools, skills, limits, and state commands.
  If no upper or template config exists, it shows the validated defaults; the
  first write materializes `upper/config.json`.
- `status.json`, `response.jsonl`, `response.md`, and `done` are runtime output.
  Read them; do not edit them by hand.
- `context.json` is the exact committed provider `messages` array for the next
  model request. It is read-only; the bridge refreshes its snapshot as context
  changes, and each new open sees the latest snapshot. Use it to distinguish
  durable session history from the current provider input.
- `inquiry` exists only while waiting for an `ask_user` answer. Respond by
  appending to `input`.
- `cancel` exists while active. Writing and closing it requests cancellation.

## Agent workspace

Tool calls run in `work/`; `work/` is created automatically. Treat paths as
relative to that directory and keep generated files inside the agent workspace.

Create a direct subagent from `work/` with:

```bash
mkdir -p ../agents/<child-id>
```

Prepare the child before writing its prompt and first `input`. A user or parent
can create direct children, but agents cannot access parents or siblings.

## Background processes

The bridge records processes that remain after `bash` under the agent UID.
Completed tool shells, helpers, and zombies are ignored; only detached
processes that survive the toolcall generate exit notifications.
When one exits, including a normal exit, the agent receives an `input` message
with `type: "background_process_exit"`, the job `processId`, command, cwd, PIDs,
started and detected timestamps, status, and retained output. Unmount stops
recorded jobs; remount restarts jobs whose desired state is still `running`.
`raf kill` marks a job stopped so it will not be restarted on remount.

Use `raf ps` and `raf kill` rather than manually killing arbitrary PIDs.

The same records are available read-only under:

```text
<agent>/jobs/<processId>/pid
<agent>/jobs/<processId>/cmd
<agent>/jobs/<processId>/stdout
```

Only running jobs are listed. `pid` contains all process IDs for the job, one
per line. `cmd` is the recorded command, and `stdout` is its retained output.
Use `raf ps --all` to inspect exited and failed jobs.
