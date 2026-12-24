// Tests for web/ui/model.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { Side } from '../ui/detail.js';
import { ModelUsage, costText, countText, facts, formatUSD, isLong, partLabel, sumCalls, sumText } from '../ui/model.js';
import { summarize } from '../ui/overview.js';

const usage = (id, model, input, output, cost) => ({
  id, model, has_usage: true, input_tokens: input, output_tokens: output, has_cost: cost !== null, cost_usd: cost ?? 0,
});

test('the calls are added up by model', () => {
  const rows = [1, 2, 3, 4, 5, 6, 7].map((id) => ({ id, status: 200 }));
  rows[4].status = 429;
  const known = new Map([
    [1, usage(1, 'small', 1000, 10, 0.001)],
    [2, usage(2, 'large', 2000, 20, 0.5)],
    [3, usage(3, 'small', 3000, 30, 0.002)],
    [4, usage(4, 'local', 500, 5, null)],
    [5, { id: 5, model: 'small', has_usage: false, input_tokens: 0, output_tokens: 0, has_cost: false, cost_usd: 0 }],
    [6, null], // gone
  ]);
  const sums = sumCalls(rows, known);
  assert.deepEqual(sums.models.map(({ name, calls, input, output }) => [name, calls, input, output]),
    [['large', 1, 2000, 20], ['small', 3, 4000, 40], ['local', 1, 500, 5]]);
  assert.equal(costText(sums.models[1]), '$0.0030');
  assert.equal(costText(sums.models[2]), '-');
  assert.equal(sums.loading, 1);
  assert.equal(sumText(sums),
    '5 calls, 6,500 tokens in and 65 out, about $0.5030 at list prices. The cost of 1 call is not known. 1 more call still to count.');
});

test('only the calls in the time window count', () => {
  const now = 1_000_000_000;
  const row = (id, start, more) => ({ id, start_ms: start, status: 200, method: 'POST', host: 'a', path: '/', type: 'json', duration_ms: 1, ...more });
  const rows = [
    row(1, now - 600_000, { model: true }), row(2, now - 1000, { model: true }), row(3, now - 1000),
    row(4, now - 1000, { model: true, unfinished: true }),
  ];
  assert.deepEqual(summarize(rows, 300_000, now).modelRows.map(({ id }) => id), [2]);
  assert.deepEqual(summarize(rows, 0, now).modelRows.map(({ id }) => id), [1, 2]);
});

test('an amount of money', () => {
  assert.deepEqual([0, 0.00001, 0.00275, 1.5, 1234.567].map(formatUSD), ['$0', 'less than $0.0001', '$0.0028', '$1.50', '$1,234.57']);
});

test('a number of tokens', () => {
  assert.deepEqual([999, 999_999, 1_234_567].map(countText), ['999', '999,999', '1.2M']);
});

test('the lines over a reply', () => {
  const call = {
    ...usage(1, 'm', 13472, 89, 0.02341), provider: 'P', format: 'F', streamed: true, prices_from: '2026-12-24',
    cache_read_tokens: 10000, cache_write_tokens: 3000, reasoning_tokens: 40, stop_reason: 'end_turn', first_token_ms: 1500,
  };
  assert.deepEqual(facts(call), [
    ['Model', 'm, P'],
    ['Tokens', '13,472 in (10,000 from the cache, 3,000 written to it), 89 out (40 for thinking)'],
    ['Cost', 'about $0.0234 (list price, 2026-12-24)'],
    ['Stop reason', 'end_turn'], ['First token', 'after 1.5s'], ['Format', 'F, streamed'],
  ]);
  assert.match(facts({ ...call, own_price: true }).find(([name]) => name === 'Cost')[1], /\(at your price\)$/);
  assert.deepEqual(facts({ ...call, has_cost: false, cost_note: 'no list price for this model' })[2], ['Cost', 'no list price for this model']);
  assert.deepEqual(facts({ ...call, has_cost: false, has_usage: false }).slice(1, 3), [['Tokens', 'not known'], ['Stop reason', 'end_turn']]);
});

test('long texts are folded, and parts have a name', () => {
  assert.equal(isLong('short\ntext'), false);
  assert.equal(isLong('x'.repeat(2000)), true);
  assert.equal(isLong('\n'.repeat(40)), true);
  assert.equal(partLabel({ kind: 'text', text: 'a' }), '');
  assert.equal(partLabel({ kind: 'thinking', text: '' }), 'Thinking (the server does not show it)');
  assert.equal(partLabel({ kind: 'tool_call', name: 'look_up', id: 'c1' }), 'Calls the tool look_up (c1)');
  assert.equal(partLabel({ kind: 'tool_result', id: 'c1', failed: true }), 'Error of the tool c1');
});

test('the usage is loaded once, and again after a restart', async () => {
  const asked = [];
  globalThis.fetch = async (address) => {
    asked.push(address);
    return Response.json([usage(1, 'm', 1, 1, 1)]);
  };
  let changes = 0;
  const calls = new ModelUsage(() => { changes++; });
  const rows = [{ id: 1 }, { id: 2 }];
  await calls.load(rows);
  await calls.load(rows);
  assert.deepEqual([asked.length, changes, calls.known.get(1).model, calls.known.get(2)], [1, 1, 'm', null]);

  // An answer from before the restart must not be taken for the new ID 1.
  const late = calls.load([{ id: 3 }]);
  calls.reset();
  await late;
  assert.deepEqual([calls.known.size, changes], [0, 1]);
  await calls.load(rows);
  assert.equal(asked.length, 3);
});

// The tab is there only for calls to models. It opens by itself, unless the user
// has picked another one on such a call.
test('the Model tab', () => {
  const { side, names } = fakeSide('body', ['model', 'body', 'headers']);
  const visible = () => names().filter(([, hidden]) => !hidden).map(([name]) => name);

  side.useModel(false);
  assert.deepEqual([side.tab, visible()], ['body', ['body', 'headers']]);
  side.useModel(true);
  assert.deepEqual([side.tab, visible()], ['model', ['model', 'body', 'headers']]);
  side.useModel(false);
  assert.equal(side.tab, 'body');
  side.data = { model_call: {} };
  side.pick('headers');
  side.useModel(true);
  assert.equal(side.tab, 'headers');
  side.pick('model');
  side.useModel(false);
  assert.equal(side.tab, 'headers');
  side.useModel(true);
  assert.equal(side.tab, 'model');
});

// fakeSide makes one half of the details without a page.
function fakeSide(tab, tabs) {
  const button = (name) => ({ dataset: { tab: name }, hidden: false, addEventListener() {}, setAttribute() {}, querySelector: () => null });
  const buttons = tabs.map(button);
  const panel = { replaceChildren() {} };
  const root = { querySelector: () => panel, querySelectorAll: () => buttons };
  const views = Object.fromEntries(tabs.map((name) => [name, () => []]));
  return { side: new Side(root, tab, views), names: () => buttons.map((each) => [each.dataset.tab, each.hidden]) };
}

test('a sum says whose prices it uses', () => {
  const rows = [{ id: 1 }, { id: 2 }];
  const own = (id, ownPrice) => [id, { ...usage(id, 'm', 1, 1, 0.5), own_price: ownPrice }];
  assert.match(sumText(sumCalls(rows, new Map([own(1, true), own(2, true)]))), /at your own prices\.$/);
  assert.match(sumText(sumCalls(rows, new Map([own(1, true), own(2, false)]))), /at list prices and your own ones\.$/);
});
