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

export function jsonTree(value) {
  return element('div', 'json', [node([], value, 0)]);
}

// node shows one value. label is what stands in front of it, such as its key.
function node(label, value, depth) {
  if (value === null || typeof value !== 'object' || value instanceof ExactNumber) {
    return element('div', 'json-leaf', [...label, leaf(value)]);
  }

  const isArray = Array.isArray(value);
  const entries = isArray ? value : Object.entries(value);
  const summary = element('summary', '', [...label, preview(entries.length, isArray)]);
  const details = element('details', '', [summary]);

  // Make the children only when someone looks at them.
  let filled = false;
  const fill = () => {
    if (filled) return;
    filled = true;
    const children = element('div', 'json-children');
    addPage(children, entries, isArray, 0, depth + 1);
    details.append(children);
  };
  details.addEventListener('toggle', () => details.open && fill());
  if (depth === 0 || (entries.length <= openLimit && depth < openDepth)) {
    fill();
    details.open = true;
  }
  return details;
}

// addPage adds the entries from start on, and a button if there are even more.
function addPage(children, entries, isArray, start, depth) {
  const end = Math.min(start + pageSize, entries.length);
  for (let i = start; i < end; i++) {
    const [key, value] = isArray ? [i, entries[i]] : entries[i];
    const name = isArray
      ? element('span', 'json-index', key)
      : element('span', 'json-key', JSON.stringify(key));
    children.append(node([name, ': '], value, depth));
  }
  if (end === entries.length) return;

  const left = entries.length - end;
  const more = element('button', 'json-more', `Show ${Math.min(pageSize, left)} more of ${left}`);
  more.type = 'button';
  more.addEventListener('click', () => {
    more.remove();
    addPage(children, entries, isArray, end, depth);
  });
  children.append(more);
}

function preview(count, isArray) {
  const text = isArray
    ? `[${count} ${count === 1 ? 'item' : 'items'}]`
    : `{${count} ${count === 1 ? 'key' : 'keys'}}`;
  return element('span', 'json-preview', text);
}

function leaf(value) {
  if (value instanceof ExactNumber) return element('span', 'json-number', value.source);
  if (value === null) return element('span', 'json-null', 'null');
  // stringify adds the quotes, and shows a line break in a string as \n.
  return element('span', `json-${typeof value}`, JSON.stringify(value));
}
