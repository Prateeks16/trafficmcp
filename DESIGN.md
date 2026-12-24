---
name: trafficmcp
description: A flat graphite workbench; hosts on the left, requests above, one request beside its response below; strong colour only for what went wrong.
colors:
  frame: "#f3f3f4"
  pane: "#ffffff"
  line: "#dcdce0"
  label: "#1d1d1f"
  secondary: "#5f5f67"
  accent: "#1d1d1f"
  on-accent: "#ffffff"
  live: "#1f9d48"
  client: "#ff9500"
  client-text: "#a04800"
  server: "#ff3b30"
  server-text: "#c8102e"
  violet: "#67479c"
  teal: "#14665f"
  blue: "#2a5c98"
  plum: "#98306a"
  green: "#3c6637"
  frame-dark: "#1b1b1d"
  pane-dark: "#232325"
  line-dark: "#38383b"
  label-dark: "#ececee"
  secondary-dark: "#a5a5ab"
typography:
  body:
    fontFamily: "Geist, system-ui, sans-serif"
    fontSize: "0.8125rem"
    fontWeight: 400
    lineHeight: 1.45
  data:
    fontFamily: "Geist Mono, ui-monospace, Consolas, monospace"
    fontSize: "0.75rem"
    fontWeight: 400
    lineHeight: 1.6
  heading:
    fontFamily: "Geist, system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 650
  verdict:
    fontFamily: "Geist, system-ui, sans-serif"
    fontSize: "1.125rem"
    fontWeight: 400
    lineHeight: 1.4
    letterSpacing: "-0.012em"
rounded:
  control: "5px"
  badge: "4px"
  switch: "999px"
spacing:
  row: "24px"
  section: "16px"
components:
  button:
    backgroundColor: "{colors.pane}"
    textColor: "{colors.label}"
    rounded: "{rounded.control}"
    padding: "4px 11px"
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.on-accent}"
    rounded: "{rounded.control}"
    padding: "4px 11px"
---

# Design System: trafficmcp

## Overview

A workbench in the manner of desktop API clients: flat panes that fill the window and meet at thin lines. The sidebar is a map of the traffic, the bar above the content holds the filter, and the content is either the Overview or the Log. In the Log, the selected request sits beside its response, so both are read at once. trafficmcp records requests and does not send them, so nothing on the page looks like a composer.

Fully offline: the fonts are part of the program, and there are no files or requests from other servers (enforced by `web/web_test.go`).

## Colors

- **frame / pane / line**: the bars and the sidebar, the content, and the lines between them.
- **label / secondary**: text, and quieter text that still reads at 4.5:1 on both surfaces.
- **accent**: black in light mode, near white in dark mode: Copy as curl, the open tab, focus rings.
- **client / server**: 4xx, and 5xx or failed. Fills are the bright values, words the `-text` ones.
- **violet, teal, blue, plum, green**: muted. Methods (GET, POST, PUT and PATCH, DELETE) and JSON (teal keys, green strings, violet numbers) only.
- **live**: the dot that says the capture is running.

**The State Rule.** Orange and red mean that something went wrong, and nothing else uses them. That is why DELETE is plum, not red. A healthy request is plain text with a grey dot.

## Typography

Geist for the interface, Geist Mono for data (hosts, paths, methods, headers, bodies, the filter). They are one family, so the two sit on the same line within a row, and the page looks the same on every system. Both files hold Latin letters only; other scripts use the fonts of the system. Ligatures are off, because captured text has to show every character as it is. Sizes are in rem, so the text size of the browser scales the page. Only the table rows stay in px, because table.js places them by a fixed height.

## Layout

- **Top bar**: sidebar button, name, the Overview/Log switch in the middle, the live state and the HAR buttons.
- **Sidebar** (17rem): Find, All requests, then hosts as folders. Local hosts come first and start open; the rest are alphabetical. The order never follows the traffic, so nothing moves under the mouse.
- **Filter bar**: the scope label, the filter, and the count.
- **Overview**: one line (requests, failed, and a smaller last updated with Refresh beside it), then Problems beside Traffic and Hosts (one column under 1180px).
- **Log**: the table above, request and response side by side below.
- **Status bar**: the keys, and which requests are in view.
- Under 900px the sidebar lies over the page and starts closed. Under 640px request and response stack.

## Elevation & Depth

Flat. Only what lies over the page has a shadow: the sidebar in a narrow window, the filter error and the HAR message.

## Shapes

5px controls, 4px badges and labels, a pill for the two switches. Panes have square corners.

## Components

- **Tree item.** Method, path, mark, count. The mark is a disc for server errors and failures and a ring for client errors, so it does not depend on colour alone.
- **Scope label.** What was picked in the sidebar or the Overview, with a button to remove it. It never changes the text of the filter.
- **Badges.** Status with its name, time, and size, above the response. Only the status is tinted, and only when it went wrong.
- **Tabs.** Text with a 2px line under the open one, and the number of headers or query fields.
- **JSON.** Line numbers in a gutter. A number is the line in the fully open text, so closing a part does not change the others.
- **Messages.** The body tab of a WebSocket: number, Sent or Received, time and size in quiet text over each message, a line between them, newest at the bottom. Directions are words, without colour.
- **Table row.** Status dot then code; failed rows faintly red; the selected row grey; new rows flash grey once.
- **Timeline and lanes.** Grey for healthy, orange and red at the base. A failure's share of the status bar is drawn broken.

## Motion

Small and only to explain: the switch slides, the triangle of a folder turns, the request pane rises 12px as it opens and leaves the same way. Rows select when the button goes down, not up.

## Do's and Don'ts

### Do:
- Keep words at 4.5:1 or better in both themes.
- Respect `prefers-reduced-motion` (fades only) and `prefers-contrast: more`.
- Keep `--row-height` and `--head-height` equal to the numbers in table.js.

### Don't:
- Don't use orange or red for anything but errors.
- Don't add cards, blur or shadows to panes.
- Don't load fonts, images or scripts from another server.
- Don't put text into the page as HTML: only `textContent` (enforced by a test).
