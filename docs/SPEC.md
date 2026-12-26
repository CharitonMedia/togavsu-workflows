# Workflows module specification

Module id `workflows`, repository CharitonMedia/togavsu-workflows. This is this module's part of the Togavsu modules PRD, batch 2, approved by Patrick on 2026-11-16, copied unchanged. The full PRD is on this repository's `reference` branch. Where this file and any other source differ, this file wins.

## 12. Workflows (workflows)

### 12.1 Purpose

Gives each practice area its standard steps. A workflow template is a versioned list of tasks, deadlines, calendar events, documents and messages, timed from named milestones. Staff apply it to a matter by hand, or a trigger applies it. The module also holds the firm's tasks, because the core has no tasks record.

### 12.2 Kept from Unified

Unified's placeholder named the model: per-practice-area templates of tasks, calendar events and documents, applied to a case by hand, due dates set in weekdays from named milestone dates, and templates versioned so an edit never changes a case it was already applied to. It also named the trigger side: workflows that fire when a condition is met and assign tasks, attach documents and send messages.

### 12.3 Screens

- **Home tab Tasks:** my tasks, team tasks, by due date, with filters.
- **Widget My tasks.**
- **Matter tab Workflow:** applied workflows, their steps and milestones, and Apply workflow.
- **Matter item** Add task; quick create Task.
- **Admin, Workflow templates:** steps, milestones, offsets, assignee rules, triggers and version history.

### 12.4 Behavior

- **Steps** are of five kinds:
  - task, in mod_workflows
  - deadline, a core deadline
  - calendar event, a core calendar event
  - document, generated through the documents.generate.v1 contract, which batch 1's documents module provides in 1.2.0
  - message, through core mail
- **Timing.** Each step has an offset in business days (or calendar days) from a named milestone, such as Matter opened, Petition filed, Answer due or Trial. A milestone's date is set by hand or by a step completing, and moving it moves the open steps that hang on it.
- **Assignees** by role on the matter (responsible attorney, paralegal) or a named user, from core matter parties and users.
- **Versioned templates.** Applying takes the current version; later edits never touch it.
- **Triggers** on core events: matter.created or matter.updated with a practice area and a field value, deadline.updated to done, calendar_event.created of a kind, a file categorized by Doc Tender, an intake questionnaire submitted (with intake installed). A trigger can apply a workflow or run one step.
- **Messages wait for a person by default.** A message step makes a draft for the assigned user to send. The admin can mark a message step auto-send, and the template shows that plainly.
- **Background runs** are service calls (CORE-30). Every run is logged with its trigger and result, and a failed step shows its error and Retry.

### 12.5 Data

Schema mod_workflows: templates, template_versions, milestones, steps, triggers, applications (matter, version), matter_milestones, tasks (title, matter id, assignee user id, due, status open, done or waived, source step), task_comments, runs, received_events. Published view tasks under views:workflows.tasks:read.

### 12.6 Permissions, events and settings

- **Required scopes:** matters:read, contacts:read, users:directory, deadlines:read, deadlines:write, calendar:read, calendar:write, events:read, events:write, notifications:write, settings:read.
- **Optional:** contracts:call (document steps), mail:send (message steps), notes:write.
- **Consumes:** documents.generate.v1.
- **Events:** subscribes to matter.created, matter.updated, matter.closed, deadline.updated, calendar_event.created, doc_tender.category_updated, and intake.questionnaire_submitted when present; writes workflow.applied, workflow.step_done, task.created, task.done.
- **Settings:** business day calendar (weekdays, federal holidays), default offset unit, task due reminder hours.

### 12.7 Acceptance

MOD-WFL-01 Applying a template with a task, a deadline, a calendar event and a document step creates all four, timed from Matter opened in business days, skipping a holiday.

MOD-WFL-02 Moving a milestone moves the open steps on it and leaves done steps alone.

MOD-WFL-03 Editing the template after applying leaves the applied matter's steps unchanged.

MOD-WFL-04 A trigger on matter.created for a practice area applies the workflow once, even when the event arrives twice.

MOD-WFL-05 A message step makes a draft by default; an auto-send step sends through fake core mail.

MOD-WFL-06 With no documents provider linked, a document step is skipped and shows "Documents isn't connected. An admin installs Documents and links it to Workflows on the Modules page.", and the rest of the workflow runs. After the link is made, Generate on the step makes the document.

MOD-WFL-07 Every staff, attorney and admin user sees every matter's tasks on the tasks tab and search, and their assigned tasks on the widget; a client sees no task on a matter that isn't theirs.

MOD-WFL-08 Every screen action has an agent endpoint.


---

The shared rules below apply to every batch 2 module.

## 2. Fixed decisions

