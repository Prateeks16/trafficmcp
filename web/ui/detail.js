// The pane that shows everything about the selected request.

import { loadCurl, loadDetail } from './api.js';
import { bodyView } from './body.js';
import { element, formatDuration, formatSize, statusClass, statusText } from './dom.js';

export class Detail {
  constructor(pane, onClose) {
    this.pane = pane;
    this.title = pane.querySelector('#detail-title');
    this.message = pane.querySelector('#copy-message');
    this.panel = pane.querySelector('#panel');
    this.tabs = [...pane.querySelectorAll('[role=tab]')];
    this.copyButton = pane.querySelector('#copy-curl');
    this.tab = 'headers'; // stays the same when another request is selected
    this.id = null;
    this.data = null; // what the server says about it, or null while loading
    this.loading = null; // stops the request that is under way

    for (const tab of this.tabs) {
      tab.addEventListener('click', () => this.openTab(tab.dataset.tab));
      tab.addEventListener('keydown', (event) => this.moveTab(event));
    }
    this.copyButton.addEventListener('click', () => this.copyCurl());
    pane.querySelector('#close-detail').addEventListener('click', () => {
      this.hide();
      onClose();
    });
    this.markTab();
  }

  async show(id) {
    this.stopLeaving();
    // Holding an arrow key down selects many rows. Only the last one counts.
    this.loading?.abort();
    this.loading = new AbortController();
    const { signal } = this.loading;
    this.id = id;
    this.data = null;
    this.say('');
    try {
      const data = await loadDetail(id, signal);
      this.data = data;
      this.copyButton.hidden = Boolean(data.tunnel_reason);
      this.title.replaceChildren(
        element('span', statusClass(data), statusText(data)),
        ` ${data.method} ${data.url}`,
      );
      this.render();
    } catch (error) {
      if (signal.aborted) return;
      this.title.textContent = `Request ${id}`;
      this.panel.replaceChildren(element('p', 'note warning', error.message));
    }
    this.pane.hidden = false;
  }

  // hide sends the pane back the way it came: to the right, or down when it
  // sits below the list. Selecting a row on the way out stops it.
  hide() {
    this.loading?.abort();
    this.id = null;
    this.data = null;
    if (this.pane.hidden || this.leaving) return;
    if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.body.dataset.view !== 'log') {
      this.pane.hidden = true;
      return;
    }
    const away = matchMedia('(max-width: 900px)').matches ? 'translateY(10px)' : 'translateX(10px)';
    this.leaving = this.pane.animate(
      [{}, { opacity: 0, transform: `${away} scale(0.985)`, filter: 'blur(6px)' }],
      { duration: 200, easing: 'cubic-bezier(0.7, 0, 0.8, 0.1)' }, // the arrival's curve, mirrored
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
    this.panel.focus();
  }

  openTab(name) {
    this.tab = name;
    this.markTab();
    this.render();
  }

  // moveTab goes to the next tab with the arrow keys, as usual for tabs.
  moveTab(event) {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!step) return;
    const next = (this.tabs.indexOf(event.target) + step) % this.tabs.length;
    const tab = this.tabs.at(next); // at(-1) is the last one
    this.openTab(tab.dataset.tab);
    tab.focus();
  }

  markTab() {
    for (const tab of this.tabs) {
      const open = tab.dataset.tab === this.tab;
      tab.setAttribute('aria-selected', open);
      tab.tabIndex = open ? 0 : -1; // the Tab key stops only at the open one
    }
  }

  render() {
    if (!this.data) return;
    if (this.data.tunnel_reason) {
      this.panel.replaceChildren(...timingView(this.data));
      this.panel.dataset.part = 'timing';
      return;
    }
    const views = {
      headers: () => headersView(this.data),
      request: () => bodyView(this.id, 'request', this.data.request.body),
      response: () => responseView(this.id, this.data),
      timing: () => timingView(this.data),
    };
    this.panel.replaceChildren(...views[this.tab]());
    this.panel.dataset.part = this.tab; // gives the headings their section numbers
    this.panel.scrollTop = 0;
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

  // say shows a message below the buttons, or hides it if the text is empty.
  say(text) {
    this.message.textContent = text;
    this.message.hidden = text === '';
  }
}

const noAnswer = 'The server never answered.';

function headersView(data) {
  return [
    element('h2', '', 'Request'),
    headerList(data.request.headers),
    element('h2', '', 'Response'),
    data.response ? headerList(data.response.headers) : element('p', 'note', noAnswer),
    element('p', 'note', 'Header fields are sorted by name. The order they were sent in is not known.'),
  ];
}

function headerList(headers) {
  if (headers.length === 0) return element('p', 'note', 'No headers.');
  return pairs(headers.map(({ name, value }) => [name, value]));
}

function responseView(id, data) {
  if (!data.response) return [element('p', 'note', noAnswer)];
  return bodyView(id, 'response', data.response.body);
}

function timingView(data) {
  const lines = [
    ['Started', new Date(data.start).toLocaleString()],
    ['Exact start', data.start],
    ['Duration', formatDuration(data.duration_ms)],
    [data.tunnel_reason ? 'Bytes up' : 'Request body', formatSize(data.request_size)],
    [data.tunnel_reason ? 'Bytes down' : 'Response body', formatSize(data.response_size)],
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
