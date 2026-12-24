// The start of the UI: it connects the sidebar, the filter box, the table, the
// detail pane and the stream of new requests.

import { exportHAR, importHAR, loadRows, openStream } from './api.js';
import { Detail } from './detail.js';
import { Overview } from './overview.js';
import { inScope, scopeText } from './scope.js';
import { Sidebar } from './sidebar.js';
import { Table } from './table.js';

const byID = (id) => document.getElementById(id);
const filterBox = byID('filter');
const filterError = byID('filter-error');
const tableBox = byID('table');
const detailPane = byID('detail');
const exportButton = byID('export-har');
const importButton = byID('import-har');
const filePicker = byID('har-file');

exportButton.addEventListener('click', () => runHAR(exportButton, 'Exporting HAR…', async () => {
  await exportHAR(filterBox.value);
  // The export knows the filter only, so say it when the page shows less.
  return scope
    ? `HAR export ready. It has every request that matches the filter, not only ${scopeText(scope)}.`
    : 'HAR export ready.';
}));
importButton.addEventListener('click', () => filePicker.click());
filePicker.addEventListener('change', () => {
  const file = filePicker.files[0];
  filePicker.value = '';
  if (!file) return;
  runHAR(importButton, 'Importing HAR…', async () => {
    const { imported, skipped, first_skip_reason: reason } = await importHAR(file);
    await reload();
    const note = reason ? ` (${reason})` : '';
    return `Imported ${imported} entries, skipped ${skipped}${note}.`;
  });
});

let messageTimer;
async function runHAR(button, progress, action) {
  const message = byID('har-message');
  clearTimeout(messageTimer);
  message.textContent = progress;
  message.hidden = false;
  button.disabled = true;
  try {
    message.textContent = await action();
  } catch (error) {
    message.textContent = error.message;
  } finally {
    button.disabled = false;
    // Long enough to read, then out of the way.
    messageTimer = setTimeout(() => { message.hidden = true; }, 6000);
  }
}

const detail = new Detail(detailPane, () => {
  table.clearSelection();
  tableBox.focus();
}, (changed) => {
  const row = matching.find((each) => each.id === changed.id);
  if (!row?.open) return;
  // The stream sent the row when the connection opened. It sends it only once.
  Object.assign(row, {
    open: changed.websocket.open, response_size: changed.response_size, duration_ms: changed.duration_ms,
  });
  table.update(row);
});
const table = new Table(tableBox, byID('rows'), async (id) => {
  // The pane takes its room from the table, and may cover the row just picked.
  if (await detail.show(id)) table.showSelected();
}, showSpan);

// showSpan writes, at the bottom of the page, which requests are in view:
// "In view: #120 to #160".
function showSpan(view) {
  const span = byID('span');
  if (!view) {
    span.textContent = '';
    return;
  }
  span.textContent = view.first === view.last
    ? `In view: #${view.first.id}`
    : `In view: #${view.first.id} to #${view.last.id}`;
}

// The two views: the Overview of what went wrong, and the Log of every request.
const overview = new Overview({
  onOpenGroup({ host, method, path, label }) {
    openInLog({ host, method, path, label });
  },
  onPickHost(host) {
    setScope({ host });
  },
});

// An endpoint opens in the Log. A host, or all requests, only changes what the
// open view shows.
const sidebar = new Sidebar(byID('sidebar'), (picked) => {
  if (picked?.path === undefined) setScope(picked);
  else openInLog(picked);
  if (narrow.matches) showSidebar(false); // it covers the page there
});

// Narrow windows have no room for the sidebar, so there it lies over the page,
// and starts closed.
const narrow = matchMedia('(max-width: 900px)');
const sidebarButton = byID('toggle-sidebar');
sidebarButton.addEventListener('click', () => toggleSidebar());
narrow.addEventListener('change', () => showSidebar(!narrow.matches && wantsSidebar()));
document.querySelector('.content').addEventListener('pointerdown', () => {
  if (narrow.matches) showSidebar(false);
});

