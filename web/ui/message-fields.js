// The fields for one request or response: the composer has them, and so has an
// exchange that waits at a breakpoint.

import { element, formatSize } from './dom.js';
import { keptText, messageOf, messageValues } from './message-form.js';
import { setText, textOf } from './text-input.js';

export class MessageFields {
  // box gets the fields. onSubmit is for Ctrl+Enter, and for Enter in the short ones.
  constructor(box, onSubmit) {
    box.append(document.getElementById('message-fields').content.cloneNode(true));
    this.box = box;
    this.problem = box.querySelector('[data-problem]');
    this.keptNote = box.querySelector('[data-kept]');
    this.kept = null; // why the original body stays, or null if there is a text
    box.addEventListener('keydown', (event) => {
      if (event.key !== 'Enter' || event.isComposing) return;
      if (event.target.matches('textarea') && !(event.ctrlKey || event.metaKey)) return;
      if (!event.target.matches('input, textarea')) return;
      event.preventDefault();
      event.stopPropagation();
      onSubmit();
    });
    box.querySelector('[data-replace]').addEventListener('click', () => {
      this.kept = null;
      this.showParts();
      this.input('body').focus();
    });
  }

  // fill shows a draft. kind is "request" or "response".
  fill(kind, draft) {
    this.restore({ kind, values: messageValues(draft), kept: draft.kept ?? null });
    this.opened = this.snapshot();
    this.box.scrollTop = 0;
  }

  // state is all that restore needs to show the same again.
  state() {
    return { kind: this.kind, values: this.values(), kept: this.kept, opened: this.opened, changed: this.isChanged() };
  }

  restore({ kind, values, kept, opened }) {
    Object.assign(this, { kind, kept, opened });
    for (const [name, value] of Object.entries(values)) setText(this.input(name), value);
    this.showProblem('');
    this.showParts();
  }

  values() {
    return Object.fromEntries([...this.box.querySelectorAll('[name]')].map((input) => [input.name, textOf(input)]));
  }

  snapshot() {
    return JSON.stringify([this.values(), this.kept]);
  }

  isChanged() {
    return this.snapshot() !== this.opened;
  }

  // message returns what the server wants, or throws a FieldError.
  message() {
    return messageOf(this.kind, this.values(), this.kept !== null);
  }

  // lock is for the time in which the request is under way.
  lock(locked) {
    for (const input of this.box.querySelectorAll('[name]')) input.readOnly = locked;
    this.box.querySelector('[data-replace]').disabled = locked;
  }

  showParts() {
    for (const part of this.box.querySelectorAll('[data-for]')) part.hidden = part.dataset.for !== this.kind;
    const body = this.input('body');
    body.hidden = this.kept !== null;
    this.keptNote.hidden = this.kept === null;
    if (this.kept) {
      this.keptNote.firstElementChild.textContent = keptText(this.kept, formatSize);
      this.box.querySelector('[data-replace]').hidden = Boolean(this.kept.streams);
    }
  }

  focus() {
    this.input(this.kind === 'request' ? 'url' : 'status').focus();
  }

  input(name) {
    return this.box.querySelector(`[name="${name}"]`);
  }

  // showProblem writes what is wrong below its field, or above all of them.
  showProblem(text, field) {
    this.problem.hidden = true;
    this.box.querySelector('[data-field-problem]')?.remove();
    for (const old of this.box.querySelectorAll('[aria-invalid]')) {
      old.removeAttribute('aria-invalid');
      old.removeAttribute('aria-describedby');
    }
    if (!text) return;
    if (field && text.startsWith(`${field}: `)) text = text.slice(field.length + 2);
    const input = field && this.input(field);
    if (!input || input.closest('[hidden]')) {
      this.problem.textContent = text;
      this.problem.hidden = false;
      this.problem.scrollIntoView({ block: 'nearest' });
      return;
    }
    const message = element('p', 'field-problem', text);
    message.id = `${this.box.id}-problem`;
    message.dataset.fieldProblem = '';
    message.setAttribute('role', 'alert');
    input.closest('.field').append(message);
    input.setAttribute('aria-invalid', 'true');
    input.setAttribute('aria-describedby', message.id);
    input.focus();
    message.scrollIntoView({ block: 'nearest' });
  }
}
