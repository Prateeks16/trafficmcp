// Everything that talks to the server. The endpoints are described in
// internal/api/api.go.

// get fetches an address, and turns an error answer into an Error with the
// message of the server. Its status tells a bad filter from a lost connection.
async function get(address, signal) {
  return checked(await fetch(address, { signal }));
}

async function checked(response) {
  if (!response.ok) {
    const error = new Error((await response.text()).trim());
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

// loadMessages gets the WebSocket messages after the one with this number.
export async function loadMessages(id, after, signal) {
  return (await get(`/api/sessions/${id}/messages?after=${after}`, signal)).json();
}

export async function loadCurl(id) {
  return (await (await get(`/api/sessions/${id}/curl`)).text()).trimEnd();
}

export function rawBodyAddress(id, part) {
  return `/api/sessions/${id}/body/${part}?raw=1`;
}

export async function exportHAR(filter) {
  const query = new URLSearchParams({ filter });
  const response = await checked(await fetch(`/api/har?${query}`));
  const link = document.createElement('a');
  link.href = URL.createObjectURL(await response.blob());
  link.download = 'trafficmcp.har';
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

export async function importHAR(file) {
  const response = await checked(await fetch('/api/har', {
    method: 'POST', body: file, headers: { 'Content-Type': 'application/json' },
  }));
  return response.json();
}

// openStream calls onRow for every new session after lastID. An EventSource
// connects again by itself, and the server then goes on where it stopped.
export function openStream({ filter, lastID, onHello, onRow, onLost }) {
  const query = new URLSearchParams({ filter, since: lastID });
  const stream = new EventSource(`/api/stream?${query}`);
  stream.addEventListener('hello', (event) => onHello(JSON.parse(event.data).run));
  stream.addEventListener('message', (event) => onRow(JSON.parse(event.data)));
  // After some errors, the browser gives up instead of trying again.
  stream.addEventListener('error', () => onLost(stream.readyState === EventSource.CLOSED));
  return stream;
}
