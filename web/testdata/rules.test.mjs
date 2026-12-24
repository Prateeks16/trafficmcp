// Tests for web/ui/rule-form.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { notesOf } from '../ui/detail.js';
import { FieldError, ruleOf, valuesOf } from '../ui/rule-form.js';

// withoutEmpty drops what the server leaves out of its JSON too.
function withoutEmpty(value) {
  if (Array.isArray(value) || value === null || typeof value !== 'object') return value;
  return Object.fromEntries(Object.entries(value)
    .map(([key, each]) => [key, withoutEmpty(each)])
    .filter(([, each]) => each !== '' && each !== 0 && each !== false && !(Array.isArray(each) && each.length === 0)));
}

const rules = {
  mock: {
    name: 'A', match: { host: 'api.example.com', path: '/login', method: 'POST' },
    actions: { mock: { status: 503, headers: [{ name: 'X-Note', value: 'a: b' }], body: 'one\r\ntwo' }, delay_ms: 20 },
  },
  file: { name: 'B', match: { path_regex: '^/v[0-9]+$' }, actions: { map_local: { file: 'C:\\x.json', status: 200 } } },
  pause: { name: 'P', match: { status: '4xx' }, actions: { pause: { at: 'response', limit_seconds: 60 } } },
  block: { name: 'C', match: { header: 'X-Test', header_contains: 'yes' }, actions: { block: true } },
  remote: {
    name: 'D', match: { host: 'a.test' },
    actions: { pause: { at: 'both', limit_seconds: 300 }, map_remote: 'http://localhost:3000', set_request_headers: [{ name: 'X-A', value: '1' }] },
  },
  change: {
    name: 'E', match: { status: '4xx' },
    actions: {
      remove_response_headers: ['ETag', 'Date'], replace_in_response: [{ old: 'a\nb', new: 'c' }],
    },
  },
};

for (const [kind, rule] of Object.entries(rules)) {
  test(`a rule of the kind ${kind} stays the same in the form`, () => {
    const values = valuesOf(rule);
    assert.equal(values.kind, kind);
    assert.deepEqual(withoutEmpty(ruleOf(values)), rule);
  });
}

test('a binary body and the switch are kept', () => {
  const values = valuesOf({ actions: { mock: { status: 200, body_base64: '/w==' } } });
  const rule = ruleOf(values, { off: true, binary: '/w==' });
  assert.equal(rule.actions.mock.body_base64, '/w==');
  assert.equal('body' in rule.actions.mock, false);
  assert.equal(rule.off, true);
});

test('what cannot be read names its field', () => {
  const values = valuesOf(rules.mock);
  for (const [field, text] of [
    ['actions.mock.status', ''], ['actions.mock.status', '2oo'], ['actions.delay_ms', '-1'], ['actions.mock.headers', 'no colon'],
  ]) {
    assert.throws(() => ruleOf({ ...values, [field]: text }), (error) => error instanceof FieldError && error.field === field);
  }
});

test('the details name the rules, and say that an answer is made up', () => {
  assert.deepEqual(notesOf({ rule: '', rules: undefined }), []);
  const notes = notesOf({ replay: true, replay_of: 7, rule: 'mock', rules: [{ name: 'Down' }] }).join(' ');
  assert.match(notes, /#7 .*"Down".*never saw/);
  assert.match(notesOf({ rule: 'changed', rules: [{ name: 'X', note: 'too large' }] })[0], /but: too large/);
});
