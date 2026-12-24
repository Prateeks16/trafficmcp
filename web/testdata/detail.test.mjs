// Tests for web/ui/detail.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { Detail } from '../ui/detail.js';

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
