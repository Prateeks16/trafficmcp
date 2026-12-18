// Shows one body: JSON as a tree, other text as it is, and binary data only as
// a description with a link to download it.

import { rawBodyAddress } from './api.js';
import { element, formatSize } from './dom.js';
import { jsonTree, parseJSON } from './json-tree.js';

// The choice of the user stays when they go to another request.
let showRaw = false;

// bodyView returns the elements for a body from the detail of a session. part is
// "request" or "response".
export function bodyView(id, part, body) {
  if (body.size === 0) return [element('p', 'note', `The ${part} has no body.`)];

  const download = element('a', '', 'Download raw');
  download.href = rawBodyAddress(id, part);
  download.title = 'The bytes exactly as they were captured';
  const bar = element('div', 'body-bar', [element('span', '', describe(body)), download]);
  const content = element('div');

  const json = parseJSONBody(body);
  if (json || (body.is_text && body.encoding)) {
    // Here the body as captured is not the same as what we show.
    const toggle = element('button', '', 'Raw');
    toggle.type = 'button';
    toggle.title = 'Show the body as it was captured';
    const update = () => {
      toggle.setAttribute('aria-pressed', showRaw);
      content.replaceChildren(showRaw ? rawView(body) : decodedView(body, json));
    };
    toggle.addEventListener('click', () => {
      showRaw = !showRaw;
      update();
    });
    download.before(toggle);
    update();
  } else if (body.is_text) {
    content.append(decodedView(body, null));
  }
  return [bar, ...warnings(body), content];
}

function describe(body) {
  const size = formatSize(body.size);
  if (!body.is_text) return `binary, ${body.media_type}, ${size}`;
  if (!body.encoding) return `${body.media_type}, ${size}`;
  return `${body.media_type}, ${formatSize(body.text_size)} (${size} with ${body.encoding})`;
}

function warnings(body) {
  const texts = [];
  if (body.captured < body.size) {
    texts.push(`Only the first ${formatSize(body.captured)} of ${formatSize(body.size)} were captured.`);
  }
  if (body.truncated) {
    texts.push(`This is the first 1 MB of ${formatSize(body.text_size)}. Download the body to see all of it.`);
  }
  return texts.map((text) => element('p', 'note warning', text));
}

// parseJSONBody goes by the text and not by the type, since many servers send
// JSON as text/plain. It returns null for anything but an object or array.
function parseJSONBody(body) {
  return /^\s*[{[]/.test(body.text) ? parseJSON(body.text) : null;
}

function decodedView(body, json) {
  return json ? jsonTree(json.value) : element('pre', 'text', body.text);
}

function rawView(body) {
  if (body.encoding) {
    return element('p', 'note', `As captured, this body is binary (${body.encoding}). Use "Download raw" to get it.`);
  }
  return element('pre', 'text', body.text);
}
