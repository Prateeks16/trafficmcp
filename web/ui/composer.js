// The composer: a request that the user writes, new or from a captured one, and
// sends through the proxy. It takes the place of the details below the table.

import { loadDraft, sendRequest } from './api.js';
import { MessageFields } from './message-fields.js';
import { showToast } from './toast.js';

export class Composer {
  // onOpen and onClose hear that the pane has come or gone. onSent gets the ID of
  // the new session.
  constructor(pane, { onOpen, onClose, onSent }) {
    this.pane = pane;
    this.onOpen = onOpen;
    this.onClose = onClose;
    this.onSent = onSent;
    this.title = pane.querySelector('#composer-title');
    this.progress = pane.querySelector('#composer-progress');
    this.sendButton = pane.querySelector('#send-request');
    this.cancelButton = pane.querySelector('#cancel-request');
    this.fields = new MessageFields(pane.querySelector('#composer-fields'), () => this.send());
    this.of = 0; // the captured request that this one is based on
    this.sending = null; // stops the request that is under way

    this.sendButton.addEventListener('click', () => this.send());
    this.cancelButton.addEventListener('click', () => {
      if (this.sending) this.sending.abort();
      else this.close();
    });
  }

  isOpen() {
    return !this.pane.hidden;
  }

  // openNew shows an empty form, and edit one with a captured request.
  openNew() {
    this.open(0, { method: 'GET' });
  }

  async edit(id) {
    this.open(id, await loadDraft(id));
  }

  // rescue opens what the user has written for a request at a breakpoint, if that
  // went on without it.
  rescue(id, state) {
    this.openWith(id, () => this.fields.restore(state));
  }

  open(of, draft) {
    this.openWith(of, () => this.fields.fill('request', draft));
  }

  openWith(of, fill) {
    const dropped = this.unsaved();
    this.of = of;
    fill();
    this.show();
    this.fields.focus();
    if (dropped) this.offerBack(dropped);
  }

  show() {
    // A request that is under way goes on, but the form is for another one now.
    this.sending = null;
    this.title.textContent = this.of ? `Edit and send, from #${this.of}` : 'New request';
    this.showProgress(false);
    this.onOpen();
    this.pane.hidden = false;
  }

  // close puts the form away. What was sent already goes on. quiet is for a caller
  // that has something else to show in its place.
  close({ quiet = false } = {}) {
    if (!this.isOpen()) return;
    const dropped = this.unsaved();
    this.pane.hidden = true;
    this.sending = null;
    if (!quiet) this.onClose();
    if (dropped) this.offerBack(dropped);
  }

  unsaved() {
    if (!this.isOpen() || this.sending || !this.fields.isChanged()) return null;
    return { of: this.of, state: this.fields.state() };
  }

  offerBack({ of, state }, text = 'The request was not sent.') {
    showToast(text, {
      onUndo: () => {
        const other = this.unsaved(); // written since then
        this.of = of;
        this.fields.restore(state);
        this.show();
        this.sendButton.focus();
        if (other) this.offerBack(other);
      },
    });
  }

  async send() {
    if (this.sending) return;
    this.fields.showProblem('');
    let message;
    try {
      message = this.fields.message();
    } catch (error) {
      this.fields.showProblem(error.message, error.field);
      return;
    }
    const tried = { of: this.of, state: this.fields.state() };
    const sending = new AbortController();
    this.sending = sending;
    this.showProgress(true);
    try {
      const { id } = await sendRequest({ ...message, of: this.of }, sending.signal);
      if (this.sending !== sending) {
        showToast(`Your request is done: #${id}.`);
        return;
      }
      this.sending = null;
      this.pane.hidden = true;
      this.onSent(id);
    } catch (error) {
      if (this.sending !== sending) {
        // The form is closed, or has another request.
        if (!sending.signal.aborted) this.offerBack(tried, `Your request was not sent: ${error.message}`);
        return;
      }
      this.sending = null;
      if (sending.signal.aborted) {
        this.fields.showProblem('You stopped waiting. The server may have got the request; the Log shows how far it came.');
      } else {
        this.fields.showProblem(error.message, error.field);
      }
    } finally {
      if (this.sending === null) this.showProgress(false);
    }
  }

  showProgress(waiting) {
    this.fields.lock(waiting);
    this.sendButton.disabled = waiting;
    this.progress.textContent = waiting ? 'Waiting for the answer' : '';
    this.cancelButton.title = waiting ? 'Stop waiting for the answer' : 'Close without sending (Esc)';
  }
}