- **Order.** Batch 1's module API update (CORE-01 to CORE-29) lands first. Then module API update 2 (CORE-30 onward) and the opening invoice import ship as one signed core update. The marketplace listing work builds beside it. Then the nine modules build in parallel. Section 18 has the order.
- **Marketplace modules, not core.** Each module is its own signed package and container image under every rule in core PRD sections 9 and 9.9. The core installs and runs with none of them.
- **One repo per module.** Each module lives in its own repo, CharitonMedia/togavsu-{id}: togavsu-intake, togavsu-discovery, togavsu-phone, togavsu-phone-zoom, togavsu-phone-google, togavsu-workflows, togavsu-google-notebooklm, togavsu-matter-wiki and togavsu-mo-estate-planning. Images publish to ghcr.io/charitonmedia/togavsu-{id}. Each repo copies the layout and CI of the batch 1 module repos.
- **Public kit only.** Every module is built only from the public kit (pkg/modulekit, cmd/togavsu-module, pkg/modulekit/coretest), the public API and the docs, the same way an outside author would build one. This batch tests the module system for future contributors as much as it ships features. A gap a module hits goes into docs/modules/CONTRIBUTOR-GAPS.md and gets fixed in the core, never worked around inside the module.
- **Author and version.** Author Chariton Media for all nine. Each starts at 1.0.0.
- **Price and license.** Eight modules are free under "Same as Togavsu", the core's source-available license. mo-estate-planning is $150 a month per firm under a Chariton Media commercial license, and its repo is private. Chariton Media sells, bills and licenses it outside Togavsu (section 15.5). The listing shows the price as the provider's information, and the author can change it (section 17), because Patrick said the fee is subject to change.
- **Self-contained.** No module reads core tables. Each has its own schema, mod_{id} with hyphens as underscores, links to core records by id with ON DELETE RESTRICT, and copies no core record. Every file is a core file record. Modules reach each other only through core-brokered service contracts (CORE-31), never by calling another module's address.
- **Access comes from the core.** Roles, client scope and attorney-only rules are decided in the core's service layer for every module call. A service call runs as the module's service principal.
- **No restarts.** Installing, configuring, updating, disabling and removing a module never restarts the core.
- **Endpoints for agents.** Every action on a module screen is also a JSON endpoint under /m/{id}/api/, authenticated by a context token from POST /api/v1/modules/{id}/context-tokens. Each module serves /m/{id}/api/openapi.json and lists its endpoints in its help guide.
- **Every tunable is a setting.** Any value a firm might change is a module setting, checked by settings.CheckModule. Limits an outside service fixes stay constants.
- **Credentials at runtime only.** Zoom, Google, NotebookLM connector and AI keys are entered by the firm admin, or for the marketplace by its operator, at runtime. Secrets sit in the core's sealed secret store or as secret settings, never in a module table, log or response. The build creates no service credential and never uses client data.
- **Outside services are faked in every test.** No test, CI job or default setting reaches Zoom, Google, NotebookLM, a payment service or an AI provider.
- **AI goes through the core.** Every model call is a createAiCall with a task the manifest declares in ai_tasks. The module never holds a provider key, and the core's router and call log apply.
- **Time.** Every stored time is timestamptz. Provider timestamps pass through as ISO strings. Date-only values stay dates. "Today" is computed in the firm's time zone. Unified's naive-timestamp bug is the reason.
- **Release stays private.** Images and packages stay private, and no listing goes public, until Patrick says so. The build tests against a local marketplace.

## 5. Shared module rules

Every rule in batch 1 PRD section 5 holds: manifest, data, access, events, help and agent endpoints. These change or add:

- **Code.** Go standard library and the kit's dependencies, server-rendered HTMX pages, a Dockerfile that builds on Ubuntu 26.04 and ships a `scratch` image, and serve and package subcommands. mo-estate-planning is the one exception, in section 16.
- **Repos.** Each lane writes only its own repo. A lane that needs a core change files it in CONTRIBUTOR-GAPS.md through the module-core lane; it never edits the core repo.
- **CI.** Each repo runs gofmt, go vet, go test -race against a Postgres 17 service, togavsu-module check -installable -strict package, and a docker build, as the batch 1 repos do. Each also gets a release workflow (section 17.5).
- **Contracts.** A consumer works when no provider is linked and says so on screen, in plain words naming what to install.
- **Client screens.** A module's client pages come through client-portal's client page slots (batch 1). A module with client screens works without client-portal installed, and shows staff "Client portal not installed" where a share would go.
- **Synthetic data.** Every acceptance test uses batch 1's fixture firm: Example Law LLC, attorney Jordan Testwell (bar MO 00001), matter 2026-0001 Sample v. Placeholder, client Avery Sample, opposing party Riley Placeholder, county Testcounty. Discovery fixtures come from the fictitious set in Unified's docs/model-comparison/fixtures. No real client document is ever a fixture.

### 18.3 Tests

Every module has unit tests and one Postgres acceptance suite built on pkg/modulekit/coretest, which builds and signs the package with a generated test key, installs it on the composed core, approves its scopes, and drives every MOD criterion with users of every role, more than one matter, and context and agent tokens. Failure paths are part of each criterion. Outside services are fakes and local test servers only, and test helpers refuse any other host.

### 18.4 Review gate

Every PR gets the Codex checkpoint at its exact base and head SHAs; a missing, failed or stale review blocks the merge. Review-bot comments are fixed by the lane, not passed to Patrick. Fix passes: limit passes to fix the same issue to 3, then raise it with Patrick. When automation stops for any reason, the build controller emails Patrick at the stall-alert address naming the issue, the attempts and what's blocking, and work that doesn't depend on it keeps going.

