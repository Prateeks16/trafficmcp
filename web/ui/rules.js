// The Rules view: the list of the rules that change traffic, from top to bottom
// as they apply, and the form for one of them beside it.

import {
  createRule, deleteRule, exportRules, importRules, loadRule, loadRules, moveRule, switchRule,
} from './api.js';
import { element } from './dom.js';
import { RuleEditor } from './rule-editor.js';
import { showToast } from './toast.js';

export class Rules {
  // show brings this view to the front, for when a rule opens from elsewhere.
  constructor(root, show) {
    this.root = root;
    this.list = root.querySelector('#rule-list');
    this.empty = root.querySelector('#rules-empty');
    this.rows = []; // what the server says about each rule
    this.editor = new RuleEditor(root.querySelector('#rule-editor'), {
      isOn: (id) => this.rows.find((row) => row.id === id)?.on,
      onSaved: async (rule) => {
        await this.load();
        this.focusRule(rule.id, 'edit');
        showToast(rule.off ? `Saved "${rule.name}". It is off.` : `Saved "${rule.name}". It counts from the next request on.`);
      },
      onOpen: () => {
        show();
        this.render();
      },
      onClose: (id) => {
        this.render(); // no rule is marked as open any more
        if (id) this.focusRule(id, 'edit');
        else root.querySelector('#new-rule').focus();
      },
    });

    root.querySelector('#new-rule').addEventListener('click', () => this.edit({ actions: { mock: { status: 200 } } }));
    root.querySelector('#export-rules').addEventListener('click', () => this.export());
    const picker = root.querySelector('#rules-file');
    root.querySelector('#import-rules').addEventListener('click', () => picker.click());
    picker.addEventListener('change', () => {
      const file = picker.files[0];
      picker.value = '';
      if (file) this.import(file);
    });
  }

  // load gets the list again. The page calls it after every change of the rules,
  // also after one that an agent has made.
  async load() {
    try {
      this.rows = (await loadRules()).rules;
      this.render();
    } catch {
      // The connection is lost, and the top bar says so.
    }
  }

  // edit opens the form with a rule. One without an ID is new.
  edit(rule) {
    this.editor.open(rule);
  }

  render() {
    const focused = document.activeElement?.closest?.('[data-action]');
    const kept = this.list.contains(focused) ? [focused.dataset.rule, focused.dataset.action] : null;
    this.root.classList.toggle('editing', this.editor.isOpen());
    this.empty.hidden = this.rows.length > 0;
    this.list.replaceChildren(...this.rows.map((row, i) => this.rowElement(row, i)));
    if (kept) this.focusRule(...kept);
  }

  rowElement(row, index) {
    const toggle = this.button(row, 'switch', 'switch', '', row.on ? 'Turn off' : 'Turn on');
    toggle.setAttribute('role', 'switch');
    toggle.setAttribute('aria-checked', String(row.on));
    toggle.setAttribute('aria-label', row.name);

    const open = this.button(row, 'edit', 'rule-open', [
      element('span', 'rule-name', [
        element('strong', '', row.name),
        ...(row.by === 'agent' ? [element('span', 'mark-word', 'agent')] : []),
      ]),
      element('span', 'rule-when', row.when),
      element('span', 'rule-then', row.then),
    ], 'Edit this rule');

    const up = this.button(row, 'up', 'icon-button', [icon('M8 12.5v-9M4 7.5l4-4 4 4')], 'Move up');
    const down = this.button(row, 'down', 'icon-button', [icon('M8 3.5v9M4 8.5l4 4 4-4')], 'Move down');
    const remove = this.button(row, 'delete', 'icon-button', [icon('M4 4l8 8M12 4l-8 8')], 'Delete');
    up.disabled = index === 0;
    down.disabled = index === this.rows.length - 1;
    for (const each of [up, down, remove]) each.setAttribute('aria-label', `${each.title} ${row.name}`);

    toggle.addEventListener('click', () => this.change(() => switchRule(row.id, !row.on)));
    open.addEventListener('click', () => this.attempt(async () => this.edit(await loadRule(row.id))));
    up.addEventListener('click', () => this.change(() => moveRule(row.id, index - 1)));
    down.addEventListener('click', () => this.change(() => moveRule(row.id, index + 1)));
    remove.addEventListener('click', () => this.delete(row, index));

    const item = element('li', row.on ? 'rule' : 'rule off', [toggle, open, element('span', 'rule-tools', [up, down, remove])]);
    if (this.editor.isOpen() && this.editor.id === row.id) item.setAttribute('aria-current', 'true');
    return item;
  }

  button(row, action, className, content, title) {
    const made = element('button', className, content);
    made.type = 'button';
    made.title = title;
    made.dataset.rule = row.id;
    made.dataset.action = action;
    return made;
  }

  // focusRule puts the focus back on a button of a rule, because render makes
  // all of them anew. A rule that has moved to an end cannot go further, so
  // there it is the button beside it.
  focusRule(id, action) {
    const buttons = [...this.list.querySelectorAll('[data-action]')].filter((each) => each.dataset.rule === id);
    const wanted = buttons.find((each) => each.dataset.action === action);
    const opposite = { up: 'down', down: 'up' }[action];
    (wanted?.disabled ? buttons.find((each) => each.dataset.action === opposite) : wanted)?.focus();
  }

  async delete(row, index) {
    await this.change(async () => {
      const gone = await deleteRule(row.id);
      showToast(`Deleted "${gone.rule.name}".`, {
        onUndo: () => this.change(async () => {
          const back = await createRule(gone.rule, gone.index);
          await this.load();
          this.focusRule(back.id, 'edit');
          if (back.off && !gone.rule.off) {
            showToast(`"${back.name}" is back, but switched off, because its file cannot be read: ${back.actions.map_local.file}`);
          }
        }),
      });
    });
    const next = this.rows[index] ?? this.rows.at(-1);
    if (next) this.focusRule(next.id, 'delete');
    else this.root.querySelector('#new-rule').focus();
  }

  async import(file) {
    await this.change(async () => {
      const before = this.rows.length;
      const { active } = await importRules(file);
      await this.load();
      showToast(`Added ${this.rows.length - before} rules below the others. ${active} rules are on now.`);
    });
  }

  async export() {
    await this.attempt(async () => {
      await exportRules();
      showToast('Rules exported. Bodies and headers are in the file as they are, not masked.');
    });
  }

  // change runs something that changes the rules, and shows the result.
  async change(action) {
    await this.attempt(action);
    await this.load();
  }

  async attempt(action) {
    try {
      await action();
    } catch (error) {
      showToast(error.message);
    }
  }
}

function icon(path) {
  const space = 'http://www.w3.org/2000/svg'; // only a name, nothing is loaded
  const svg = document.createElementNS(space, 'svg');
  svg.setAttribute('viewBox', '0 0 16 16');
  svg.setAttribute('aria-hidden', 'true');
  const line = document.createElementNS(space, 'path');
  const look = { d: path, fill: 'none', stroke: 'currentColor', 'stroke-width': '1.6', 'stroke-linecap': 'round', 'stroke-linejoin': 'round' };
  for (const [name, value] of Object.entries(look)) line.setAttribute(name, value);
  svg.append(line);
  return svg;
}
