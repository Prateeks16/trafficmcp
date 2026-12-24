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
  if (row.unfinished) return 'status-waiting';
  if (row.failed) return 'status-failed';
  return `status-${Math.floor(row.status / 100)}xx`;
}

// statusText marks a failed exchange in words. It can have a status too, if the
// connection broke in the middle of the response.
export function statusText(row) {
  if (row.unfinished) return row.waits ? 'waiting' : 'under way'; // see breakpoints
  if (!row.failed) return String(row.status);
  return row.status ? `${row.status} failed` : 'failed';
}

// statusPhrase is the usual name of a status. The server may have sent another
// one, which the proxy does not keep.
export function statusPhrase(status) {
  return phrases[status] ?? '';
}

const phrases = {
  101: 'Switching Protocols',
  200: 'OK', 201: 'Created', 202: 'Accepted', 204: 'No Content', 206: 'Partial Content',
  301: 'Moved Permanently', 302: 'Found', 303: 'See Other', 304: 'Not Modified',
  307: 'Temporary Redirect', 308: 'Permanent Redirect',
  400: 'Bad Request', 401: 'Unauthorized', 403: 'Forbidden', 404: 'Not Found',
  405: 'Method Not Allowed', 408: 'Request Timeout', 409: 'Conflict', 410: 'Gone',
  413: 'Content Too Large', 415: 'Unsupported Media Type', 422: 'Unprocessable Content',
  429: 'Too Many Requests',
  500: 'Internal Server Error', 501: 'Not Implemented', 502: 'Bad Gateway',
  503: 'Service Unavailable', 504: 'Gateway Timeout',
};

// ruleMarks returns small labels for what is not plain traffic: an answer that a
// rule made up, a change by a rule, and a request that no program sent by itself.
export function ruleMarks(row) {
  const marks = [];
  if (row.rule) {
    const made = { mock: 'A rule answered this, not the server', file: 'A rule answered this with a file', block: 'A rule blocked this', manual: 'You answered this by hand, not the server' };
    marks.push([row.rule === 'changed' ? 'rule' : row.rule, made[row.rule] ?? 'A rule changed this, delayed it or paused it']);
  }
  if (row.edited) {
    marks.push(['edited', `You edited the ${row.edited === 'both' ? 'request and the response' : row.edited} at a breakpoint`]);
  }
  if (row.sent) marks.push(['sent', 'You sent this request from here']);
  if (row.replay) marks.push(['replay', 'An agent sent this request again']);
  return marks.map(([word, title]) => {
    const mark = element('span', 'mark-word', word);
    mark.title = title;
    return mark;
  });
}

// methodClass returns the CSS class that gives a method its colour.
export function methodClass(method) {
  return /^(GET|POST|PUT|PATCH|DELETE)$/.test(method) ? `method-${method.toLowerCase()}` : 'method-other';
}

// methodShort fits a method into the narrow column of the sidebar.
export function methodShort(method) {
  return { DELETE: 'DEL', PATCH: 'PTCH', OPTIONS: 'OPT', CONNECT: 'CONN' }[method] ?? method;
}
