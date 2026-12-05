# Workflows contributor gaps

Pinned core: `2ffe2d3c1eb9e19db013f4f1d38206a135a49817` (update 2d).

The pinned core accepts every declared manifest part and migration and provides
every runtime capability this module needs. `package/pending.yaml` is empty.

| Capability | CORE item | Status and evidence |
| --- | --- | --- |
| Service-principal `getDeadline` | CORE-30 | Closed by 2d. `TestTriggerDeadlineUpdatedDone` reads the composed core, leaves an open deadline alone, completes a done deadline, and deduplicates delivery. |
| Service-principal `getCalendarEvent` | CORE-30 | Closed by 2d. `TestTriggerCalendarEventCreated` reads the composed core, filters calendar kinds and deduplicates delivery. |
| Service-principal `listMatterParty` and matter-party mail | CORE-04, CORE-30 | Closed by 2d. `TestTriggeredAutoSendUsesMailAndUnreadablePartiesStayUnresolved` exercises both trigger modes against real party reads and core mail delivered to fake SMTP. An injected denied party read still leaves the event unresolved. |
| Timestamped webhook verification | CORE-36 | Closed by 2d. Events and the contract fixture use `VerifyWebhookHeaders`; replay fixtures send `SignWebhookHeaders` signatures. Handler tests reject stale, future, tampered and mismatched timestamp headers. |
| Firm time zone for scheduled reminders | CORE-18, CORE-30 | Closed by 2d and integrated. The module requests `firm:read` and reads `time_zone` from `GET /api/v1/firm-profile` as a service principal. `TestScheduledRemindersDeliverInFirmTimeZone` schedules reminders at the Chicago date boundary, delivers through real core notifications, verifies the assignee receives exactly one, and leaves the next day's task unsent. |

Walled matters remain unreadable to a service principal by design. Their events
stay unresolved or reach the existing attempt cap without applying a workflow or
sending mail. Tests retain that protection; it is not a core gap to bypass.

Scheduled-reminder tests use the composed core's firm profile read. Transport
fixtures still inject notification and matter-read failures to exercise retries
and durable wall suppression. Reminder delivery uses the declared, namespaced
notification kind `workflows.task_due` required by the core.
`TestScheduledRemindersRefuseMissingOrInvalidFirmTimeZone`
injects missing, empty and invalid profile time zones: each leaves reminders
unsent and retryable and logs the failure without falling back to UTC.

Webhook tolerance defaults to and is capped at the kit's five-minute maximum;
smaller configured tolerances remain effective. Handler tests cover oversized
values (including the maximum integer), valid current signatures, expired and
future signatures, and a shorter configured tolerance.

Full-check results and acceptance status are recorded in the PR body under
"Contributor gaps".
