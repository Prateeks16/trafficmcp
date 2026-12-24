// The pane that shows everything about the selected request: the request on the
// left and its response on the right, both in view at once.

import { loadCurl, loadDetail } from './api.js';
import { bodyView } from './body.js';
import { element, formatDuration, formatSize, methodClass, statusClass, statusPhrase, statusText } from './dom.js';
import { addMessages, follow, messagesView } from './messages.js';

export class Detail {
  // onUpdate gets the new row of an open WebSocket connection when it changes.
  constructor(pane, onClose, onUpdate) {
    this.pane = pane;
    this.onUpdate = onUpdate;
    this.title = pane.querySelector('#detail-title');
    this.badges = pane.querySelector('#badges');
    this.message = pane.querySelector('#copy-message');
    this.copyButton = pane.querySelector('#copy-curl');
    this.id = null;
    this.data = null; // what the server says about it, or null while loading
    this.loading = null; // stops the request that is under way

    this.request = new Side(pane.querySelector('#request-side'), 'headers', {
      body: (data) => bodyView(this.id, 'request', data.request.body),
      headers: (data) => headersView(data.request.headers),
      query: (data) => queryView(data.url),
    });
    this.response = new Side(pane.querySelector('#response-side'), 'body', {
      body: (data) => data.response ? bodyView(this.id, 'response', data.response.body) : [noAnswer()],
      messages: (data) => messagesView(data.websocket),
      headers: (data) => data.response ? headersView(data.response.headers) : [noAnswer()],
      timing: timingView,
    });

    this.copyButton.addEventListener('click', () => this.copyCurl());
    pane.querySelector('#close-detail').addEventListener('click', () => {
      this.hide();
      onClose();
    });
  }

  // show returns true if the pane was closed before and is open now.
  async show(id) {
    this.stopLeaving();
    // Holding an arrow key down selects many rows. Only the last one counts.
    this.loading?.abort();
    this.loading = new AbortController();
    const { signal } = this.loading;
    this.id = id;
    this.data = null;
    this.say('');
    const opened = this.pane.hidden;
    try {
      const data = await loadDetail(id, signal);
      this.data = data;
      this.pane.hidden = false; // only what is in view can scroll to its end
      this.render();
      if (data.websocket) {
        this.onUpdate(data); // it can have closed since the row was made
        this.follow(data, signal); // goes on by itself
      }
    } catch (error) {
      if (signal.aborted) return false;
      this.title.textContent = `Request ${id}`;
      this.title.title = '';
      this.badges.replaceChildren();
      this.copyButton.hidden = true;
      this.pane.hidden = false;
      this.request.showNote(element('p', 'note warning', error.message));
      this.response.showNote();
    }
    return opened;
  }

  // follow keeps an open WebSocket connection up to date.
  async follow(data, signal) {
    const { websocket } = data;
    await follow(data.id, websocket, signal, (added) => {
      data.request_size = websocket.sent_bytes;
      data.response_size = websocket.received_bytes;
      data.duration_ms = Date.now() - data.start_ms;
      this.showBadges();
      this.response.addMessages(added);
      this.onUpdate(data);
    });
  }

  render() {
    const { data } = this;
    const tunnel = Boolean(data.tunnel_reason);
    this.copyButton.hidden = tunnel;
    this.title.title = `${data.method} ${data.url}`;
    this.title.replaceChildren(
      element('span', `method ${methodClass(data.method)}`, data.method), ` ${data.url}`,
    );
    this.showBadges();
    if (tunnel) {
      this.request.showNote(...timingView(data));
      this.response.showNote(element('p', 'note',
        'trafficmcp passed this connection on without decrypting it, so there is no request or response to show.'));
      return;
    }
    this.request.show(data, { headers: data.request.headers.length, query: queryOf(data.url).length });
    this.response.show(data, { headers: data.response?.headers.length ?? 0 });
  }

