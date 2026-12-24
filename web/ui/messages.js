// Shows the messages of a WebSocket connection, and gets new ones while it is
// open.

import { loadMessages } from './api.js';
import { element, formatSize } from './dom.js';

const pollEvery = 1000; // milliseconds

// follow asks for new messages until the connection is closed or signal stops
// it. It adds them to socket, the "websocket" part of a session, and calls
// onChange with the new ones after each answer that changed something.
export async function follow(id, socket, signal, onChange) {
  while (socket.open) {
    await new Promise((resolve) => { setTimeout(resolve, pollEvery); });
    if (signal.aborted) return;
    let news;
    try {
      news = await loadMessages(id, socket.sent + socket.received, signal);
    } catch (error) {
      if (signal.aborted) return;
      if (error.status) return; // the session was dropped to make room
      continue; // no connection now, so try again
    }
    const { messages: added, ...rest } = news;
    if (added.length === 0 && rest.open) continue;
    // The server keeps only the newest messages, and so do we.
    const kept = socket.messages.filter((message) => message.number >= rest.first);
    Object.assign(socket, rest, { messages: [...kept, ...added] });
    onChange(added);
  }
}

// messagesView returns the elements for all messages so far.
export function messagesView(socket) {
  const list = element('ol', 'messages', socket.messages.map(messageElement));
  return [summaryLine(socket), list];
}

const clock = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit', minute: '2-digit', second: '2-digit', fractionalSecondDigits: 3,
});

// addMessages changes what messagesView has made. Making everything anew would
// undo what the reader has selected in the older messages.
export function addMessages(panel, socket, added) {
  const list = panel.querySelector('.messages');
  panel.querySelector('.messages-summary').replaceWith(summaryLine(socket));
  list.append(...added.map(messageElement));
  while (list.children.length > socket.messages.length) list.firstElementChild.remove();
}

function summaryLine(socket) {
  const parts = [
    `${socket.sent.toLocaleString('en')} sent (${formatSize(socket.sent_bytes)})`,
    `${socket.received.toLocaleString('en')} received (${formatSize(socket.received_bytes)})`,
    state(socket),
  ];
  if (socket.first > 1) {
    parts.push(`the first ${(socket.first - 1).toLocaleString('en')} messages were dropped`);
  }
  return element('p', 'note messages-summary', parts.join(', '));
}

function state(socket) {
  if (socket.open) return 'open';
  if (!socket.close_code) return 'closed';
  // These two codes are never sent; they stand for a missing one.
  if (socket.close_code === 1005) return 'closed without a code';
  if (socket.close_code === 1006) return 'broke off without a close message';
  const reason = socket.close_reason ? `: ${socket.close_reason}` : '';
  return `closed with code ${socket.close_code}${reason}`;
}

function messageElement(message) {
  const time = element('span', '', clock.format(new Date(message.time)));
  time.title = message.time;
  const size = message.captured < message.size
    ? `first ${formatSize(message.captured)} of ${formatSize(message.size)}`
    : formatSize(message.size);
  const head = element('p', 'message-head', [
    element('span', '', `#${message.number}`),
    element('strong', '', message.from_client ? 'Sent' : 'Received'),
    time,
    element('span', '', `${message.binary ? 'binary' : 'text'}, ${size}`),
  ]);
  return element('li', '', message.is_text ? [head, element('pre', 'text', message.text)] : [head]);
}
