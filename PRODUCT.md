# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Nitold serves people reading and maintaining a self-hosted collection of comics and image galleries on a personal machine or NAS. Readers browse their authorized libraries, find an archive and resume a page. Managers organize the works they can manage. Administrators also maintain the installation, accounts and access policies. One person can do all three jobs.

## Product Purpose

Help a reader recognize a work, open it and continue reading without losing their place. Help a maintainer keep a collection searchable and resolve problems without losing source files. Judge a change by whether those tasks remain easy with real titles, many tags, mixed permissions and interrupted operations.

## Positioning

The collection lives on the operator's storage. Nitold indexes image folders, compressed archives and PDFs. It keeps derived media separate from originals and serves the web client from the Go application. Access to a catalog, its suggestions and its management actions depends on the signed-in account.

## Operating Context

| Task | Path through Nitold | What must survive |
| --- | --- | --- |
| Sign in or redeem an invitation | `/login`, `/register` | Required fields for the current form, validation feedback and the intended return path |
| Find a work | `/` → search, category, sort or filter → results | Library scope, query, order, page and a way to undo filters |
| Inspect or resume | `/archives/:archiveId` → `/read/:archiveId` → back | Reading position, catalog context and the distinction between details and reading |
| Organize works | Catalog selection or archive editor | Which works are selected, including other pages, and which can be changed |
| Maintain a library | `/settings` → authorized section → operation | Target library, consequences, job state and recovery after a failure |

## Capabilities and Constraints

- Reading supports single pages, spreads and continuous vertical scrolling. Account progress can sync across devices. Local-only progress belongs to the current account in this browser. Preserve the user's choice.
- Separate personal preferences from maintenance and administration. Settings navigation depends on role. Archive actions depend on each record's `can_manage`. A selection can span both manageable and read-only works.
- Deleting an archive moves it to the Recycle Bin. It can be restored before cleanup. Permanent deletion from the bin removes the source on disk and can fail on read-only storage. Removing a missing gallery permanently discards its catalog metadata. Make this distinction clear before confirmation.
- Use the shared terminology and Reader exclusions in [AGENTS.md](AGENTS.md). Older feature lists and API names alone do not establish which controls belong in the UI.

## Brand Commitments

Keep the Nitold name and existing `Brand` mark. Use short, concrete verbs consistently across surfaces. State the target and consequence where the user makes a decision. Keep technical detail available when it helps someone diagnose a failure.

## Evidence on Hand

- [Routes and account controls](web/src/main.tsx), [catalog](web/src/Browser.tsx), [overview](web/src/overview/Overview.tsx), [reader](web/src/reader/Reader.tsx) and [settings](web/src/settings/Settings.tsx) define the current workflows.
- [Browser fixtures](web/tests/browser.mjs) exercise examples of real interaction states. They provide no usage-frequency data. Treat guesses about common actions as hypotheses.

## Product Principles

1. Prioritize finding and reading works. Advanced configuration should never be a prerequisite for ordinary reading.
2. Preserve context across navigation, disclosure and recovery. Show the active scope before a user changes it.
3. Keep enough information together to compare works or diagnose a job. Defer details until the user has a reason to inspect them.
4. Make differences in access, persistence and reversibility clear at the point of action.

## Accessibility & Inclusion

Support keyboard, pointer and touch use, narrow screens, light and dark themes, and reduced motion. The interface serves English, Simplified Chinese and Japanese readers. Keep localized control names, meaningful focus order and visible feedback when labels collapse or content changes.
