// Small helpers to build page elements and to write numbers.
//
// Captured text comes from any website, and can contain HTML with scripts. So
// this UI puts text into the page in one way only: as textContent, which the
// browser never reads as HTML. Never use a property or function that does. A
// Go test (web/web_test.go) checks that.

// element makes an element with a CSS class and either a text or children.
export function element(tag, className, content = '') {
  const made = document.createElement(tag);
  if (className) made.className = className;
  if (Array.isArray(content)) {
    made.append(...content); // append also treats a string as plain text
  } else {
    made.textContent = content;
  }
  return made;
}

// formatSize writes bytes in the same way as the command line: 1KB is 1000B.
export function formatSize(bytes) {
  if (bytes < 1000) return `${bytes}B`;
  let value = bytes / 1000;
  let unit = 'KB';
  for (const next of ['MB', 'GB']) {
    if (value < 999.95) break; // from there on, it would show as 1000.0
    value /= 1000;
    unit = next;
  }
  return value.toFixed(1) + unit;
}

export function formatDuration(milliseconds) {
  if (milliseconds < 1000) return `${milliseconds}ms`;
  return `${(milliseconds / 1000).toFixed(1)}s`;
}

// statusClass returns the CSS class that gives a status its colour.
export function statusClass(row) {
  if (row.failed) return 'status-failed';
  return `status-${Math.floor(row.status / 100)}xx`;
}

// statusText marks a failed exchange with a cross. It can have a status too, if
// the connection broke in the middle of the response.
export function statusText(row) {
  if (!row.failed) return String(row.status);
  return row.status ? `✕ ${row.status}` : '✕ failed';
}
