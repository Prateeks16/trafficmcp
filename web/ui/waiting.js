// What waits at a breakpoint: the pane in which the user edits a request or a
// response, and lets it go on. It takes the place of the details.

import { decidePaused, loadDetail, loadDraft, loadPaused } from './api.js';
import { bodyView } from './body.js';
import { element } from './dom.js';
import { asNewRequest, Edits, formOf, hasText, lostText } from './edits.js';
import { MessageFields } from './message-fields.js';
import { timeLeft } from './message-form.js';
import { endReturning, showToast } from './toast.js';

export class Waiting {
  // onGone hears that this part of an exchange does not wait any more. onShowLost
  // makes room for an edit that came too late, onRescue opens it as a new request,
  // and onClose hears that the user is done with it.
  constructor(pane, { onGone, onShowLost, onRescue, onClose }) {
    this.pane = pane;
    Object.assign(this, { onGone, onShowLost, onRescue, onClose });
    this.title = pane.querySelector('#waiting-title');
    this.left = pane.querySelector('#waiting-left');
    this.about = pane.querySelector('#waiting-about');
    this.request = pane.querySelector('#waiting-request');
    this.buttons = Object.fromEntries([...pane.querySelectorAll('[data-do]')].map((each) => [each.dataset.do, each]));
    this.fields = new MessageFields(pane.querySelector('#waiting-fields'), () => this.go());
    this.draft = null; // what waits, as the server describes it
    this.answering = false; // the form has an answer in place of the request
    this.states = {}; // what the form that is not in view has, see edits.js
    this.ended = false; // the wait ended without the user, whose text is still here
    this.edits = new Edits(); // of those that are out of view
    this.lost = []; // edits that came too late, until the user has seen them
    this.loading = null;

    this.buttons.go.addEventListener('click', () => this.go());
    this.buttons.unchanged.addEventListener('click', () => this.decide({ action: 'continue' }));
    this.buttons.close.addEventListener('click', () => this.discard());
    this.buttons.rescue.addEventListener('click', () => this.rescue());
    this.buttons.drop.addEventListener('click', () => this.decide({ action: 'drop' }));
    this.buttons.answer.addEventListener('click', () => this.setAnswering(!this.answering));
    setInterval(() => this.showTimeLeft(), 1000);
  }

  isOpen() {
    return !this.pane.hidden;
  }

  // show opens what waits of a session. It returns false if nothing does.
  async show(id) {
    this.hide();
    this.loading = new AbortController();
    const { signal } = this.loading;
    let draft;
    let detail = null;
    try {
      draft = await loadPaused(id, signal);
      // Whoever edits a response wants to see what was asked.
      if (draft.part === 'response') detail = await loadDetail(id, signal);
    } catch (error) {
      if (signal.aborted) return true; // something else is in view now
      if (error.status === 404) return false;
      showToast(error.message);
      return false;
    }
    this.showRequest(id, detail);
    this.open(this.edits.take(draft) ?? { answering: false, states: {} }, draft);
    return true;
  }

  // open shows an edit. draft is newer than the one in it, unless the wait is over.
  open({ answering, states }, draft, ended = false) {
    Object.assign(this, { draft, answering, ended, states: { ...states } });
    this.showForm();
    this.lock(false);
    this.pane.hidden = false;
  }

  // hide keeps what the user has written, for when they come back.
  hide() {
    this.loading?.abort();
    const edit = this.draft && !this.locked && this.edit(); // decide has it if locked
    const { ended } = this;
    this.draft = null;
    this.ended = false;
    this.pane.hidden = true;
    if (!edit) return;
    if (!ended) {
      this.edits.keep(edit);
      return;
    }
    this.lost.unshift(edit);
    this.offerLost();
  }

  // edit returns all that the user has written about what is in view.
  edit() {
    const states = { ...this.states, [formOf(this.answering)]: this.fields.state() };
    return { draft: this.draft, answering: this.answering, states };
  }

  isEnded() {
    return this.ended;
  }

  // forget is for the exchanges that do not wait any more. waits has the parts
  // that wait now, by ID.
  forget(waits) {
    const { draft } = this;
    // While a decision is on its way, decide finds out how it ended.
    if (draft && !this.ended && !this.locked && waits.get(draft.id) !== draft.part) this.end();
    const lost = this.edits.takeLost(waits);
    this.lost.push(...lost);
    if (lost.length > 0) this.offerLost();
  }

  // end is for a wait that is over without a decision from here. If the user has
  // written something, it stays in view, and only cannot be used here any more.
  end() {
    const edit = this.edit();
    if (hasText(edit)) {
      this.open(edit, this.draft, true);
      return;
    }
    this.draft = null;
    this.hide();
  }

  offerLost() {
    showToast(lostText(this.lost), {
      button: 'Show them',
      returns: true,
      onUndo: () => {
        const edit = this.lost.shift();
        this.onShowLost(edit.draft.id);
        this.hide();
        this.showRequest(edit.draft.id, null);
        this.open(edit, edit.draft, true);
        this.buttons.close.focus();
      },
    });
  }

