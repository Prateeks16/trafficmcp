// The form for one rule, beside the list in the Rules view.

import { createRule, saveRule } from './api.js';
import { element, formatSize } from './dom.js';
import { ruleOf, valuesOf } from './rule-form.js';
import { setText, textOf } from './text-input.js';
import { showToast } from './toast.js';

const replacements = ['actions.replace_in_request', 'actions.replace_in_response'];

export class RuleEditor {
  // isOn(id) tells whether a rule is on right now, or returns undefined if there
  // is no such rule. onSaved gets the new rule, and onOpen and onClose hear that
  // the form has come or gone.
  constructor(pane, { isOn, onSaved, onOpen, onClose }) {
    this.pane = pane;
    this.isOn = isOn;
    this.onSaved = onSaved;
    this.onOpen = onOpen;
    this.onClose = onClose;
    this.form = pane.querySelector('form');
    this.title = pane.querySelector('#rule-title');
    this.note = pane.querySelector('#rule-note');
    this.problem = pane.querySelector('#rule-problem');
    this.binaryNote = pane.querySelector('#rule-binary');
    this.saveButton = pane.querySelector('#save-rule');
    this.id = null; // of the rule in the form, or null for a new one
    this.binary = null; // a body that is not text, in base64
    this.opened = ''; // the values at the start, to see later if there are changes

    this.form.addEventListener('submit', (event) => {
      event.preventDefault();
      this.save();
    });
    this.form.addEventListener('keydown', (event) => {
      // Enter in a text area is a new line, so saving from there needs another key.
      if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) this.form.requestSubmit(this.saveButton);
    });
    this.form.elements.kind.addEventListener('change', () => this.showParts());
    this.form.elements.path_kind.addEventListener('change', () => this.showParts());
    pane.querySelector('#cancel-rule').addEventListener('click', () => this.close());
    pane.querySelector('#replace-binary').addEventListener('click', () => {
      this.binary = null;
      this.showParts();
      this.input('actions.mock.body').focus();
    });
    for (const field of replacements) {
      this.fieldBox(field).querySelector('[data-add]').addEventListener('click', () => {
        this.addReplacement(field).querySelector('textarea').focus();
      });
    }
  }

  isOpen() {
    return !this.pane.hidden;
  }

  // open fills the form. A rule without an ID is a new one. If another rule is
  // in the form with changes that are not saved, they can be brought back.
  open(rule) {
    const dropped = this.unsaved();
    this.fill(rule.id ?? null, rule, valuesOf(rule));
    this.opened = this.snapshot();
    this.pane.hidden = false;
    this.onOpen();
    this.form.querySelector('.rule-fields').scrollTop = 0;
    this.input('name').focus();
    if (dropped) this.offerBack(dropped);
  }

  close() {
    const dropped = this.unsaved();
    this.pane.hidden = true;
    this.onClose(this.id);
    if (dropped) this.offerBack(dropped);
  }

  fill(id, rule, values) {
    this.id = id;
    this.rule = rule;
    this.binary = rule.actions?.mock?.body_base64 ?? null;
    this.title.textContent = id ? 'Edit rule' : 'New rule';
    this.note.hidden = !(id && rule.by === 'agent');
    this.showProblem('');
    for (const [name, value] of Object.entries(values)) {
      if (replacements.includes(name)) {
        this.fieldBox(name).querySelector('.replacements').replaceChildren();
        for (const each of value) this.addReplacement(name, each);
      } else {
        setText(this.input(name), value);
      }
    }
    this.showParts();
  }

  // values reads the form, in the shape that valuesOf makes.
  values() {
    const values = {};
    for (const input of this.form.elements) {
      if (input.name) values[input.name] = textOf(input);
    }
    for (const field of replacements) {
      values[field] = [...this.fieldBox(field).querySelectorAll('.replacement')].map((row) => {
        const [old, next] = row.querySelectorAll('textarea');
        return { old: textOf(old), new: textOf(next) };
      });
    }
    return values;
  }

  snapshot() {
    return JSON.stringify([this.values(), this.binary]);
  }

  // unsaved returns what is needed to bring the form back, or null if the user
  // has not changed anything.
  unsaved() {
    if (!this.isOpen() || this.snapshot() === this.opened) return null;
    const { id, rule, binary, opened } = this;
    return { id, rule, binary, opened, values: this.values() };
  }

  offerBack({ id, rule, binary, opened, values }) {
    showToast(`Your changes of ${id ? `"${rule.name}"` : 'the new rule'} are not saved.`, {
      onUndo: () => {
        const other = this.unsaved(); // changes of another rule, made since then
        this.fill(id, rule, values);
        this.binary = binary;
        this.opened = opened;
        this.showParts();
        this.pane.hidden = false;
        this.onOpen();
        this.saveButton.focus();
        if (other) this.offerBack(other);
      },
    });
  }

  // showParts shows the fields that belong to the kind of the rule.
  showParts() {
    const kind = this.input('kind').value;
    if (kind === 'pause' && this.input('actions.pause.at').value === '') this.input('actions.pause.at').value = 'request';
    for (const part of this.form.querySelectorAll('[data-kinds]')) {
      part.hidden = !part.dataset.kinds.split(' ').includes(kind);
    }
    const regex = this.input('path_kind').value === 'regex';
    this.input('match.path').placeholder = regex ? '^/users/[0-9]+$' : 'any, or /users/*';
    this.binaryNote.hidden = this.binary === null;
    this.input('actions.mock.body').hidden = this.binary !== null;
    if (this.binary !== null) {
      this.binaryNote.firstElementChild.textContent =
        `A binary body of ${formatSize(atob(this.binary).length)}, which stays as it is.`;
    }
  }

  async save() {
    this.showProblem('');
    this.saveButton.disabled = true;
    const wasNew = this.id === null;
    try {
      const rule = ruleOf(this.values(), {
        // The switch in the list may have moved since the form was opened.
        off: wasNew ? Boolean(this.rule.off) : this.isOn(this.id) === false,
        binary: this.binary,
      });
      const saved = wasNew ? await createRule(rule) : await saveRule(this.id, rule);
      this.pane.hidden = true;
      this.onSaved(saved);
    } catch (error) {
      if (error.status === 404 && !wasNew) {
        this.id = null;
        this.showProblem('This rule was deleted in the meantime. Save again to add it as a new one.');
      } else {
        this.showProblem(error.message, error.field);
      }
    } finally {
      this.saveButton.disabled = false;
    }
  }

  // showProblem writes what is wrong below the field that it is about. If that is
  // not known, or not in view, it goes to the top of the form.
  showProblem(text, field) {
    this.problem.hidden = true;
    this.form.querySelector('#field-problem')?.remove();
    for (const old of this.form.querySelectorAll('[aria-invalid]')) {
      old.removeAttribute('aria-invalid');
      old.removeAttribute('aria-describedby');
    }
    if (!text) return;
    // The server starts with the name of the field. Next to it, that is too much.
    if (field && text.startsWith(`${field}: `)) text = text.slice(field.length + 2);

    // The path has one input for path and path_regex.
    const box = field && this.fieldBox(field.replace('path_regex', 'path').replace('body_base64', 'body'));
    if (!box || box.closest('[hidden]')) {
      this.problem.textContent = field ? `${field}: ${text}` : text;
      this.problem.hidden = false;
      this.problem.scrollIntoView({ block: 'nearest' });
      return;
    }
    const message = element('p', 'field-problem', text);
    message.id = 'field-problem';
    message.setAttribute('role', 'alert');
    box.append(message);
    const input = box.querySelector('input, textarea, button');
    input.setAttribute('aria-invalid', 'true');
    input.setAttribute('aria-describedby', message.id);
    input.focus();
    message.scrollIntoView({ block: 'nearest' });
  }

  addReplacement(field, { old = '', new: next = '' } = {}) {
    const row = element('div', 'replacement', [
      replacementText('Old text', old),
      replacementText('New text', next),
    ]);
    const remove = element('button', 'link', 'Remove');
    remove.type = 'button';
    remove.addEventListener('click', () => {
      row.remove();
      this.fieldBox(field).querySelector('[data-add]').focus();
    });
    row.append(remove);
    this.fieldBox(field).querySelector('.replacements').append(row);
    return row;
  }

  input(name) {
    return this.form.elements.namedItem(name);
  }

  fieldBox(field) {
    return this.form.querySelector(`[data-field="${CSS.escape(field)}"]`);
  }
}

function replacementText(label, text) {
  const area = element('textarea', 'code');
  area.rows = 1;
  area.spellcheck = false;
  setText(area, text);
  return element('label', '', [label, area]);
}
