// Turns a request or a response into the values of the form that edits it, and
// back. Nothing in here touches the page, so web/testdata can test it alone.

import { FieldError, headerLines, headersFrom } from './rule-form.js';

// messageValues returns what the form shows for a draft of the server.
export function messageValues(draft) {
  return {
    method: draft.method ?? 'GET',
    url: draft.url ?? '',
    status: String(draft.status || 200),
    headers: headerLines(draft.headers),
    body: draft.body ?? '',
  };
}

// messageOf makes what the server wants. kind is "request" or "response", and
// keepBody says that the original body goes along as it is. It throws a
// FieldError for what cannot be read; the server finds all other mistakes.
export function messageOf(kind, values, keepBody) {
  const message = { headers: headersFrom(values, 'headers') };
  if (keepBody) message.keep_body = true;
  else message.body = values.body;
  if (kind === 'request') {
    if (!values.url.trim()) throw new FieldError('url', 'the address is missing');
    return { ...message, method: values.method, url: values.url };
  }
  const status = values.status.trim();
  if (!/^\d{3}$/.test(status)) throw new FieldError('status', 'write a number such as 200 or 404');
  return { ...message, status: Number(status) };
}

// keptText says why the body cannot be edited, and what happens to it.
export function keptText({ size, why, streams }, formatSize) {
  if (streams) return `The body stays as it is, because ${why}.`;
  return `The body stays as it is: ${formatSize(size)}, ${why}.`;
}

// timeLeft writes how long something still waits: "4:05".
export function timeLeft(milliseconds) {
  const seconds = Math.max(0, Math.ceil(milliseconds / 1000));
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
}

// changedParts returns the IDs of the exchanges that are not in the same state in
// both maps. A state is the part that waits, or "" while it goes on; one that is
// finished is not in the map.
export function changedParts(before, after) {
  return [...new Set([...before.keys(), ...after.keys()])].filter((id) => before.get(id) !== after.get(id));
}
