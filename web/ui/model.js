// Calls to language models, in the form that the server decodes them to: see
// modelJSON in internal/api/model.go. A reply can contain HTML or Markdown that
// somebody made up, so it is shown as plain text, like everything else.

import { loadCalls } from './api.js';
import { element, formatDuration, formatSize } from './dom.js';
import { jsonTree, parseJSON } from './json-tree.js';

const longText = 1500; // characters, from where on a text starts folded
const longLines = 25;
const callsPerRequest = 500; // maxCalls in internal/api/model.go

// conversationView shows what the program sent: the request side.
export function conversationView(call) {
  const { system, tools, messages } = call;
  const parts = [];
  if (system.text) parts.push(block('System prompt', [partView(system)]));
  if (tools.length > 0) parts.push(block('Tools offered', [toolsView(tools)]));
  if (call.skipped > 0) {
    parts.push(element('p', 'note', `${call.skipped.toLocaleString('en')} older messages are not shown here. The body has them.`));
  }
  messages.forEach((message, i) => {
    parts.push(block(roleName(message.role), message.parts.map(partView), `${call.skipped + i + 1}`));
  });
  if (parts.length === 0) return [element('p', 'note', 'This request has no messages to show. See its body.')];
  if (call.cut) parts.unshift(element('p', 'note', 'This conversation is long, and a part of it is left out. The body has all of it.'));
  return parts;
}

// replyView shows what came back: the response side.
export function replyView(call) {
  return [
    ...(call.error ? [element('p', 'note warning', `Error of the API: ${call.error}`)] : []),
    element('dl', 'pairs model-facts', facts(call).flatMap(([name, value]) => [element('dt', '', name), element('dd', '', value)])),
    ...(call.notes ?? []).map((note) => element('p', 'note', note)),
    ...(call.reply.length > 0 ? [block('Reply', call.reply.map(partView))] : []),
  ];
}

// facts returns the lines over a reply, as names and values.
export function facts(call) {
  const lines = [
    ['Model', `${call.model || 'not named'}, ${call.provider}`],
    ['Tokens', call.has_usage ? tokensText(call) : 'not known'],
  ];
  if (call.has_cost) lines.push(['Cost', `about ${formatUSD(call.cost_usd)} (${call.own_price ? 'at your price' : `list price, ${call.prices_from}`})`]);
  else if (call.has_usage) lines.push(['Cost', call.cost_note || 'not known']);
  if (call.stop_reason) lines.push(['Stop reason', call.stop_reason]);
  if (call.first_token_ms > 0) lines.push(['First token', `after ${formatDuration(call.first_token_ms)}`]);
  lines.push(['Format', call.format + (call.streamed ? ', streamed' : '')]);
  return lines;
}

function tokensText(call) {
  const count = (n) => n.toLocaleString('en');
  const input = [];
  if (call.cache_read_tokens > 0) input.push(`${count(call.cache_read_tokens)} from the cache`);
  if (call.cache_write_tokens > 0) input.push(`${count(call.cache_write_tokens)} written to it`);
  const inside = input.length > 0 ? ` (${input.join(', ')})` : '';
  const thinking = call.reasoning_tokens > 0 ? ` (${count(call.reasoning_tokens)} for thinking)` : '';
  return `${count(call.input_tokens)} in${inside}, ${count(call.output_tokens)} out${thinking}`;
}

