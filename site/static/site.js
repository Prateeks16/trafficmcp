// The tabs with the install commands, and a Copy button for every command.
'use strict';

const tabs = [...document.querySelectorAll('[role="tab"]')];

function open(tab) {
  for (const each of tabs) {
    const chosen = each === tab;
    each.setAttribute('aria-selected', String(chosen));
    each.tabIndex = chosen ? 0 : -1;
    document.getElementById(each.getAttribute('aria-controls')).hidden = !chosen;
  }
}

for (const [i, tab] of tabs.entries()) {
  tab.addEventListener('click', () => open(tab));
  tab.addEventListener('keydown', (event) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const next = tabs[(i + step + tabs.length) % tabs.length];
    open(next);
    next.focus();
  });
}
if (tabs.length > 0) {
  open(document.getElementById(/Windows/.test(navigator.userAgent) ? 'tab-scoop' : 'tab-brew'));
}

// In a narrow window, the list of headings would push the text away.
const toc = document.querySelector('.toc');
if (toc && matchMedia('(max-width: 900px)').matches) toc.open = false;

// Screen readers say what happened.
const said = document.createElement('p');
said.setAttribute('role', 'status');
said.className = 'skip';
document.body.append(said);

for (const pre of document.querySelectorAll('.install pre, .steps pre, .prose pre')) {
  if (!navigator.clipboard) break;
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'copy';
  button.textContent = 'Copy';
  const command = pre.querySelector('code').textContent.trimEnd();
  button.setAttribute('aria-label', `Copy ${command.split('\n')[0]}`);
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(command);
      button.textContent = 'Copied';
    } catch {
      button.textContent = 'Not copied';
    }
    said.textContent = button.textContent;
    setTimeout(() => { button.textContent = 'Copy'; said.textContent = ''; }, 1500);
  });
  const frame = document.createElement('div');
  frame.className = 'command';
  pre.replaceWith(frame);
  frame.append(pre, button);
}
