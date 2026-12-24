// Turns a rule into the values of the form in the Rules view, and back. Nothing
// in here touches the page, so web/testdata can test it alone.
//
// The form writes headers as lines, "Name: value", and shows only the fields
// that belong to the kind of the rule.

// kindOf says in one word what a rule does.
export function kindOf(actions) {
  const { mock, map_local: file, block, map_remote: remote, pause } = actions;
  if (mock) return 'mock';
  if (file) return 'file';
  if (block) return 'block';
  if (remote) return 'remote';
  return pause && !changes.some((name) => actions[name]?.length) ? 'pause' : 'change';
}

const changes = [
  'set_request_headers', 'remove_request_headers', 'replace_in_request',
  'set_response_headers', 'remove_response_headers', 'replace_in_response',
];

// valuesOf returns what the form shows for a rule. The names are those of its
// inputs, which are named after the fields of the JSON.
export function valuesOf(rule) {
  const { match = {}, actions = {} } = rule;
  const { mock, map_local: file } = actions;
  return {
    name: rule.name ?? '',
    'match.host': match.host ?? '',
    path_kind: match.path_regex ? 'regex' : 'glob',
    'match.path': match.path_regex ?? match.path ?? '',
    'match.method': match.method ?? '',
    'match.header': match.header ?? '',
    'match.header_contains': match.header_contains ?? '',
    'match.status': match.status ?? '',
    kind: kindOf(actions),
    'actions.mock.status': String(mock?.status ?? 200),
    'actions.mock.headers': headerLines(mock?.headers),
    'actions.mock.body': mock?.body ?? '',
    'actions.map_local.file': file?.file ?? '',
    'actions.map_local.status': String(file?.status ?? 200),
    'actions.map_local.headers': headerLines(file?.headers),
    'actions.map_remote': actions.map_remote ?? '',
    'actions.set_request_headers': headerLines(actions.set_request_headers),
    'actions.remove_request_headers': (actions.remove_request_headers ?? []).join('\n'),
    'actions.set_response_headers': headerLines(actions.set_response_headers),
    'actions.remove_response_headers': (actions.remove_response_headers ?? []).join('\n'),
    'actions.pause.at': actions.pause?.at ?? '',
    'actions.pause.limit_seconds': String(actions.pause?.limit_seconds ?? 300),
    'actions.delay_ms': String(actions.delay_ms ?? 0),
    // These two are lists, and not inputs with one text.
    'actions.replace_in_request': actions.replace_in_request ?? [],
    'actions.replace_in_response': actions.replace_in_response ?? [],
  };
}

// ruleOf makes the rule for these values. It throws a FieldError if something
// cannot be read; the server finds all other mistakes. binary is a body that is
// not text, in base64. The form cannot show it, only keep it.
export function ruleOf(values, { off = false, binary = null } = {}) {
  const match = {
    host: values['match.host'],
    [values.path_kind === 'regex' ? 'path_regex' : 'path']: values['match.path'],
    method: values['match.method'],
    header: values['match.header'],
    header_contains: values['match.header_contains'],
  };
  const actions = { delay_ms: numberIn(values, 'actions.delay_ms') };
  switch (values.kind) {
    case 'mock':
      actions.mock = {
        status: numberIn(values, 'actions.mock.status'),
        headers: headersFrom(values, 'actions.mock.headers'),
        ...(binary ? { body_base64: binary } : { body: values['actions.mock.body'] }),
      };
      break;
    case 'file':
      actions.map_local = {
        file: values['actions.map_local.file'].trim(),
        status: numberIn(values, 'actions.map_local.status'),
        headers: headersFrom(values, 'actions.map_local.headers'),
      };
      break;
    case 'block':
      actions.block = true;
      break;
    case 'remote':
      actions.map_remote = values['actions.map_remote'].trim();
      if (!actions.map_remote) throw new FieldError('actions.map_remote', 'the address is missing');
      addChanges(actions, values);
      addPause(actions, values);
      break;
    case 'pause':
      match.status = values['match.status'];
      addPause(actions, values);
      if (!actions.pause) throw new FieldError('actions.pause.at', 'choose what stops');
      break;
    default:
      // Only here is there an answer of a server whose status could match.
      match.status = values['match.status'];
      addChanges(actions, values);
      addPause(actions, values);
  }
  return { name: values.name, off, match, actions };
}

function addChanges(actions, values) {
  actions.set_request_headers = headersFrom(values, 'actions.set_request_headers');
  actions.remove_request_headers = linesOf(values['actions.remove_request_headers']);
  actions.replace_in_request = values['actions.replace_in_request'];
  actions.set_response_headers = headersFrom(values, 'actions.set_response_headers');
  actions.remove_response_headers = linesOf(values['actions.remove_response_headers']);
  actions.replace_in_response = values['actions.replace_in_response'];
}

function addPause(actions, values) {
  if (values['actions.pause.at'] === '') return;
  actions.pause = {
    at: values['actions.pause.at'],
    limit_seconds: numberIn(values, 'actions.pause.limit_seconds'),
  };
}

// FieldError says which input is wrong, just like an error of the server.
export class FieldError extends Error {
  constructor(field, message) {
    super(message);
    this.field = field;
  }
}

export function headerLines(headers = []) {
  return headers.map(({ name, value }) => `${name}: ${value}`).join('\n');
}

function linesOf(text) {
  return text.split('\n').map((line) => line.trim()).filter(Boolean);
}

export function headersFrom(values, field) {
  return linesOf(values[field]).map((line) => {
    const colon = line.indexOf(':');
    if (colon < 1) throw new FieldError(field, `write "${line}" as Name: value`);
    return { name: line.slice(0, colon).trim(), value: line.slice(colon + 1).trim() };
  });
}

function numberIn(values, field) {
  const text = values[field].trim();
  if (!/^\d{1,9}$/.test(text)) throw new FieldError(field, 'write a whole number');
  return Number(text);
}
