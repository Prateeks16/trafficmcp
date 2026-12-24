// Tests for web/ui/compare-view.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { choose, partsOf, valueOf, verdictOf } from '../ui/compare-view.js';

const row = (name, a, b, only) => ({ name, a, b, same: a === b && !only, only });
const body = (a, b, rest) => ({ a, b, same: true, rows: [], lines: [], notes: [], ...rest });
const result = {
  facts: [row('Method', 'GET', 'GET'), row('Status', '200 OK', '401 Unauthorized')],
  request: { headers: [], body: body('empty', 'empty') },
  response: {
    headers: [row('Date', 'x', 'x')],
    body: body('9B, text/plain', '8B, text/plain', { same: false, lines: [{ kind: 'a', a: 1, text: 'x' }], notes: ['a note'] }),
  },
};

test('only differences are in view at first, and the others are counted', () => {
  const [facts, requestHeaders, requestBody, responseHeaders, responseBody] = partsOf(result, false);
  assert.deepEqual(facts.rows.map((each) => each.name), ['Status']);
  assert.deepEqual(facts.notes, ['The same in both: 1 more.']);
  assert.deepEqual(requestHeaders.notes, ['None in either.']);
  assert.deepEqual(requestBody.notes, ['Both are empty.']);
  assert.deepEqual(responseHeaders.notes, ['All are the same.']);
  assert.deepEqual(responseBody.rows.map((each) => each.name), ['Kind']);
  assert.deepEqual(responseBody.notes, ['a note']);
  assert.equal(responseBody.lines.length, 1);
  assert.equal(partsOf(result, true)[0].rows.length, 2);
  assert.equal(verdictOf(result), 'differences in 2 parts');
});

test('a value that is not there is not an empty one', () => {
  assert.deepEqual(valueOf(row('X', '', 'v', 'b'), 'a'), { text: 'missing', missing: true });
  assert.deepEqual(valueOf(row('X', '', 'v'), 'a'), { text: 'empty', missing: true });
  assert.deepEqual(valueOf(row('X', '', 'v', 'b'), 'b'), { text: 'v', missing: false });
});

test('two requests make a pair, in the order in which they were picked', () => {
  assert.deepEqual(choose(null, 5), { first: 5, pair: null });
  assert.deepEqual(choose(5, 3), { first: null, pair: [5, 3] });
  assert.deepEqual(choose(5, 5), { first: null, pair: null }); // the same one again takes it back
  assert.deepEqual(choose(null, null), { first: null, pair: null });
});
