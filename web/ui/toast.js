// The short messages at the bottom of the page. Some of them have an Undo, so
// that nothing here ever has to ask "are you sure?".

const box = document.getElementById('toast');
const message = document.getElementById('toast-text');
const undoButton = document.getElementById('toast-undo');

let timer;
let undo = null;
let returning = null; // the toast that comes back after any other

// showToast shows a text until it is replaced, or for a while: long enough to
// read it, and longer if there is something to undo. button is for something
// that is not quite an undo. A toast that returns is there until its button is
// pressed: it leads to something that would be lost without it.
export function showToast(text, options = {}) {
  const { onUndo = null, button = 'Undo', stays = false, returns = false } = options;
  if (returns) returning = { text, options };
  clearTimeout(timer);
  undo = onUndo;
  message.textContent = text;
  undoButton.hidden = undo === null;
  undoButton.textContent = button;
  undoButton.title = `${button} (Ctrl+Z)`;
  box.hidden = false;
  if (!stays && !returns) timer = setTimeout(close, undo ? 20_000 : 7000);
}

function close() {
  // Nobody should lose the button while they are about to press it.
  if (box.matches(':hover, :focus-within')) {
    timer = setTimeout(close, 2000);
    return;
  }
  hide();
}

// hideToast takes away a message that no longer fits, such as a question that has
// been answered.
export function hideToast() {
  if (!box.hidden) hide();
}

function hide() {
  clearTimeout(timer);
  box.hidden = true;
  undo = null;
  if (returning) showToast(returning.text, returning.options);
}

function runUndo() {
  const action = undo;
  if (action === returning?.options.onUndo) returning = null;
  hide();
  action?.();
}

// endReturning takes the toast that returns away for good.
export function endReturning() {
  if (!returning) return;
  const isInView = undo === returning.options.onUndo;
  returning = null;
  if (isInView) hide();
}

undoButton.addEventListener('click', runUndo);
// In a text field, these keys undo the typing.
document.addEventListener('keydown', (event) => {
  if (!undo || event.key.toLowerCase() !== 'z' || event.shiftKey || !(event.ctrlKey || event.metaKey)) return;
  if (event.target.closest('input, textarea')) return;
  event.preventDefault();
  runUndo();
});
