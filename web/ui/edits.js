// What the user has written for exchanges that wait at breakpoints. A wait can end
// without them, and their text must not be gone then. Nothing in here touches the
// page, so web/testdata can test it alone.
//
// An edit is { draft, answering, states }. draft is what waited, as the server
// describes it. states has what MessageFields.state returns for each form that was
// in view: "message" for the request or response itself, and "answer" for an
// answer in place of the request. answering says which of them is in view.

export const formOf = (answering) => (answering ? 'answer' : 'message');

// hasText reports whether the user would miss anything of this edit.
export function hasText({ states }) {
  return Object.values(states).some((state) => state.changed);
}

export class Edits {
  constructor() {
    this.all = new Map();
  }

  // keep remembers an edit until take, in place of an older one.
  keep(edit) {
    if (edit.answering || hasText(edit)) this.all.set(keyOf(edit.draft), edit);
    else this.all.delete(keyOf(edit.draft));
  }

  take(draft) {
    const edit = this.all.get(keyOf(draft));
    this.all.delete(keyOf(draft));
    return edit;
  }

  // takeLost returns the edits whose exchange went on without them. waits has the
  // parts that wait now, by ID.
  takeLost(waits) {
    const gone = [...this.all.values()].filter(({ draft }) => waits.get(draft.id) !== draft.part);
    for (const { draft } of gone) this.take(draft);
    return gone.filter(hasText);
  }

  clear() {
    this.all.clear();
  }
}

function keyOf({ id, part }) {
  return `${id} ${part}`;
}

// lostText says that edits came too late.
export function lostText(edits) {
  if (edits.length > 1) return `${edits.length} exchanges went on without your changes.`;
  const [{ draft }] = edits;
  return `The ${draft.part} of #${draft.id} went on without your changes.`;
}

// asNewRequest turns an edit that came too late into a state for the composer.
// captured is the draft of the request that went out instead. If the body was not
// edited, it is the captured one.
export function asNewRequest({ values, kept }, captured) {
  const state = { kind: 'request', values, kept: null };
  if (kept === null) return state;
  return { ...state, values: { ...values, body: captured.body ?? '' }, kept: captured.kept ?? null };
}
