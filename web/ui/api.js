// Everything that talks to the server. The endpoints are described in
// internal/api/api.go.

// get fetches an address, and turns an error answer into an Error with the
// message of the server. Its status tells a bad filter from a lost connection.
async function get(address, signal) {
  return checked(await fetch(address, { signal }));
}

async function checked(response) {
  if (!response.ok) {
    const text = (await response.text()).trim();
    const error = new Error(text);
    if (response.headers.get('Content-Type') === 'application/json') {
      const { error: message, field } = JSON.parse(text); // from writeRuleError
      Object.assign(error, { message, field });
    }
    error.status = response.status;
    throw error;
  }
  return response;
}

// loadRows gets all rows that match the filter. The server sends at most 10,000
// at once, the newest first, so ask for older ones until there are no more.
export async function loadRows(filter, signal) {
  const pages = [];
  let before = 0; // 0 means: start with the newest
  let page;
  do {
    const query = new URLSearchParams({ filter, before, limit: 10000 });
    page = await (await get(`/api/sessions?${query}`, signal)).json();
    pages.unshift(page);
    before = page.rows[0]?.id;
  } while (page.more);

  const newest = pages.at(-1);
  return {
    run: newest.run,
    lastID: newest.last_id,
    total: newest.total,
    rows: pages.flatMap((p) => p.rows),
  };
}

export async function loadDetail(id, signal) {
  return (await get(`/api/sessions/${id}`, signal)).json();
}

// loadComparison gets what two requests have in common and what not.
export async function loadComparison(a, b) {
  return (await get(`/api/compare?a=${a}&b=${b}`)).json();
}

// loadCalls gets the tokens and the cost of calls to language models.
export async function loadCalls(ids) {
  return (await get(`/api/calls?ids=${ids.join(',')}`)).json();
}

// loadMessages gets the WebSocket messages after the one with this number.
export async function loadMessages(id, after, signal) {
  return (await get(`/api/sessions/${id}/messages?after=${after}`, signal)).json();
}

// loadCode gets a command or a program that repeats a request. The language is
// curl, python, javascript or go.
export async function loadCode(id, language) {
  const path = language === 'curl' ? 'curl' : `code/${language}`;
  return (await (await get(`/api/sessions/${id}/${path}`)).text()).trimEnd();
}

export function rawBodyAddress(id, part) {
  return `/api/sessions/${id}/body/${part}?raw=1`;
}

// exportFile saves the requests as a file. The format is har or saz.
export async function exportFile(format, filter) {
  const query = new URLSearchParams({ filter });
  await save(await get(`/api/${format}?${query}`), `sentreq.${format}`);
}

// save lets the browser store an answer as a file.
async function save(response, name) {
  const link = document.createElement('a');
  link.href = URL.createObjectURL(await response.blob());
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

export async function importFile(file) {
  const response = await checked(await fetch(`/api/${formatOf(file.name)}`, {
    method: 'POST', body: file, headers: { 'Content-Type': file.type || 'application/octet-stream' },
  }));
  return response.json();
}

// formatOf goes by the name of a file. A HAR can also be called export.json.
export function formatOf(name) {
  return /\.saz$/i.test(name) ? 'saz' : 'har';
}

// loadDraft gets a captured request for the composer, and sendRequest sends one.
// It takes until the whole answer is there.
export async function loadDraft(id) {
  return (await get(`/api/sessions/${id}/draft`)).json();
}

export async function sendRequest(message, signal) {
  return write('POST', '/api/send', message, signal);
}

// What waits at a breakpoint.
export async function loadPaused(id, signal) {
  return (await get(`/api/paused/${id}`, signal)).json();
}

export async function decidePaused(id, decision) {
  return write('POST', `/api/paused/${id}`, decision);
}

export async function continueAll() {
  return write('POST', '/api/paused/continue', {});
}

// loadRow gets one row again, or null if it is no longer in memory.
export async function loadRow(id, filter) {
  try {
    return await (await get(`/api/sessions/${id}/row?${new URLSearchParams({ filter })}`)).json();
  } catch (error) {
    if (error.status === 404) return null;
    throw error;
  }
}

// The rules. The server takes changes only as JSON, and only from this page.

export async function loadRules() {
  return (await get('/api/rules')).json();
}

export async function loadRule(id) {
  return (await get(`/api/rules/${id}`)).json();
}

// loadMock gets a rule that would mock a captured request. It is not in the list.
export async function loadMock(sessionID) {
  return (await get(`/api/sessions/${sessionID}/mock`)).json();
}

export async function createRule(rule, index) {
  return write('POST', index === undefined ? '/api/rules' : `/api/rules?at=${index}`, rule);
}

export async function saveRule(id, rule) {
  return write('PUT', `/api/rules/${id}`, rule);
}

export async function deleteRule(id) {
  return write('DELETE', `/api/rules/${id}`);
}

export async function moveRule(id, to) {
  return write('POST', `/api/rules/${id}/move`, { to });
}

export async function switchRule(id, on) {
  return write('POST', `/api/rules/${id}/switch`, { on });
}

export async function importRules(file) {
  return write('POST', '/api/rules/import', file);
}

export async function exportRules() {
  await save(await get('/api/rules/export'), 'sentreq-rules.json');
}

// saveNetwork changes the simulated network, and returns what counts now.
export async function saveNetwork(settings) {
  return write('PUT', '/api/network', settings);
}

async function write(method, address, content, signal) {
  const body = content instanceof Blob ? content : JSON.stringify(content);
  const response = await checked(await fetch(address, { method, body, signal, headers: { 'Content-Type': 'application/json' } }));
  return response.json();
}

// openStream calls onRow for every new session after lastID. It calls onRules when
// the rules have changed, onNetwork when the simulated network has, and onPaused
// when something stops at a breakpoint or goes on, and all of them once at the
// start. An EventSource connects again by itself, and the server then goes on where
// it stopped.
export function openStream({ filter, lastID, onHello, onRow, onRules, onNetwork, onPaused, onLost }) {
  const query = new URLSearchParams({ filter, since: lastID });
  const stream = new EventSource(`/api/stream?${query}`);
  stream.addEventListener('hello', (event) => onHello(JSON.parse(event.data).run));
  stream.addEventListener('message', (event) => onRow(JSON.parse(event.data)));
  stream.addEventListener('rules', (event) => onRules(JSON.parse(event.data)));
  stream.addEventListener('network', (event) => onNetwork(JSON.parse(event.data)));
  stream.addEventListener('paused', (event) => onPaused(JSON.parse(event.data)));
  // After some errors, the browser gives up instead of trying again.
  stream.addEventListener('error', () => onLost(stream.readyState === EventSource.CLOSED));
  return stream;
}
