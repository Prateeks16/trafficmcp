// The simulated slow network: the form for it in the Rules view, and the line
// under the top bar that is there while it is on.

import { saveNetwork } from './api.js';
import { element } from './dom.js';
import { noticeOf, own, settingsOf, valuesOf } from './network-form.js';
import { showToast } from './toast.js';

export class Network {
  // onNotice runs after the line has come or gone.
  constructor(form, notice, onNotice) {
    this.form = form;
    this.notice = notice;
    this.onNotice = onNotice;
    this.inputs = form.elements;
    this.numbers = form.querySelector('#network-numbers');
    this.problem = form.querySelector('#network-problem');
    this.state = null; // what the server says
    this.changed = false; // the user has started to fill in the form

    form.addEventListener('input', () => {
      this.changed = true;
      this.showNumbers();
    });
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      this.apply();
    });
    notice.querySelector('button').addEventListener('click', () => this.turnOff());
  }

  // show brings the page up to date, also after a change by another page. What the
  // user is writing stays.
  show(state) {
    if (!this.state) {
      const choices = [['', 'As it is'], ...state.presets.map(({ id, name }) => [id, name]), [own, 'Own numbers']];
      this.inputs.preset.replaceChildren(...choices.map(([id, name]) => {
        const option = element('option', '', name);
        option.value = id;
        return option;
      }));
    }
    this.state = state;
    const text = noticeOf(state);
    this.notice.hidden = text === '';
    this.notice.querySelector('strong').textContent = text;
    this.onNotice();
    if (!this.changed) this.fill(state);
  }

  fill(state) {
    for (const [name, value] of Object.entries(valuesOf(state))) this.inputs[name].value = value;
    this.showNumbers();
    this.say('');
  }

  // showNumbers shows those of a preset too, but only own ones can be edited.
  showNumbers() {
    const { value } = this.inputs.preset;
    const preset = this.state.presets.find(({ id }) => id === value);
    if (preset) {
      for (const field of ['delay_ms', 'down_kbps', 'up_kbps']) this.inputs[field].value = preset[field];
    }
    for (const field of ['delay_ms', 'down_kbps', 'up_kbps']) this.inputs[field].readOnly = value !== own;
    this.numbers.hidden = value === '' || value === 'offline';
  }

  async apply() {
    try {
      const values = Object.fromEntries(new FormData(this.form));
      const state = await saveNetwork(settingsOf(values));
      this.changed = false;
      this.show(state);
      showToast(state.preset ? `${noticeOf(state)}. That counts at once, also for what is under way.` : 'The network is as it is.');
    } catch (error) {
      this.say(error.message);
    }
  }

  async turnOff() {
    try {
      this.show(await saveNetwork({ ...this.state, preset: '' }));
      showToast('The network is as it is.');
    } catch (error) {
      showToast(error.message);
    }
  }

  say(problem) {
    this.problem.textContent = problem;
    this.problem.hidden = problem === '';
  }
}
