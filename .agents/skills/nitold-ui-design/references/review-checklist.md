# Review the changed task

Pick the checks relevant to the affected surfaces. For a proposal, label untested expectations. Before editing layout, capture a local screenshot or measure the populated fixture at 390×844 and 1280×900. Repeat with the same data and preferences after the change.

## Browser fixtures

Build the bundle before running `test:browser` as described in `AGENTS.md`. In `web/tests/browser.mjs`, reuse `assertBordered` and `assertNoHorizontalOverflow`. Compare `controlSize` before and after a label change. Check compact peer heights against the local computed `--compact-size`. Verify the affected flow.

- **Main path.** Start with secondary sections closed. Complete the ordinary task and get back to the same context. Try a populated state, missing data, a pending operation and a recoverable failure where applicable.
- **Scope.** Try the relevant roles and record permissions. Check zero, partial and full manage access for bulk changes. Inspect selection across pages. Cancel a destructive dialog and verify that no mutation was sent. Use fixtures for confirmation tests.

## Rendered review

- **Responsive layout.** Compare identifiable works and controls before scrolling. Resize around affected container and viewport breakpoints. Inspect rows and overlays for clipped focus, hidden errors, overflow and disappearing borders on hover.
- **Input.** Reach disclosed controls by keyboard and touch. Preserve focus on open and close, Escape when allowed, and busy guards. In fullscreen, tap the top or bottom edge and use the revealed exit control. Separately test Tab and Shift+Tab. Hidden bars leave the tab order.
- **Touch.** Check the hit area and separation of adjacent card tools and dialog actions with a coarse pointer. Confirm that tapping Cancel near its boundary cannot trigger Delete. Flag any reduction from the existing hit area.
- **Localization.** At narrow widths, switch between `en`, `zh-CN` and `ja`. Check long labels such as Delete permanently and ダウンロード, `.action-label` transitions and localized names when only an icon remains. Keep keys and placeholders aligned.
- **Visual states.** Check both themes and reduced motion for animation changes. Distinguish device testing from touch emulation and identify any missing coverage.

For a review, lead with concrete findings. Give the affected state, user impact, source location and smallest viable correction. If no issue was found, name the states checked and any gaps.
