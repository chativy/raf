# Fullset Job Template

This directory is a complete ReactiveFuse job template.

Use it from a new job:

```bash
printf '%s\n' '../../../templates/fullset' > mount/jobs/job-001/.template
```

The template provides:

- a complete `config.json`
- a `prompt` that runs automatically when the template is selected
- development data under `data/`
- context documents under `notes/`
- a reusable job skill under `skills/source-summary/`
- illustrative assets under `assets/`
- a state transition hook under `hooks/`

The state hook appends transitions to `state-history.log` in the job upper
layer.
