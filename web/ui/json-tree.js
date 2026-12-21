// Shows JSON as a tree, where each object and array can be opened and closed.

import { element } from './dom.js';

// An object or array with more entries than this starts closed.
const openLimit = 20;

// Below this level, everything starts closed. Otherwise a body made of thousands
// of brackets inside each other would open all the way down.
const openDepth = 4;

// So many entries are shown at once. A button adds the next ones.
const pageSize = 100;

// ExactNumber is a number as it was written. JavaScript would change some: it
// reads 12345678901234567890 as 12345678901234567000, and 1.0 as 1. In a tool
// for debugging, a wrong ID would be worse than none.
class ExactNumber {
  constructor(source) {
    this.source = source;
  }
}

// parseJSON returns {value}, or null if the text is not valid JSON.
export function parseJSON(text) {
  try {
    const value = JSON.parse(text, (_key, parsed, context) => {
      // Older browsers do not pass a context. They show the changed number.
      if (typeof parsed === 'number' && context?.source && context.source !== String(parsed)) {
        return new ExactNumber(context.source);
      }
      return parsed;
    });
    return { value };
  } catch {
    return null;
  }
}

// jsonTree shows a value as formatted JSON. Each line has the number that it has
// when everything is open, so closing something does not change the others.
export function jsonTree(value) {
  const sizes = new Map(); // how many lines each object and array takes
  const lines = countLines(value, sizes);
  const tree = element('div', 'json', [node([], value, 0, 1, sizes)]);
  tree.style.setProperty('--digits', String(lines).length);
  return tree;
}

// isBranch tells objects and arrays with content from everything that fits on
// one line.
function isBranch(value) {
  return value !== null && typeof value === 'object' && !(value instanceof ExactNumber) &&
    Object.keys(value).length > 0;
}

function countLines(value, sizes) {
  if (!isBranch(value)) return 1;
  let lines = 2; // the two brackets
  for (const child of Object.values(value)) lines += countLines(child, sizes);
  sizes.set(value, lines);
  return lines;
}

function numbered(made, line) {
  made.dataset.line = line;
  return made;
}

// node shows one value. label is what stands in front of it, such as its key,
// and line the number of its first line.
function node(label, value, depth, line, sizes) {
  if (!isBranch(value)) return numbered(element('div', 'json-leaf', [...label, leaf(value)]), line);

  const isArray = Array.isArray(value);
  const entries = isArray ? value : Object.entries(value);
  const [opening, closing] = isArray ? ['[', ']'] : ['{', '}'];
  const summary = numbered(element('summary', '', [
    ...label, opening, element('span', 'json-preview', ` ${countOf(entries.length, isArray)} ${closing}`),
  ]), line);
  const details = element('details', '', [summary]);

  // Make the children only when someone looks at them.
  let filled = false;
  const fill = () => {
    if (filled) return;
    filled = true;
    const children = element('div', 'json-children');
    addPage(children, entries, isArray, 0, depth + 1, line + 1, sizes);
    details.append(children, numbered(element('div', 'json-end', closing), line + sizes.get(value) - 1));
  };
  details.addEventListener('toggle', () => details.open && fill());
  if (depth === 0 || (entries.length <= openLimit && depth < openDepth)) {
    fill();
    details.open = true;
  }
  return details;
}

// addPage adds the entries from start on, and a button if there are even more.
function addPage(children, entries, isArray, start, depth, line, sizes) {
  const end = Math.min(start + pageSize, entries.length);
  for (let i = start; i < end; i++) {
    const [key, value] = isArray ? [i, entries[i]] : entries[i];
    // The place in an array is not part of the JSON, only a help to find it.
    const label = isArray
      ? [element('span', 'json-index', key)]
      : [element('span', 'json-key', JSON.stringify(key)), ': '];
    children.append(node(label, value, depth, line, sizes));
    line += sizes.get(value) ?? 1;
  }
  if (end === entries.length) return;

  const left = entries.length - end;
  const more = element('button', 'json-more', `Show ${Math.min(pageSize, left)} more of ${left}`);
  more.type = 'button';
  more.addEventListener('click', () => {
    more.remove();
    addPage(children, entries, isArray, end, depth, line, sizes);
  });
  children.append(more);
}

// countOf is what a closed object or array says about its content.
function countOf(count, isArray) {
  return `${count} ${isArray ? 'item' : 'key'}${count === 1 ? '' : 's'}`;
}

function leaf(value) {
  if (value instanceof ExactNumber) return element('span', 'json-number', value.source);
  if (value === null) return element('span', 'json-null', 'null');
  if (typeof value === 'object') return element('span', 'json-null', Array.isArray(value) ? '[]' : '{}');
  // stringify adds the quotes, and shows a line break in a string as \n.
  return element('span', `json-${typeof value}`, JSON.stringify(value));
}
