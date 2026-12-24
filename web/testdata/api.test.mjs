// Tests for web/ui/api.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { importFile } from '../ui/api.js';

test('an import goes to the address of its format', async () => {
  const asked = [];
  globalThis.fetch = async (address, { method, headers }) => {
    asked.push([method, address, headers['Content-Type']]);
    return Response.json({ imported: 1 });
  };
  await importFile({ name: 'Old Traffic.SAZ', type: '' });
  await importFile({ name: 'saz.har', type: 'application/json' });
  assert.deepEqual(asked, [
    ['POST', '/api/saz', 'application/octet-stream'],
    ['POST', '/api/har', 'application/json'],
  ]);
});
