---
name: nitold-ui-design
description: Plan, implement or review Nitold web UI changes, especially progressive disclosure, visual hierarchy, information density and responsive controls. Use for login, catalog, overview, reader, settings and management workflows. Skip backend-only work and changes with no user-visible effect.
---

# Nitold UI design

Start with the requested task and the current component. Follow [repository rules](../../../AGENTS.md) for actions, labels, deletion, Reader exclusions and verification. Use [PRODUCT.md](../../../PRODUCT.md) for workflow and scope, and [DESIGN.md](../../../DESIGN.md) for visual decisions. Existing behavior in `web/src/` and browser fixtures in `web/tests/browser.mjs` provide the baseline.

## Decide what belongs on screen

Identify the actor, their immediate goal and the primary action or content for each affected state. An ordinary reading state may need no prominent button. Keep reading, browsing and managing distinct.

Before changing visibility, make a short plan for the affected controls. For a substantial change, show the plan in the proposal or review. For a small fix, keep it local to the decision.

| State and scope | What stays visible | Trigger and revealed detail | Exit or recovery |
| --- | --- | --- | --- |
| Example — filtered catalog | Current query, active filters, results and clear action | Help opens search syntax | Dismiss help without changing the query or position |

Read only the references that match the decision.

- Moving, hiding or adding controls? Use [progressive disclosure](references/progressive-disclosure.md) to distinguish permission, task state and frequency.
- Competing accents, cards or repeated copy? Use the [signal-to-noise audit](references/signal-to-noise.md).
- A layout feels sparse, crowded or slow to scan? Use the [density comparison](references/information-density.md).
- Evaluating a proposal or verifying an implementation? Use the [review checklist](references/review-checklist.md).

## Keep the work scoped

Use the existing patterns before adding a component. Keep the task workable without opening advanced options. Preserve required fields, access boundaries, error recovery and the information needed to make decisions. Never invent usage percentages or features to justify a layout.

For planning or review, give recommendations only. Use the diagnostic criteria in [Impeccable](../impeccable/SKILL.md) (`shape` for a new flow, `critique` for an existing one). For read-only work, skip steps that edit files, save reports or proceed to implementation.

When implementing, choose a focused command only if useful. Target `distill` at unnecessary decisions, `quieter` at competing emphasis, or `clarify` at confusing copy. Check suggestions against all repository rules, including exact glossary spellings. Capture a baseline before layout changes and verify the result in a browser.

Explain the key visibility decision and any cost in extra steps, space or discoverability. Distinguish observed results from predicted effects.
