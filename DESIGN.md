---
name: trafficmcp
description: A flat graphite workbench; hosts on the left, requests above, one request beside its response below, rules in a view of their own; strong colour only for what went wrong.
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

A workbench in the manner of desktop API clients: flat panes that fill the window and meet at thin lines. The sidebar is a map of the traffic, the bar above the content holds the filter, and the content is the Overview, the Log or the Rules. In the Log, the selected request sits beside its response, so both are read at once. The first two views only show traffic. Rules change it, so they have a view of their own, and every view says when any are on. A request can also be written or changed by hand, to send it or to let it go on from a breakpoint. That form takes the place of the details under the table, so the traffic stays in view.

Fully offline: the fonts are part of the program, and there are no files or requests from other servers (enforced by `web/web_test.go`).

## Colors

- **frame / pane / line**: the bars and the sidebar, the content, and the lines between them.
- **label / secondary**: text, and quieter text that still reads at 4.5:1 on both surfaces.
- **accent**: black in light mode, near white in dark mode: Copy as curl, the open tab, focus rings.
- **client / server**: 4xx, and 5xx or failed. Fills are the bright values, words the `-text` ones.
- **violet, teal, blue, plum, green**: muted. Methods (GET, POST, PUT and PATCH, DELETE) and JSON (teal keys, green strings, violet numbers) only.
- **live**: the dot that says the capture is running.

**The State Rule.** Orange and red mean that something went wrong, and nothing else uses them. That is why DELETE is plum, not red. A healthy request is plain text with a grey dot. A rule is no error either: what it touched has a grey mark, and a mocked 503 is red because of its status.

## Typography

Geist for the interface, Geist Mono for data (hosts, paths, methods, headers, bodies, the filter). They are one family, so the two sit on the same line within a row, and the page looks the same on every system. Both files hold Latin letters only; other scripts use the fonts of the system. Ligatures are off, because captured text has to show every character as it is. Sizes are in rem, so the text size of the browser scales the page. Only the table rows stay in px, because table.js places them by a fixed height.

## Layout

- **Top bar**: sidebar button, name, the Overview/Log/Rules switch in the middle, the live state, Import and Export. Export opens a menu with the formats, HAR and SAZ.
- **Notice**: a grey line under the top bar, in every view and at every width. It is there only while rules are on (how many, with a link), while the network is simulated (its numbers, with Turn off), while something waits at a breakpoint (how many, with Show and Continue all), or while agents can change traffic. The title of the page has the number that waits too.
- **Sidebar** (17rem): Find, All requests, then hosts as folders. Local hosts come first and start open; the rest are alphabetical. The order never follows the traffic, so nothing moves under the mouse.
- **Filter bar**: the scope label, the filter, and the count. In the Log, New request too.
- **Overview**: one line (requests, failed, and a smaller last updated with Refresh beside it), then Problems beside Traffic, Model calls and Hosts (one column under 1180px). Model calls is there only if the window has some: a sentence with the sum, then a line for each model, the most expensive first.
- **Log**: the table above, request and response side by side below. Notes about rules and replays stand over both halves. When the table is narrower than 1000px, the Program column hides first; the details still have it. The comparison of two requests has the same place. So has the request form, for sending and for breakpoints: address and headers on the left, the body on the right.
- **Rules**: the list from top to bottom, as the rules apply, and the form for one of them beside it. Over the list is the simulated network, in one line, with a second one for its numbers: it changes all traffic, so it belongs here and needs no room in the top bar. The filter bar is not here, as it would do nothing.
- **Status bar**: the keys, and which requests are in view.
- Under 900px the sidebar lies over the page and starts closed. The Rules view then shows the list or the form, not both. Under 640px request and response stack.

## Elevation & Depth

Flat. Only what lies over the page has a shadow: the sidebar in a narrow window, the filter error, the menu under Export and the message at the bottom.

## Shapes

5px controls, 4px badges and labels, a pill for switches. Panes have square corners.

## Components

- **Tree item.** Method, path, mark, count. The mark is a disc for server errors and failures and a ring for client errors, so it does not depend on colour alone.
- **Scope label.** What was picked in the sidebar or the Overview, with a button to remove it. It never changes the text of the filter.
- **Badges.** Status with its name, time, size, and the program that sent the request, above the response. Only the status is tinted, and only when it went wrong.
- **Marks.** A word in a grey frame: `rule`, `mock`, `file`, `block`, `manual`, `edited`, `sent`, `replay` on a request, `agent` on a rule. Never tinted.
- **Rule.** A switch, the name, what it matches in Geist Mono, what it does in quiet text, then the buttons to move and delete it. A click on the text opens the form.
- **Form.** Labels over the fields, one column, only the fields of the chosen action. Save and Cancel stay in view at the top. A mistake is written in red under its field, and the focus goes there.
- **Network.** A choice, the hosts, Apply. The numbers of a preset are in view, but quiet and not to be edited. Nothing changes before Apply. What the user is writing stays when another page changes the network.
- **Request form.** One for a new request, a captured one, and what waits at a breakpoint. The buttons are at the top, the main one last. A body that cannot be edited is one line that says why, with a link to write a text instead. While a request is under way, the fields are quiet and Cancel stops it.
- **Comparison.** Three columns: the name, then one for each request, with the two requests in a line that stays at the top. Under 640px the name stands over the two values. What differs has a `≠` in front, a bold name and a grey ground, never a tint: different is not wrong. In texts, `−` and `+` mark the lines, as in diff. Only the differences are in view at first, each part says how many more are the same, and Show all adds them. A value that one of the two lacks is the word missing, in italics.
- **Waiting.** The word in the status column, with a ring in place of the dot, in the colour of text: nothing has gone wrong. The form says in how much time it goes on by itself. Edits stay when another row is selected, and so do both texts when the form changes between the request and an answer to it. If the wait ends before the user is done, the text stays in view, quiet and without the buttons that decide, and the title says what happened. For an edit that is out of view, a message offers to show it.
- **Message.** At the bottom, over the page. Nothing asks "are you sure?": deleting a rule and closing a changed form offer Undo for 20 seconds, also with Ctrl+Z. A message about a lost edit comes back after another one that took its place.
- **Answer of #12.** A tab beside Query for a request that repeats another one: the old answer, next to the new one. It opens by itself after Send.
- **Menu.** A short list under the button that opened it, each choice with a few quiet words. It is a `popover`, so the browser closes it on Esc and on a click elsewhere.
- **Tabs.** Text with a 2px line under the open one, and the number of headers or query fields.
- **Model.** The first tab on both sides for a call to a language model, open by itself until the user picks another one. Left is the conversation: who in bold with the number of the message, a line between turns, tool calls named in quiet text. Right are the facts as names and values, then the reply. No colours for roles. Text stays as it was sent, without Markdown.
- **Fold.** A text over 1,500 characters or 25 lines starts closed: its beginning, then its size in quiet text. Open, a line on the left holds it together.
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
- Don't use `confirm()` or `alert()`; do it, and offer Undo.
- Don't put text into the page as HTML: only `textContent` (enforced by a test).