// formatUSD has more digits for small amounts, as one call often costs less than
// a cent.
export function formatUSD(amount) {
  if (amount === 0) return '$0';
  if (amount < 0.0001) return 'less than $0.0001';
  return `$${amount.toLocaleString('en', amount < 1
    ? { minimumFractionDigits: 4, maximumFractionDigits: 4 }
    : { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

function roleName(role) {
  return { user: 'User', assistant: 'Assistant', system: 'System', developer: 'Developer', tool: 'Tool' }[role] ?? (role || 'Message');
}

// block is one part of the conversation: who, and what they said.
function block(title, content, number = '') {
  return element('section', 'turn', [
    element('h3', 'turn-head', [element('strong', '', title), number && ` ${number}`]),
    ...content,
  ]);
}

function toolsView(tools) {
  const summary = element('summary', '', shorten(tools.map(({ name }) => name).join(', '), 200));
  const list = tools.flatMap(({ name, description }) => [element('dt', '', name), element('dd', '', description)]);
  return element('details', 'fold', [summary, element('dl', 'pairs', list)]);
}

function partView(part) {
  const label = partLabel(part);
  const isData = part.kind === 'tool_call' || part.kind === 'tool_result';
  const content = isLong(part.text) ? fold(part.text, isData) : textView(part.text, isData);
  if (!label) return content;
  const made = element('div', 'turn-part', [element('p', 'turn-label', label)]);
  if (part.text) made.append(content);
  return made;
}

export function partLabel({ kind, name, id, text, failed }) {
  const named = name && id ? `${name} (${id})` : name || id;
  switch (kind) {
    case 'thinking': return text ? 'Thinking' : 'Thinking (the server does not show it)';
    case 'tool_call': return `Calls the tool ${named}`;
    case 'tool_result': return `${failed ? 'Error' : 'Result'} of the tool ${named}`;
    default: return '';
  }
}

// textView shows a text as it is, or JSON as a tree if isData is true.
function textView(text, isData) {
  const json = isData && /^\s*[{[]/.test(text) ? parseJSON(text) : null;
  return json ? jsonTree(json.value) : element('pre', 'text', text);
}

export function isLong(text) {
  if (text.length > longText) return true;
  let lines = 1;
  for (const character of text) if (character === '\n') lines++;
  return lines > longLines;
}

// fold shows the start of a long text. The rest is made when somebody opens it,
// as a conversation can have hundreds of them.
function fold(text, isData) {
  const size = formatSize(new TextEncoder().encode(text).length);
  const made = element('details', 'fold', [
    element('summary', '', [shorten(text, 200), element('span', 'dim', ` ${size}`)]),
  ]);
  made.addEventListener('toggle', () => made.append(textView(text, isData)), { once: true });
  return made;
}

function shorten(text, limit) {
  const line = text.slice(0, limit * 2).replace(/\s+/g, ' ').trim();
  return line.length > limit || text.length > limit * 2 ? `${line.slice(0, limit)}…` : line;
}

// ModelUsage knows the tokens and the cost of calls, and gets those it lacks from
// the server. The rows only say that something is such a call.
export class ModelUsage {
  constructor(onChange) {
    this.onChange = onChange;
    this.reset();
  }

  // reset is for a restart of trafficmcp, where the IDs start at 1 again.
  reset() {
    this.known = new Map(); // by ID; null for a call that the server has no more
    this.loading = false;
  }

  // load gets what is missing for these rows, and then calls onChange.
  async load(rows) {
    if (this.loading) return;
    const { known } = this; // reset puts another one in its place
    const missing = rows.filter(({ id }) => !known.has(id)).slice(-callsPerRequest).map(({ id }) => id);
    if (missing.length === 0) return;
    this.loading = true;
    try {
      const calls = await loadCalls(missing);
      for (const id of missing) known.set(id, null);
      for (const call of calls) known.set(call.id, call);
    } catch {
      return; // the next time that the Overview draws itself, it tries again
    } finally {
      if (known === this.known) this.loading = false;
    }
    if (known === this.known) this.onChange();
  }
}

// sumCalls adds up the calls of these rows, in total and by model. known is from
// ModelUsage. The most expensive model comes first.
export function sumCalls(rows, known) {
  const total = newSum('');
  const models = new Map();
  let loading = 0;
  for (const row of rows) {
    const call = known.get(row.id);
    if (call === undefined) loading++;
    if (!call) continue;
    const name = call.model || 'not named';
    if (!models.has(name)) models.set(name, newSum(name));
    for (const sum of [total, models.get(name)]) {
      sum.calls++;
      sum.input += call.input_tokens;
      sum.output += call.output_tokens;
      sum.cost += call.cost_usd;
      if (call.own_price) sum.own++;
      if (call.has_cost) sum.priced++;
      // An error has no tokens to pay for, so it is not missing in the sum.
      else if (call.has_usage || !(row.failed || row.status >= 400)) sum.unpriced++;
    }
  }
  const sorted = [...models.values()].sort((a, b) =>
    (b.cost - a.cost) || (b.input + b.output - a.input - a.output) || a.name.localeCompare(b.name));
  return { total, models: sorted, loading };
}

function newSum(name) {
  return { name, calls: 0, input: 0, output: 0, cost: 0, priced: 0, unpriced: 0, own: 0 };
}

// countText keeps a number of tokens short enough for its column.
export function countText(count) {
  return count.toLocaleString('en', count < 1_000_000 ? {} : { notation: 'compact', maximumFractionDigits: 1 });
}

// costText is the cost of a sum: "-" if no price is known at all.
export function costText(sum) {
  return sum.priced > 0 ? formatUSD(sum.cost) : '-';
}

// sumText is the sentence over the list of models.
export function sumText({ total, loading }) {
  const count = (n, word) => `${n.toLocaleString('en')} ${word}${n === 1 ? '' : 's'}`;
  let text = `${count(total.calls, 'call')}, ${count(total.input, 'token')} in and ${total.output.toLocaleString('en')} out`;
  if (total.priced > 0) {
    const mixed = total.own > 0 ? 'list prices and your own ones' : 'list prices';
    text += `, about ${formatUSD(total.cost)} at ${total.own === total.priced ? 'your own prices' : mixed}`;
  }
  text += '.';
  if (total.unpriced > 0) text += ` The cost of ${count(total.unpriced, 'call')} is not known.`;
  if (loading > 0) text += ` ${count(loading, 'more call')} still to count.`;
  return text;
}
