// CI runs this test with "trafficmcp record", to check that the requests of a
// Node.js program end up in the HAR file. It needs Node.js 24 or newer, because
// older ones ignore HTTP_PROXY, and record needs -local for this local server.
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import test from 'node:test';

test('orders come back as JSON', async (t) => {
  const server = createServer((request, response) => {
    response.writeHead(request.headers.authorization ? 200 : 401, { 'Content-Type': 'application/json' });
    response.end('{"orders":[41,42]}');
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => {
    server.closeAllConnections();
    server.close();
  });

  const answer = await fetch(`http://127.0.0.1:${server.address().port}/orders`, {
    headers: { Authorization: 'Bearer not-a-real-token' },
  });
  assert.equal(answer.status, 200);
  assert.deepEqual(await answer.json(), { orders: [41, 42] });
});