  showBadges() {
    const { data } = this;
    const tunnel = Boolean(data.tunnel_reason);
    const phrase = data.failed ? '' : statusPhrase(data.status);
    this.badges.replaceChildren(
      tunnel
        ? element('span', 'badge', 'tunnel')
        : element('span', `badge ${statusClass(data)}`, [element('strong', '', statusText(data)), phrase && ` ${phrase}`]),
      data.websocket
        ? badge(data.websocket.open ? 'open' : formatDuration(data.duration_ms), 'How long the connection was open')
        : badge(formatDuration(data.duration_ms), 'Time from the request to the end of the response'),
      badge(formatSize(data.response_size), receivedTitle(data)),
    );
  }

  // hide sends the pane down, back the way it came. Selecting a row on the way
  // out stops it.
  hide() {
    this.loading?.abort();
    this.id = null;
    this.data = null;
    if (this.pane.hidden || this.leaving) return;
    if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.body.dataset.view !== 'log') {
      this.pane.hidden = true;
      return;
    }
    this.leaving = this.pane.animate(
      [{}, { opacity: 0, transform: 'translateY(12px)' }],
      { duration: 140, easing: 'cubic-bezier(0.7, 0, 0.8, 0.1)' }, // the arrival's curve, mirrored
    );
    this.leaving.onfinish = () => {
      this.leaving = null;
      this.pane.hidden = true;
    };
  }

  stopLeaving() {
    this.leaving?.cancel();
    this.leaving = null;
  }

  isOpen() {
    return !this.pane.hidden && !this.leaving;
  }

  focus() {
    this.response.panel.focus();
  }

  async copyCurl() {
    const { id, data } = this;
    if (!data) return;
    try {
      await navigator.clipboard.writeText(await loadCurl(id));
      this.copyButton.textContent = 'Copied';
      setTimeout(() => { this.copyButton.textContent = 'Copy as curl'; }, 1500);
      const { body } = data.request;
      if (id === this.id && body.captured < body.size) {
        this.say('The command sends only the part of the body that was captured.');
      }
    } catch (error) {
      if (id === this.id) this.say(`Not copied: ${error.message}`);
    }
  }

  // say shows a message below the address, or hides it if the text is empty.
  say(text) {
    this.message.textContent = text;
    this.message.hidden = text === '';
  }
}

// Side is one half of the pane, with its own tabs. The open tab stays the same
// when another request is selected.
class Side {
  constructor(root, tab, views) {
    this.panel = root.querySelector('[role=tabpanel]');
    this.list = root.querySelector('[role=tablist]');
    this.tabs = [...root.querySelectorAll('[role=tab]')];
    this.tab = tab;
    this.views = views;
    this.data = null;
    for (const each of this.tabs) {
      each.addEventListener('click', () => this.open(each.dataset.tab));
      each.addEventListener('keydown', (event) => this.move(event));
    }
    this.markTab();
  }

  // show fills the panel. counts are the numbers to write next to tab names.
  show(data, counts) {
    this.data = data;
    this.list.hidden = false;
    this.useMessages(Boolean(data.websocket));
    for (const each of this.tabs) {
      const count = each.querySelector('.tab-count');
      if (count) count.textContent = counts[each.dataset.tab] || '';
    }
    this.countMessages();
    this.render();
  }

  // useMessages swaps two tabs: a WebSocket connection has messages where other
  // responses have a body. The request side has no tab for messages.
  useMessages(yes) {
    const messages = this.tabs.find((each) => each.dataset.tab === 'messages');
    if (!messages) return;
    messages.hidden = !yes;
    this.tabs.find((each) => each.dataset.tab === 'body').hidden = yes;
    if (yes && this.tab === 'body') this.tab = 'messages';
    if (!yes && this.tab === 'messages') this.tab = 'body';
    this.markTab();
  }

  countMessages() {
    const socket = this.data.websocket;
    const count = this.list.querySelector('[data-tab=messages] .tab-count');
    if (count) count.textContent = socket ? (socket.sent + socket.received).toLocaleString('en') : '';
  }

