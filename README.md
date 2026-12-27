# Togavsu Workflows

This module connects only to the Togavsu core and makes no direct connections to outside services.

A Togavsu marketplace module (`workflows`). Gives each practice area its standard steps. A workflow template is a versioned list of tasks, deadlines, calendar events, documents and messages, timed from named milestones. Staff apply it to a matter by hand, or a trigger applies it. The module also holds the firm's tasks, because the core has no tasks record.

The spec is [docs/SPEC.md](docs/SPEC.md), from section 12 of the Togavsu modules PRD, batch 2. Build rules are in [AGENTS.md](AGENTS.md).

License: Same as Togavsu; see LICENSE.

From Tasks, open **Comments** beside a task to read its history or add a comment. Each entry shows its author and UTC timestamp. GET /api/tasks/{id} includes a comments array ordered by creation time and ID. POST /api/tasks/{id}/comments accepts a nonempty body field.
