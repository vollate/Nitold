# Progressive disclosure

For every control whose placement changes, ask who can use it, when they need it and how often it matters. Inspect the route, record permissions and interaction state before inferring frequency. A required invitation code belongs on the registration form even if registration is rare.

| Level | Decision | Nitold example |
| --- | --- | --- |
| L0 | Needed to perform or understand the current task. Show immediately. | Search and active filters while browsing, Read or Continue on Overview. |
| L1 | Useful supporting detail. Provide one recognizable action. | Search syntax behind Help, extra tags behind the localized `+N` control. |
| L2 | Relevant only inside a specific task. Reveal on entering that task. | Enter multi-select to replace the ordinary utility row with BatchBar, even before the first item is picked. |
| L3 | Specialized configuration. Keep a named route in the appropriate section. | Reader defaults under personal settings, plugin configuration under administration. |

Levels describe relevance. They impose no click quota. A low-frequency control can become essential when the state changes. Surface pending work, failures and recovery at the affected operation, including when the detail section starts collapsed.

Preserve existing paths to library scope, categories, sorting, view selection, pagination, multi-select and Overview actions unless the task calls for a change. Guessed usage frequency alone cannot justify extra steps. Keep session controls such as page turns, the drawer and reading mode within the reader. Personal defaults belong in Settings.

## Follow a transition all the way back

1. **Entry.** Give the trigger a specific localized name. Preserve keyboard and touch access when text is hidden. Keep contextual help optional.
2. **Scope.** Keep the total and off-page context visible. Use each work's `can_manage` and check the specific action's scope using the table below.
3. **Decision.** Confirm destructive operations in the shared Dialog with scope and consequences. For example, two manageable works out of five yield Delete (2/5) and a confirmation covering two. Cancel changes nothing.
4. **Exit.** Distinguish dismissing a draft from applying it. The catalog display popover stages a change until Save. Settings applies the same fields live. Preserve the list and return focus to a logical control when an overlay closes.

## Batch scope

| Manageable works | Delete | Other actions |
| --- | --- | --- |
| None | Omit | Disable bulk tag editing. Omit plugin actions. Keep personal actions available for selected works. |
| Some | Show `Delete (n/total)` for the manageable subset | Show the scope for tag edits. Pass only manageable works to plugin selection and check plugin eligibility. |
| All, nonempty | Show `Delete` without a fraction | Keep normal eligibility checks. |

Favorites, read status and downloads use the selection. Removal from a category depends on that category's library. Check `web/src/browser/BatchBar.tsx` before reusing a permission condition.

Further reading in Universal Design Principles covers [progressive disclosure](https://github.com/Deibler/universal-design-principles/tree/main/plugins/cognition-and-learnability-principles/skills/progressive-disclosure) and [default visibility](https://github.com/Deibler/universal-design-principles/tree/main/plugins/cognition-and-learnability-principles/skills/progressive-disclosure-defaults-and-tucking).