function wantsSidebar() {
  return localStorage.getItem('trafficmcp.sidebar') !== 'closed';
}

function showSidebar(open) {
  byID('sidebar').hidden = !open;
  sidebarButton.setAttribute('aria-expanded', String(open));
}

function toggleSidebar() {
  const open = byID('sidebar').hidden;
  if (!narrow.matches) localStorage.setItem('trafficmcp.sidebar', open ? 'open' : 'closed');
  showSidebar(open);
}

// The rows that match the filter, and the scope that narrows them further. The
// table has the rows that pass both.
let matching = [];
let scope = null;

function setScope(next) {
  scope = next;
  byID('scope').hidden = scope === null;
  byID('scope-text').textContent = scope ? scopeText(scope) : '';
  byID('scope-text').title = scope ? scopeText(scope) : '';
  sidebar.setScope(scope);
  showRows();
}
byID('scope-clear').addEventListener('click', () => {
  setScope(null);
  filterBox.focus();
});

function openInLog(next) {
  showView('log');
  setScope(next);
  table.selectNewest();
}

function showRows() {
  table.replace(matching.filter((row) => inScope(row, scope)));
  showCount();
  updateOverview();
}

const viewTabs = [...document.querySelectorAll('.views [role=tab]')];
for (const tab of viewTabs) tab.addEventListener('click', () => showView(tab.dataset.view));
// In a tab list, the arrow keys move between the tabs.
document.querySelector('.views').addEventListener('keydown', (event) => {
  const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
  if (!step) return;
  const current = viewTabs.findIndex((tab) => tab.dataset.view === document.body.dataset.view);
  const next = viewTabs[(current + step + viewTabs.length) % viewTabs.length];
  showView(next.dataset.view);
  next.focus();
  event.preventDefault();
});

function showView(view) {
  document.body.dataset.view = view;
  for (const tab of viewTabs) {
    const selected = tab.dataset.view === view;
    tab.setAttribute('aria-selected', String(selected));
    tab.tabIndex = selected ? 0 : -1;
  }
  byID('overview').hidden = view !== 'overview';
  byID('log').hidden = view !== 'log';
  byID('span').hidden = view !== 'log';
  localStorage.setItem('trafficmcp.view', view);
  if (view === 'overview') {
    overview.start();
  } else {
    overview.stop();
    table.planRender(); // its size may have changed while it was hidden
  }
}

function updateOverview() {
  overview.update(table.rows, total, updated);
}

let total = 0; // all requests, whether they match the filter or not
let updated = 0; // when the page last got something: all rows, or a new one
let stream = null;
let loading = null; // stops the loading that is under way

// reload gets the rows for the text in the filter box, and follows the stream
// from there. Until that has worked, the old rows stay, and stay up to date.
async function reload() {
  clearTimeout(retryTimer);
  loading?.abort();
  loading = new AbortController();
  const { signal } = loading;
  const filter = filterBox.value;

  let list;
  let all;
  try {
    list = await loadRows(filter, signal);
    // The sidebar counts every request, so it needs the ones that the filter
    // leaves out too. After the first time, the stream brings them.
    if (filter.trim() === '') all = list;
    else if (sidebar.run !== list.run) all = await loadRows('', signal);
  } catch (error) {
    if (signal.aborted) return; // a newer reload has taken over
    if (error.status === 400) {
      showFilterError(error.message);
    } else {
      showConnection(false);
      retryLater();
    }
    return;
  }

  showFilterError('');
  updated = Date.now();
  total = list.total;
  matching = list.rows;
  showRows();
  if (all) sidebar.reset(all.rows, all.lastID, all.run);
  stream?.close();
  stream = openStream({
    filter,
    lastID: Math.min(list.lastID, sidebar.lastID),
    onHello(run) {
      showConnection(true);
      if (run !== list.run) startOver();
    },
    onRow(row) {
      sidebar.add(row);
      if (row.id <= list.lastID) return; // sent again for the sidebar only
      updated = Date.now();
      total++;
      if (row.match) {
        matching.push(row);
        if (inScope(row, scope)) table.append(row);
      }
      showCount();
      updateOverview();
    },
    onLost(forGood) {
      showConnection(false);
      if (forGood) retryLater();
    },
  });
}

