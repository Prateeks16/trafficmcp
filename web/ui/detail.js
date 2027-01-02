// The pane that shows everything about the selected request: the request on the
// left and its response on the right, both in view at once.

import { loadCode, loadDetail } from './api.js';
import { bodyView } from './body.js';
import { element, formatDuration, formatSize, methodClass, ruleMarks, statusClass, statusPhrase, statusText } from './dom.js';
import { addMessages, follow, messagesView } from './messages.js';
import { conversationView, replyView } from './model.js';

export class Detail {
  // onUpdate gets the new row of an open WebSocket connection when it changes.
  // onMock gets the ID of a request that should become a rule, and onEdit of one
  // that should be sent again.
  constructor(pane, { onClose, onUpdate, onMock, onEdit }) {
    this.pane = pane;
    this.onUpdate = onUpdate;
    this.title = pane.querySelector('#detail-title');
    this.badges = pane.querySelector('#badges');
    this.message = pane.querySelector('#copy-message');
    this.notes = pane.querySelector('#detail-notes');
    this.check = pane.querySelector('#detail-check');
    this.copyAs = pane.querySelector('.copy-as');
    this.copyButton = pane.querySelector('#copy-code');
    this.language = pane.querySelector('#copy-language');
    this.language.value = localStorage.getItem('sentreq.copy') ?? 'curl';
    if (!this.language.value) this.language.value = 'curl';
    this.language.addEventListener('change', () => localStorage.setItem('sentreq.copy', this.language.value));
    this.mockButton = pane.querySelector('#mock-this');
    this.editButton = pane.querySelector('#edit-send');
    this.id = null;
    this.data = null; // what the server says about it, or null while loading
    this.loading = null; // stops the request that is under way

    this.request = new Side(pane.querySelector('#request-side'), 'headers', {
      model: (data) => conversationView(data.model_call),
      body: (data) => bodyView(this.id, 'request', data.request.body),
      headers: (data) => headersView(data.request.headers),
      query: (data) => queryView(data.url),
      original: (data) => originalView(data.replay_of, this.original),
    });
    this.original = null; // the exchange that the request in view repeats
    this.response = new Side(pane.querySelector('#response-side'), 'body', {
      model: (data) => data.response ? replyView(data.model_call) : [noAnswer(data)],
      body: (data) => data.response ? bodyView(this.id, 'response', data.response.body) : [noAnswer(data)],
      messages: (data) => messagesView(data.websocket),
      headers: (data) => data.response ? headersView(data.response.headers) : [noAnswer(data)],
      timing: timingView,
    });

    this.copyButton.addEventListener('click', () => this.copyCode());
    for (const [button, action] of [[this.mockButton, onMock], [this.editButton, onEdit]]) {
      button.addEventListener('click', async () => {
        try {
          await action(this.id);
        } catch (error) {
          this.say(`Not possible: ${error.message}.`);
        }
      });
    }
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
      this.original = data.replay_of ? await this.loadOriginal(data.replay_of, signal) : null;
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
      this.copyAs.hidden = true;
      this.mockButton.hidden = true;
      this.editButton.hidden = true;
      this.notes.hidden = true;
      this.check.hidden = true;
      this.pane.hidden = false;
      this.request.showNote(element('p', 'note warning', error.message));
      this.response.showNote();
    }
    return opened;
  }

  // loadOriginal returns null if the original is gone. A new one replaces it when
  // the memory of sentreq is full.
  async loadOriginal(id, signal) {
    try {
      return await loadDetail(id, signal);
    } catch (error) {
      if (signal.aborted) throw error;
      return null;
    }
  }

  // showWithOriginal opens an exchange that the user has just sent, with the old
  // answer beside the new one.
  async showWithOriginal(id) {
    const opened = await this.show(id);
    if (this.id === id && this.data?.replay_of) this.request.open('original');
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
    this.copyAs.hidden = tunnel;
    this.mockButton.hidden = tunnel || Boolean(data.websocket) || data.method === 'CONNECT';
    this.editButton.hidden = this.mockButton.hidden;
    const notes = notesOf(data);
    this.notes.hidden = notes.length === 0;
    this.notes.replaceChildren(...notes.map((text) => element('li', '', text)));
    this.check.hidden = !data.check;
    this.check.classList.toggle('broken', Boolean(data.check?.error || data.check?.problems.length));
    this.check.replaceChildren(...(data.check ? checkView(data.check) : []));
    this.title.title = `${data.method} ${data.url}`;
    this.title.replaceChildren(
      element('span', `method ${methodClass(data.method)}`, data.method), ` ${data.url}`,
    );
    this.showBadges();
    if (tunnel) {
      this.request.showNote(...timingView(data));
      this.response.showNote(element('p', 'note',
        'sentreq passed this connection on without decrypting it, so there is no request or response to show.'));
      return;
    }
    this.request.show(data, { headers: data.request.headers.length, query: queryOf(data.url).length });
    this.response.show(data, { headers: data.response?.headers.length ?? 0 });
  }

  showBadges() {
    const { data } = this;
    const tunnel = Boolean(data.tunnel_reason);
    const phrase = data.failed || data.unfinished ? '' : statusPhrase(data.status);
    this.badges.replaceChildren(
      tunnel
        ? element('span', 'badge', 'tunnel')
        : element('span', `badge ${statusClass(data)}`, [element('strong', '', statusText(data)), phrase && ` ${phrase}`]),
      data.websocket
        ? badge(data.websocket.open ? 'open' : formatDuration(data.duration_ms), 'How long the connection was open')
        : badge(formatDuration(data.duration_ms), 'Time from the request to the end of the response'),
      ...(data.waited_ms ? [badge(`+ ${formatDuration(data.waited_ms)} waiting`, 'Time at a breakpoint, not counted in the time before it')] : []),
      badge(formatSize(data.response_size), receivedTitle(data)),
      ...(data.process && !data.sent && !data.replay ? [badge(data.process, processTitle(data))] : []),
      ...ruleMarks(data),
    );
  }

  // hide sends the pane down, back the way it came. Selecting a row on the way
  // out stops it. With atOnce, something else takes the place now.
  hide(atOnce = false) {
    this.loading?.abort();
    this.id = null;
    this.data = null;
    if (atOnce) {
      this.stopLeaving();
      this.pane.hidden = true;
      return;
    }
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

  async copyCode() {
    const { id, data } = this;
    if (!data) return;
    try {
      await navigator.clipboard.writeText(await loadCode(id, this.language.value));
      this.copyButton.textContent = 'Copied';
      setTimeout(() => { this.copyButton.textContent = 'Copy'; }, 1500);
      const { body } = data.request;
      if (id === this.id && body.captured < body.size) {
        this.say('The copy sends only the part of the body that was captured.');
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
export class Side {
  constructor(root, tab, views) {
    this.panel = root.querySelector('[role=tabpanel]');
    this.list = root.querySelector('[role=tablist]');
    this.tabs = [...root.querySelectorAll('[role=tab]')];
    this.tab = tab;
    this.tabBefore = tab; // the one to go back to from Model
    this.wantsModel = true;
    this.views = views;
    this.data = null;
    for (const each of this.tabs) {
      each.addEventListener('click', () => this.pick(each.dataset.tab));
      each.addEventListener('keydown', (event) => this.move(event));
    }
    this.markTab();
  }

  // show fills the panel. counts are the numbers to write next to tab names.
  show(data, counts) {
    this.data = data;
    this.list.hidden = false;
    this.useModel(Boolean(data.model_call));
    this.useMessages(Boolean(data.websocket));
    this.useOriginal(data.replay_of);
    for (const each of this.tabs) {
      const count = each.querySelector('.tab-count');
      if (count) count.textContent = counts[each.dataset.tab] || '';
    }
    this.countMessages();
    this.render();
  }

  // useModel shows the first tab for a call to a language model, and opens it,
  // unless the user has picked another tab on such a call.
  useModel(yes) {
    this.tabs.find((each) => each.dataset.tab === 'model').hidden = !yes;
    if (yes && this.wantsModel && this.tab !== 'model') {
      this.tabBefore = this.tab;
      this.tab = 'model';
    }
    if (!yes && this.tab === 'model') this.tab = this.tabBefore;
    this.markTab();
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

  // useOriginal shows the tab with the old answer, if there is an old one.
  useOriginal(id) {
    const original = this.tabs.find((each) => each.dataset.tab === 'original');
    if (!original) return;
    original.hidden = !id;
    original.textContent = `Answer of #${id}`;
    if (!id && this.tab === 'original') {
      this.tab = 'headers';
      this.markTab();
    }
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

  // pick opens a tab because the user wants it.
  pick(tab) {
    if (this.data?.model_call) this.wantsModel = tab === 'model';
    if (tab !== 'model') this.tabBefore = tab;
    this.open(tab);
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
    this.pick(tab.dataset.tab);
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

// notesOf says what is not plain about a request: the rules that took part, and
// that an agent sent it. Without that, a made-up answer would mislead everybody.
export function notesOf(data) {
  const notes = [];
  if (data.comment) notes.push(`Comment in the imported file: ${data.comment}`);
  if (data.sent) {
    notes.push(data.replay_of ? `You sent this request from here, starting from #${data.replay_of}.` : 'You sent this request from here.');
  }
  if (data.replay) {
    notes.push(data.replay_of ? `An agent sent request #${data.replay_of} again.` : 'An agent sent this request again.');
  }
  for (const { name, note } of data.rules ?? []) {
    notes.push(`Rule "${name}" took part${note ? `, but: ${note}` : ''}.`);
  }
  if (data.slowed) {
    const { network, added_ms: added } = data.slowed;
    notes.push(`It went over a simulated network: ${network}. ${added > 0 ? `That took about ${formatDuration(added)} of its time.` : ''}`.trim());
  }
  if (data.edited) {
    notes.push(`You edited the ${data.edited === 'both' ? 'request and the response' : data.edited} at a breakpoint. You see what was sent.`);
  }
  if (data.rule === 'manual') {
    notes.push('You wrote this answer at a breakpoint. The server never saw the request.');
  } else if (data.rule && data.rule !== 'changed') {
    notes.push('A rule made this answer. The server never saw the request.');
  }
  if (data.asked_url) {
    notes.push(`The client asked for ${data.asked_url}. ${/request|both/.test(data.edited) ? 'The address was changed on the way.' : 'A rule sent it to another server.'}`);
  }
  return notes;
}

// checkView lists what in the exchange breaks the OpenAPI description.
export function checkView(check) {
  if (check.error) return [element('p', '', `The API description cannot be read: ${check.error}`)];
  const { problems, more = 0, notes = [] } = check;
  const count = problems.length + more;
  const about = check.operation ? `${check.file}, ${check.operation}` : check.file;
  const heading = count === 0 ? 'Fits the API description' : `Breaks the API description in ${count === 1 ? '1 place' : `${count} places`}`;
  return [
    element('p', '', [element('strong', '', heading), ` (${about})`]),
    ...(count ? [element('ul', '', [
      ...problems.map(({ half, where, text }) => element('li', '', [
        half === 'request' ? 'Request ' : 'Response ', element('code', '', where), ` ${text}`,
      ])),
      ...(more ? [element('li', '', `and ${more} more`)] : []),
    ])] : []),
    ...notes.map((text) => element('p', 'hint', text)),
  ];
}

// originalView shows the answer to the request that this one repeats, to compare.
function originalView(id, original) {
  if (!original) return [element('p', 'note', `Request #${id} is no longer in memory.`)];
  const line = element('p', 'badges', [
    element('span', `badge ${statusClass(original)}`, statusText(original)),
    badge(formatDuration(original.duration_ms), 'Time from the request to the end of the response'),
    badge(formatSize(original.response_size), receivedTitle(original)),
  ]);
  const { response } = original;
  if (!response) return [line, noAnswer(original)];
  return [
    line,
    ...bodyView(id, 'response', response.body),
    element('h3', 'panel-title', 'Headers'),
    ...headersView(response.headers),
  ];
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

function processTitle({ process, pid }) {
  if (process === 'phone') return 'An Android phone sent this request';
  return `The program that sent this request${pid ? `, PID ${pid}` : ''}`;
}

function noAnswer(data) {
  if (data.unfinished) return element('p', 'note', 'There is no answer yet.');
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
    ...(data.waited_ms ? [['Waited', `${formatDuration(data.waited_ms)} at a breakpoint, not counted above`]] : []),
    [up, formatSize(data.request_size)],
    [down, formatSize(data.response_size)],
    ['Sent by', data.process ? data.process + (data.pid ? ` (PID ${data.pid})` : '') : 'not known'],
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
