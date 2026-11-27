# Fullset Agent Template

This directory is a complete ReactiveFuse agent template.

Use it from a new agent:

```bash
printf '%s\n' '../../../templates/fullset' > mount/agents/agent-001/.template
```

The template provides:

- a complete `config.json`
- a `prompt` that runs automatically when the template is selected
- development data under `data/`
- background notes under `notes/`
- a reusable agent skill under `skills/source-summary/`
- illustrative assets under `assets/`
- a state transition hook under `hooks/`

The state hook appends transitions to `state-history.log` in the agent upper
layer.
