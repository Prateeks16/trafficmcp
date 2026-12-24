// The comparison of two requests, in the place of the details: what differs side by
// side. A sign in front marks a difference, so that nobody needs to see the grey.

import { loadComparison } from './api.js';
import { partsOf, valueOf, verdictOf } from './compare-view.js';
import { element, methodClass, statusClass, statusText } from './dom.js';

export class Compare {
  // onClose runs when the user puts the comparison away.
  constructor(pane, { onClose }) {
    this.pane = pane;
    this.title = pane.querySelector('#compare-title');
    this.content = pane.querySelector('#compare-content');
    this.toggle = pane.querySelector('#compare-same');
    this.onClose = onClose;
    this.result = null;
    this.toggle.addEventListener('click', () => {
      this.toggle.setAttribute('aria-pressed', String(!this.showsSame()));
      this.render();
    });
    pane.querySelector('#close-compare').addEventListener('click', () => this.close());
  }

  // show throws if one of the two is no longer in memory. It returns false if the
  // user has gone on to something else meanwhile.
  async show(a, b) {
    const wanted = [a, b];
    this.wanted = wanted;
    const result = await loadComparison(a, b);
    if (this.wanted !== wanted) return false;
    this.result = result;
    this.pane.hidden = false;
    this.render();
    this.content.scrollTop = 0;
    this.content.focus();
    return true;
  }

  isOpen() {
    return !this.pane.hidden;
  }

  hide() {
    this.pane.hidden = true;
    this.result = null;
    this.wanted = null;
  }

  close() {
    this.hide();
    this.onClose();
  }

  showsSame() {
    return this.toggle.getAttribute('aria-pressed') === 'true';
  }

  render() {
    const { a, b } = this.result;
    this.title.textContent = `#${a.id} and #${b.id}: ${verdictOf(this.result)}`;
    const head = element('div', 'compare-row compare-head', [
      element('span', ''), requestLine(a), requestLine(b),
    ]);
    const parts = partsOf(this.result, this.showsSame()).flatMap((part) => partView(part, a.id, b.id));
    this.content.replaceChildren(head, ...parts);
  }
}

function requestLine(row) {
  const line = element('p', '', [
    element('strong', '', `#${row.id} `), element('span', statusClass(row), `${statusText(row)} `),
    element('span', `method ${methodClass(row.method)}`, `${row.method} `), row.host + row.path,
  ]);
  line.title = row.host + row.path;
  return line;
}

function partView({ title, rows, lines, notes }, a, b) {
  return [
    element('h3', 'compare-title', title),
    ...rows.map(rowView),
    ...(lines.length > 0 ? [element('p', 'note compare-note', `− is only in #${a}, + is only in #${b}.`), linesView(lines)] : []),
    ...notes.map((note) => element('p', 'note compare-note', note)),
  ];
}

function rowView(row) {
  const name = element('div', 'compare-name', [
    element('span', 'compare-sign', row.same ? '=' : '≠'), element('span', '', row.name),
  ]);
  name.firstChild.setAttribute('role', 'img');
  name.firstChild.setAttribute('aria-label', row.same ? 'The same:' : 'Differs:');
  const values = ['a', 'b'].map((side) => {
    const { text, missing } = valueOf(row, side);
    return element('div', missing ? 'compare-value missing' : 'compare-value', text);
  });
  return element('div', row.same ? 'compare-row' : 'compare-row differs', [name, ...values]);
}

function linesView(lines) {
  const signs = { a: '−', b: '+', '=': ' ', '...': '⋯' };
  return element('div', 'compare-lines', lines.map(({ kind, a, b, text }) => {
    const line = element('div', kind === 'a' || kind === 'b' ? 'compare-line differs' : 'compare-line', [
      element('span', 'compare-number', String(a || b || '')), element('span', 'compare-sign', signs[kind]), element('span', '', text),
    ]);
    return line;
  }));
}
