// The short messages at the bottom of the page. Some of them have an Undo, so
// that nothing here ever has to ask "are you sure?".

const box = document.getElementById('toast');
const message = document.getElementById('toast-text');
const undoButton = document.getElementById('toast-undo');

let timer;
let undo = null;

// showToast shows a text until it is replaced, or for a while: long enough to
// read it, and longer if there is something to undo. button is for something
// that is not quite an undo.
export function showToast(text, { onUndo = null, button = 'Undo', stays = false } = {}) {
  clearTimeout(timer);
  undo = onUndo;
  message.textContent = text;
  undoButton.hidden = undo === null;
  undoButton.textContent = button;
  undoButton.title = `${button} (Ctrl+Z)`;
  box.hidden = false;
  if (!stays) timer = setTimeout(close, undo ? 20_000 : 7000);
}

function close() {
  // Nobody should lose the button while they are about to press it.
  if (box.matches(':hover, :focus-within')) {
    timer = setTimeout(close, 2000);
    return;
  }
  box.hidden = true;
  undo = null;
}

function runUndo() {
  const action = undo;
  undo = null;
  box.hidden = true;
  action?.();
}

undoButton.addEventListener('click', runUndo);
// In a text field, these keys undo the typing.
document.addEventListener('keydown', (event) => {
  if (!undo || event.key.toLowerCase() !== 'z' || event.shiftKey || !(event.ctrlKey || event.metaKey)) return;
  if (event.target.closest('input, textarea')) return;
  event.preventDefault();
  runUndo();
});
