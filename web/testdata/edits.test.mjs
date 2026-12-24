// Tests for web/ui/edits.js and web/ui/text-input.js. TestScripts in web_test.go
// runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { asNewRequest, Edits, hasText, lostText } from '../ui/edits.js';
import { setText, textOf } from '../ui/text-input.js';

const state = (body, changed = true) => ({ kind: 'request', values: { method: 'POST', url: 'http://a.test/', body }, kept: null, changed });
const edit = (id, part, states, answering = false) => ({ draft: { id, part }, answering, states });

test('both forms of an exchange keep their text', () => {
  const edits = new Edits();
  const both = edit(1, 'request', { message: state('one'), answer: state('two') }, true);
  edits.keep(both);
  assert.equal(edits.take({ id: 1, part: 'response' }), undefined);
  assert.deepEqual(edits.take({ id: 1, part: 'request' }), both);
  assert.equal(edits.take({ id: 1, part: 'request' }), undefined);
});

test('only text that somebody has written gets lost', () => {
  const edits = new Edits();
  edits.keep(edit(1, 'request', { message: state('typed') }));
  edits.keep(edit(2, 'request', { message: state('as it was', false) }));
  edits.keep(edit(3, 'request', { message: state('as it was', false), answer: state('', false) }, true)); // only looked at
  edits.keep(edit(4, 'request', { message: state('as it was', false), answer: state('typed') }));
  edits.keep(edit(5, 'request', { message: state('typed') }));
  const waits = new Map([[5, 'request'], [4, 'response']]);
  assert.deepEqual(edits.takeLost(waits).map(({ draft }) => draft.id), [1, 4]);
  assert.deepEqual(edits.takeLost(waits), []);
  assert.ok(edits.take({ id: 5, part: 'request' }));
});

test('what was undone is not kept', () => {
  const edits = new Edits();
  edits.keep(edit(1, 'request', { message: state('typed') }));
  edits.keep(edit(1, 'request', { message: state('as it was', false) }));
  assert.equal(edits.take({ id: 1, part: 'request' }), undefined);
  assert.equal(hasText(edit(1, 'request', {})), false);
});

test('it says whose changes came too late', () => {
  const one = edit(7, 'response', {});
  assert.equal(lostText([one]), 'The response of #7 went on without your changes.');
  assert.equal(lostText([one, one]), '2 exchanges went on without your changes.');
});

test('an edit that came too late becomes a new request', () => {
  const captured = { body: 'what was sent', kept: { size: 3, why: 'binary' } };
  assert.deepEqual(asNewRequest(state('typed'), captured), { kind: 'request', values: state('typed').values, kept: null });
  // The body was streaming, so nobody could edit it. By now it is captured.
  const streamed = { ...state(''), kept: { size: 0, why: 'it passes piece by piece', streams: true } };
  assert.deepEqual(asNewRequest(streamed, captured).kept, captured.kept);
  assert.equal(asNewRequest(streamed, { body: 'text' }).kept, null);
  assert.equal(asNewRequest(streamed, { body: 'text' }).values.body, 'text');
});

// A text area as browsers have it: every line break becomes "\n".
function textArea() {
  let text = '';
  return { get value() { return text; }, set value(next) { text = next.replace(/\r\n?/g, '\n'); } };
}

test('line breaks stay what they were', () => {
  const after = (given, edited) => {
    const area = textArea();
    setText(area, given);
    if (edited !== undefined) area.value = edited;
    return textOf(area);
  };
  assert.equal(after('a\r\nb\n'), 'a\r\nb\n'); // nobody has typed
  assert.equal(after('a\r\nb', 'a\nb\nc'), 'a\r\nb\r\nc');
  assert.equal(after('a\nb', 'a\nb\nc'), 'a\nb\nc');
  assert.equal(after('a\r\nb\nc', 'a\nb'), 'a\nb'); // mixed, so there is no right answer
  assert.equal(after('', 'a\nb'), 'a\nb');
});