  // addMessages shows new messages, and stays at the end if it was there.
  addMessages(added) {
    this.countMessages();
    if (this.tab !== 'messages') return;
    const { panel } = this;
    const atEnd = panel.scrollHeight - panel.scrollTop - panel.clientHeight < 20;
    addMessages(panel, this.data.websocket, added);
    if (atEnd) panel.scrollTop = panel.scrollHeight;
  }

  // showNote fills the panel with something else, without tabs.
  showNote(...content) {
    this.data = null;
    this.list.hidden = true;
    this.panel.replaceChildren(...content);
  }

  open(tab) {
    this.tab = tab;
    this.markTab();
    this.render();
  }

  // move goes to the next tab with the arrow keys, as usual for tabs.
  move(event) {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!step) return;
    const tabs = this.tabs.filter((each) => !each.hidden);
    const next = (tabs.indexOf(event.currentTarget) + step) % tabs.length;
    const tab = tabs.at(next); // at(-1) is the last one
    this.open(tab.dataset.tab);
    tab.focus();
  }

  markTab() {
    for (const each of this.tabs) {
      const open = each.dataset.tab === this.tab;
      each.setAttribute('aria-selected', open);
      each.tabIndex = open ? 0 : -1; // the Tab key stops only at the open one
    }
  }

  render() {
    if (!this.data) return;
    this.panel.replaceChildren(...this.views[this.tab](this.data));
    // The newest message is at the end.
    this.panel.scrollTop = this.tab === 'messages' ? this.panel.scrollHeight : 0;
  }
}

function badge(text, title) {
  const made = element('span', 'badge', text);
  made.title = title;
  return made;
}

function receivedTitle(data) {
  if (data.tunnel_reason) return 'Bytes from the server';
  return data.websocket ? 'Size of all messages received' : 'Size of the response body';
}

function noAnswer() {
  return element('p', 'note', 'The server never answered.');
}

function headersView(headers) {
  if (headers.length === 0) return [element('p', 'note', 'No headers.')];
  return [
    pairs(headers.map(({ name, value }) => [name, value])),
    element('p', 'note', 'Sorted by name. The order they were sent in is not known.'),
  ];
}

function queryView(address) {
  const query = queryOf(address);
  return [query.length > 0 ? pairs(query) : element('p', 'note', 'The address has no query.')];
}

// queryOf returns the names and values after the "?", decoded.
function queryOf(address) {
  const start = address.indexOf('?');
  return start < 0 ? [] : [...new URLSearchParams(address.slice(start).replace(/#.*$/, ''))];
}

function timingView(data) {
  let [up, down] = ['Request body', 'Response body'];
  if (data.tunnel_reason) [up, down] = ['Bytes up', 'Bytes down'];
  if (data.websocket) [up, down] = ['Messages sent', 'Messages received'];
  const lines = [
    ['Started', new Date(data.start).toLocaleString()],
    ['Exact start', data.start],
    ['Duration', data.websocket?.open ? 'still open' : formatDuration(data.duration_ms)],
    [up, formatSize(data.request_size)],
    [down, formatSize(data.response_size)],
    ['Protocol', data.proto || 'unknown'],
    ['Connection', connection(data)],
  ];
  if (data.error) lines.push(['Error', data.error]);
  return [pairs(lines)];
}

function connection(data) {
  if (data.tunnel_reason) return `HTTPS tunnel (${data.tunnel_reason})`;
  if (data.imported) return 'Imported from HAR';
  if (data.decrypted) return 'HTTPS, decrypted by the proxy';
  if (data.method === 'CONNECT') return 'HTTPS, but the server could not be reached';
  return 'plain HTTP, not encrypted';
}

// pairs shows names and values in two columns.
function pairs(lines) {
  return element('dl', 'pairs', lines.flatMap(([name, value]) => [
    element('dt', '', name),
    element('dd', '', value),
  ]));
}
