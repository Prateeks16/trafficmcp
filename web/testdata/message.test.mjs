// Tests for web/ui/message-form.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { notesOf } from '../ui/detail.js';
import { formatSize, statusClass, statusText } from '../ui/dom.js';
import { changedParts, keptText, messageOf, messageValues, timeLeft } from '../ui/message-form.js';

test('a draft that nobody changes comes back the same', () => {
  const headers = [{ name: 'X-Note', value: 'a: b' }, { name: 'X-Note', value: 'c' }, { name: 'X-Empty', value: '' }];
  const request = { method: 'POST', url: 'https://a.test/x?q=1', headers, body: 'one\r\ntwo' };
  assert.deepEqual(messageOf('request', messageValues(request), false), request);
  const response = { status: 404, headers, body: '' };
  assert.deepEqual(messageOf('response', messageValues(response), false), response);
});

test('a body that cannot be edited stays with the server', () => {
  const draft = { status: 200, headers: [], body: '', kept: { size: 2048, why: 'binary, image/png' } };
  assert.deepEqual(messageOf('response', messageValues(draft), true), { status: 200, headers: [], keep_body: true });
  assert.equal(keptText(draft.kept, formatSize), 'The body stays as it is: 2.0KB, binary, image/png.');
});

test('mistakes name their field', () => {
  const values = messageValues({ url: 'http://a.test/', headers: [] });
  const field = (kind, changes) => {
    try {
      messageOf(kind, { ...values, ...changes }, false);
    } catch (error) {
      return error.field;
    }
    return 'nothing';
  };
  assert.equal(field('request', {}), 'nothing');
  assert.equal(field('request', { url: ' ' }), 'url');
  assert.equal(field('request', { headers: 'no colon' }), 'headers');
  assert.equal(field('response', { status: '20' }), 'status');
  assert.equal(field('response', { status: 'ok' }), 'status');
});

test('the details say who sent a request', () => {
  assert.deepEqual(notesOf({ sent: true, replay_of: 7 }), ['You sent this request from here, starting from #7.']);
  assert.deepEqual(notesOf({ sent: true }), ['You sent this request from here.']);
});

test('what has changed among the exchanges at breakpoints', () => {
  const before = new Map([[1, 'request'], [2, 'request'], [3, '']]);
  const after = new Map([[1, 'request'], [2, ''], [4, 'response']]);
  assert.deepEqual(changedParts(before, after), [2, 3, 4]);
  assert.deepEqual(changedParts(after, after), []);
});

test('the time that is left', () => {
  assert.equal(timeLeft(245_000), '4:05');
  assert.equal(timeLeft(400), '0:01');
  assert.equal(timeLeft(-5), '0:00');
});

test('an exchange that is not finished has no status yet', () => {
  assert.equal(statusText({ status: 200, unfinished: true, waits: 'response' }), 'waiting');
  assert.equal(statusText({ status: 0, unfinished: true }), 'under way');
  assert.equal(statusClass({ status: 500, unfinished: true }), 'status-waiting');
});

test('the details say what the user has edited', () => {
  assert.deepEqual(notesOf({ edited: 'both' }), ['You edited the request and the response at a breakpoint. You see what was sent.']);
  assert.deepEqual(notesOf({ rule: 'manual' }), ['You wrote this answer at a breakpoint. The server never saw the request.']);
});