// New requests arrive by themselves. Refresh is for when you want to be sure.
const refreshButton = byID('refresh');
const calm = matchMedia('(prefers-reduced-motion: reduce)');
refreshButton.addEventListener('click', refresh);

function refresh() {
  if (!calm.matches) {
    refreshButton.firstElementChild.animate(
      [{ transform: 'none' }, { transform: 'rotate(360deg)' }], { duration: 450, easing: 'ease-out' });
  }
  reload();
}

// startOver is for a restart of trafficmcp: its memory is empty, and its IDs
// start at 1 again.
function startOver() {
  stream.close();
  detail.hide();
  table.reset();
  reload();
}

let retryTimer;
function retryLater() {
  clearTimeout(retryTimer);
  retryTimer = setTimeout(reload, 2000);
}

function showFilterError(message) {
  filterError.textContent = message;
  filterError.hidden = message === '';
  filterBox.setAttribute('aria-invalid', message !== '');
}

function showCount() {
  const shown = table.rows.length;
  byID('count').textContent = `${shown.toLocaleString('en')} of ${total.toLocaleString('en')}`;
  byID('empty').hidden = shown > 0;
  byID('empty-text').textContent = total > 0
    ? `No request ${scope ? `of ${scopeText(scope)} ` : ''}matches this filter. Press Esc to show all requests.`
    : 'Nothing captured yet. Send the traffic of a program through the proxy. ' +
      'Its address is in the terminal where trafficmcp runs; by default it is 127.0.0.1:8888, as in:';
  byID('empty-example').hidden = total > 0;
}

function showConnection(connected) {
  const output = byID('connection');
  output.textContent = connected ? 'Live' : 'Not connected, retrying';
  output.className = connected ? 'live' : 'lost';
}

// Wait for a short pause in typing, or each letter would load all rows.
let typingTimer;
filterBox.addEventListener('input', () => {
  clearTimeout(typingTimer);
  typingTimer = setTimeout(reload, 150);
});

function showAll() {
  if (scope) setScope(null);
  if (filterBox.value === '') return;
  filterBox.value = '';
  clearTimeout(typingTimer);
  reload();
}

// Keys for the whole page. In the detail pane, the arrow keys and Enter keep
// their usual meaning, so that they can scroll and press buttons.
document.addEventListener('keydown', (event) => {
  if (event.ctrlKey || event.metaKey || event.altKey) return;
  const inFilter = event.target === filterBox;
  const inText = event.target instanceof HTMLInputElement;
  const inDetail = detailPane.contains(event.target);
  const inLog = document.body.dataset.view === 'log';
  if (event.target instanceof HTMLButtonElement && !inDetail && event.key === 'Enter') return;

  if (event.key === '/' && !inText) {
    filterBox.focus();
    filterBox.select();
  } else if (event.key === 'Escape' && inDetail) {
    tableBox.focus();
  } else if (event.key === 'Escape') {
    showAll();
  } else if ((event.key === 'o' || event.key === 'l') && !inText) {
    showView(event.key === 'o' ? 'overview' : 'log');
  } else if (event.key === 's' && !inText) {
    toggleSidebar();
  } else if (event.key === 'r' && !inText) {
    refresh();
  } else if (event.key === 'Enter' && inFilter && inLog) {
    tableBox.focus();
  } else if (event.key === 'Enter' && inLog && !inText && !inDetail && detail.isOpen()) {
    detail.focus();
  } else if (event.key === 'ArrowDown' && inLog && !inText && !inDetail) {
    table.move(1);
  } else if (event.key === 'ArrowUp' && inLog && !inText && !inDetail) {
    table.move(-1);
  } else {
    return; // not our key, so let the browser handle it
  }
  event.preventDefault();
});

showSidebar(!narrow.matches && wantsSidebar());
showView(localStorage.getItem('trafficmcp.view') === 'log' ? 'log' : 'overview');
reload();