  // discard puts away an edit that came too late.
  discard() {
    this.draft = null;
    this.hide();
    this.onClose();
    if (this.lost.length > 0) this.offerLost();
  }

  // rescue opens a request that came too late in the composer.
  async rescue() {
    const { draft } = this;
    let captured;
    try {
      captured = await loadDraft(draft.id);
    } catch (error) {
      this.fields.showProblem(error.message);
      return;
    }
    if (this.draft !== draft) return;
    const { answer } = this.states;
    const state = asNewRequest(this.fields.state(), captured);
    this.draft = null;
    this.hide();
    this.onRescue(draft.id, state);
    if (answer?.changed) this.lost.unshift({ draft, answering: true, states: { answer } });
    if (this.lost.length > 0) this.offerLost();
  }

  reset() {
    this.draft = null;
    this.lost = [];
    endReturning();
    this.edits.clear();
    this.hide();
  }

  showRequest(id, detail) {
    this.request.hidden = detail === null;
    this.request.open = false;
    if (detail === null) return;
    this.request.replaceChildren(
      element('summary', '', `${detail.method} ${detail.url}`),
      element('pre', 'text', detail.request.headers.map(({ name, value }) => `${name}: ${value}`).join('\n')),
      ...bodyView(id, 'request', detail.request.body),
    );
  }

  // setAnswering swaps the request in the form for an answer to it, and back. Each
  // of the two keeps what the user has written.
  setAnswering(answering) {
    this.states[formOf(this.answering)] = this.fields.state();
    this.answering = answering;
    this.showForm();
    this.lock(false);
  }

  showForm() {
    const { draft, answering, ended } = this;
    const state = this.states[formOf(answering)];
    if (state) this.fields.restore(state);
    else if (answering) this.fields.fill('response', { status: 200 });
    else this.fields.fill(draft.part, draft);

    this.title.textContent = ended ? lostText([this]) : answering
      ? `Answer #${draft.id} yourself`
      : `The ${draft.part} of #${draft.id} waits`;
    this.about.textContent = this.explain();
    const { buttons } = this;
    // At the end, there is only a way to text that the user has written.
    const otherForm = !ended || this.states[formOf(!answering)]?.changed;
    buttons.answer.hidden = draft.part !== 'request' || !otherForm;
    buttons.answer.textContent = answering ? 'Back to the request' : ended ? 'Your answer' : 'Answer yourself';
    buttons.unchanged.hidden = answering || ended;
    buttons.drop.hidden = ended;
    buttons.go.hidden = ended;
    buttons.go.textContent = answering ? 'Send this answer' : 'Continue';
    buttons.close.hidden = !ended;
    buttons.rescue.hidden = !ended || answering || draft.part !== 'request';
    this.showTimeLeft();
  }

  explain() {
    const { draft, answering } = this;
    if (this.ended) {
      return answering || draft.part === 'response'
        ? 'This is what you wrote. Copy what you still need.'
        : 'This is what you wrote. You can send it as a request of your own.';
    }
    if (answering) return 'The program gets this as the answer. The server never sees the request.';
    return `Rule "${draft.rule}" stopped it. ${draft.kept?.streams ? 'Its body passes piece by piece, so only the rest can change.' : ''}`;
  }

  showTimeLeft() {
    if (!this.draft) return;
    this.left.textContent = this.ended ? '' : `goes on unchanged in ${timeLeft(this.draft.until_ms - Date.now())}`;
  }

  // go is the main button: an answer, or whatever the form has now.
  go() {
    if (this.ended) return; // Ctrl+Enter came too late
    if (!this.answering && !this.fields.isChanged()) {
      this.decide({ action: 'continue' });
      return;
    }
    let message;
    try {
      message = this.fields.message();
    } catch (error) {
      this.fields.showProblem(error.message, error.field);
      return;
    }
    this.decide({ ...message, action: this.answering ? 'answer' : 'edit' });
  }

  async decide(decision) {
    const { draft, loading } = this;
    if (!draft || this.locked || this.ended) return;
    this.fields.showProblem('');
    const edit = this.edit();
    this.lock(true);
    try {
      await decidePaused(draft.id, { ...decision, part: draft.part });
    } catch (error) {
      if (this.draft !== draft) { // the user is somewhere else already
        if (error.status === 404) this.lost.push(...[edit].filter(hasText));
        else this.edits.keep(edit);
        if (this.lost.length > 0) this.offerLost();
        return;
      }
      this.lock(false);
      if (error.status !== 404) {
        this.fields.showProblem(error.message, error.field);
        return;
      }
      this.end();
      if (this.ended) return;
      showToast(`The ${draft.part} of #${draft.id} went on before that.`);
    }
    // The user can be somewhere else already, where a form is open or on its way.
    if (this.loading !== loading || (this.draft && this.draft !== draft)) return;
    this.draft = null; // so that hide keeps nothing
    this.hide();
    this.onGone(draft.id, draft.part);
  }

  lock(locked) {
    this.locked = locked;
    this.fields.lock(locked || this.ended); // the text can still be copied
    for (const button of Object.values(this.buttons)) button.disabled = locked;
  }

  focus() {
    this.buttons.go.focus();
  }
}
