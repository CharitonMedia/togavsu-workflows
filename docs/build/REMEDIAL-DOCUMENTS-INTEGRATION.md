# Proposed module assignment: Workflows to Documents integration

Task ID: `b3-remedial-workflows-documents`.

Planning only. No product code until the exact task contract is locked and approved.

## Scope

Wire Workflows document steps to the real `documents.generate.v1` provider. Replace fixture-only integration evidence with an actual installed-provider integration test.

## Acceptance

1. A workflow document step resolves the real Documents provider through the module contract registry; no test-only provider satisfies acceptance.
2. An authorized synthetic workflow generates a document in the correct core matter folder and returns its file ID/version to the workflow run.
3. Replaying a completed step does not create duplicate documents or duplicate side effects.
4. Missing provider, denied access, invalid template and provider failure produce a visible failed/held step with a safe retry path; no false success.
5. An end-to-end test installs both actual modules and verifies the contract handshake and generated-file readback.

## Non-goals

No new workflow designer, changes to task/deadline/calendar semantics, live client data, release publication or deployment.
