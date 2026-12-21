---
name: trafficmcp
description: Graphite glass, black, white and greys in the manner of Apple's materials; colour only for what went wrong.
colors:
  field: "#e4e4e7"
  glass: "rgba(255, 255, 255, 0.6)"
  glass-solid: "#f6f6f7"
  label: "#1d1d1f"
  secondary: "rgba(60, 60, 67, 0.75)"
  hairline: "rgba(60, 60, 67, 0.14)"
  fill: "rgba(118, 118, 128, 0.12)"
  accent: "#1d1d1f"
  on-accent: "#ffffff"
  ok: "#8e8e93"
  live: "#30d158"
  client: "#ff9500"
  client-text: "#a84c00"
  server: "#ff3b30"
  server-text: "#c8102e"
  field-dark: "#000000"
  glass-dark: "rgba(44, 44, 46, 0.55)"
  label-dark: "#f5f5f7"
  accent-dark: "#f5f5f7"
  on-accent-dark: "#000000"
typography:
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: 1.45
  data:
    fontFamily: "ui-monospace, SF Mono, Cascadia Mono, Menlo, Consolas, monospace"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.5
  heading:
    fontFamily: "-apple-system, BlinkMacSystemFont, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, sans-serif"
    fontSize: "15px"
    fontWeight: 650
    letterSpacing: "-0.012em"
  verdict:
    fontFamily: "-apple-system, BlinkMacSystemFont, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, sans-serif"
    fontSize: "19px"
    fontWeight: 450
    lineHeight: 1.38
    letterSpacing: "-0.018em"
rounded:
  panel: "18px"
  control: "10px"
  pill: "999px"
spacing:
  gap: "12px"
  card: "16px 18px"
  row: "24px"
components:
  button:
    backgroundColor: "{colors.fill}"
    textColor: "{colors.label}"
    rounded: "{rounded.pill}"
    padding: "6px 13px"
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.on-accent}"
    rounded: "{rounded.pill}"
    padding: "6px 13px"
  panel:
    backgroundColor: "{colors.glass}"
    rounded: "{rounded.panel}"
    padding: "16px 18px"
---

# Design System: trafficmcp

## Overview

The UI is a set of translucent graphite panels floating over a still field of greys (black in dark mode), as with Apple's materials: the toolbar, the cards of the Overview, the request list and the detail pane are each a pane of frosted glass. The glass gives depth and groups the work; every text still sits on a surface that keeps it legible. Everything is black, white or grey; the only colours are orange for 4xx, red for 5xx and failures, and one small green dot that says the capture is live.

Fully offline: system fonts, no files or requests from other servers (enforced by `web/web_test.go`).

## Colors

- **field + three glows**: the page behind the glass, three large grey radial glows that never move.
- **glass**: panels. `glass-solid` replaces it where text scrolls under a surface (the table head), and for reduced transparency.
- **label / secondary / hairline / fill**: text, secondary text, dividers, and the soft fill of buttons, inputs, segmented tracks and grouped lists.
- **accent**: black in light mode, near-white in dark mode: the primary button (Copy as curl), focus rings, the selection tint, the segmented thumb's text.
- **ok / client / server**: status. Healthy is grey (`ok`); 4xx and 5xx fills use the bright system orange and red, and their text the darker `-text` values so it reads at 4.5:1 or better on glass.
- **live**: the green dot of the Live pill, the one green on the page.

**The State Rule.** A healthy request is plain text with a grey dot. Orange and red mark only client errors, server errors and failures.

## Typography

System font for the interface, system monospace for data (URLs, hosts, paths, headers, bodies, the filter). Sizes: 11.5px column heads and captions, 12-13px body and data, 15px card titles, 17px empty-state titles, 19px the verdict sentence. Larger text gets tighter tracking (-0.012em to -0.018em). Section heads inside the detail pane are 11.5px uppercase secondary.

## Layout

- A floating toolbar: name and icon, the Overview/Log segmented control, the search-style filter field, the live pill and count, the HAR buttons.
- The work area under it, 12px gaps: on the Overview, the verdict card, then Problems beside Traffic and Hosts (one column under 1100px); on the Log, the list and the detail pane side by side (stacked under 900px).
- Table rows stay 24px (`--row-height` in style.css equals `rowHeight` in table.js).

## Elevation & Depth

Panels: `blur(28px) saturate(180%)`, a 1px bright edge, an inner top highlight, and a soft two-step shadow. Never stack glass on glass: rows, lists and code blocks inside a panel use the flat `fill`, not another blur.

## Shapes

18px panels, 10px controls, pills for buttons and status, 6px row highlights, round 6px status dots.

## Components

- **Segmented control.** A fill track with a white thumb that slides to the chosen segment (CSS `:has`, 320ms ease close to a critically damped spring). Used for views, the time window and the detail tabs.
- **Button.** Fill pill; scales to 0.96 on press, at once. The primary one is solid black (white in dark mode).
- **Filter field.** Search icon, monospace text, a `/` key hint; focus gives a graphite ring, an error a red ring and a floating message under it.
- **Status pill.** In Problems and the detail title: a tinted pill in the status colour.
- **Table row.** Status dot then code; monospace host and path; failed rows faintly red; selected rows a grey tint; new rows flash a grey tint once.
- **Timeline and lanes.** Grey for healthy, orange and red stacked at the base; rounded 2px bars. A failure's share of the status bar is drawn broken (dashed).
- **Grouped list.** Headers and timing as name/value pairs on a rounded `fill` block; JSON and text bodies the same.
- **Detail pane.** Materializes on open: opacity, a 10px slide and a 6px blur resolving together. It leaves the way it came (to the right, or down when it sits below the list) on the mirrored curve, and selecting a row on the way out catches it.
- **Table head.** Solid, with no divider line; a soft fade appears under it only once rows scroll beneath it.
- **Response.** Rows select when the button goes down, not up; buttons scale on press. Bigger surfaces (list, detail) carry more blur and a deeper shadow than the toolbar and cards.
- **Text size.** Every size is in rem, so the browser's text-size setting scales the page; only the table rows stay in px, because table.js gives them a fixed height.

## Do's and Don'ts

### Do:
- Keep text on surfaces that hold 4.5:1; use the `-text` status colours for words.
- Respect `prefers-reduced-motion` (fades only), `prefers-reduced-transparency` (solid panels) and `prefers-contrast: more`.
- Give press feedback on pointer-down.

### Don't:
- Don't put glass on glass, or animate the background field.
- Don't load fonts, images or scripts from another server.
- Don't put text into the page as HTML: only `textContent` (enforced by a test).
