// Tests for web/ui/detail.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { Detail, checkView } from '../ui/detail.js';

// The table still says "open" for a connection that has closed since. Selecting
// its row loads the truth, and the row has to get it too.
test('a WebSocket that has closed updates its row', async () => {
  const socket = { open: false, sent: 1, received: 2, messages: [] };
  globalThis.fetch = async () => Response.json({ id: 7, websocket: socket });

  // Only what show needs. There is no page here.
  const detail = Object.create(Detail.prototype);
  const updates = [];
  Object.assign(detail, { pane: {}, say() {}, render() {}, onUpdate: (data) => updates.push(data) });
  await detail.show(7);

  assert.equal(updates.length, 1);
  assert.equal(updates[0].id, 7);
  assert.equal(updates[0].websocket.open, false);
});

test('the check names each problem and its half', () => {
  const made = [];
  globalThis.document = { createElement: (tag) => {
    const node = { tag, children: [], append: (...c) => node.children.push(...c), replaceChildren: (...c) => { node.children = c; } };
    made.push(node);
    return node;
  } };
  const text = (node) => (typeof node === 'string' ? node : (node.textContent ?? '') + node.children.map(text).join(''));
  const view = checkView({
    file: 'shop.yaml', operation: 'POST /orders', more: 1,
    problems: [{ half: 'request', where: 'body n', text: 'must be a number, but is text' }],
  });
  assert.equal(view.map(text).join('\n'),
    'Breaks the API description in 2 places (shop.yaml, POST /orders)\nRequest body n must be a number, but is textand 1 more');
  assert.match(text(checkView({ file: 'a', problems: [] })[0]), /^Fits the API description/);
  assert.match(text(checkView({ file: 'a', error: 'it is gone', problems: [] })[0]), /cannot be read: it is gone/);
});
