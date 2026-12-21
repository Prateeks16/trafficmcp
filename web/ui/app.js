// The start of the UI: it connects the filter box, the table, the detail pane
// and the stream of new requests.

import { exportHAR, importHAR, loadRows, openStream } from './api.js';
import { Detail } from './detail.js';
import { Overview, groupFilter } from './overview.js';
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
  return 'HAR export ready.';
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
});
const table = new Table(tableBox, byID('rows'), (id) => detail.show(id), showSpan);

// showSpan writes, below the table, which requests are in view: "#120–160 of
// 1,204".
function showSpan(view) {
  const span = byID('span');
  if (!view) {
    span.textContent = '';
    return;
  }
  const count = view.count.toLocaleString('en');
  span.textContent = view.first === view.last
    ? `#${view.first.id} of ${count}`
    : `#${view.first.id}–${view.last.id} of ${count}`;
}

// The two views: the Overview of what went wrong, and the Log of every request.
const overview = new Overview({
  async onOpenGroup(group) {
    filterBox.value = groupFilter(group);
    showView('log');
    await reload();
    table.reveal(group.newestID);
  },
  onPickHost(host) {
    const others = filterBox.value.split(/\s+/).filter((term) => term && !/^host:/i.test(term));
    filterBox.value = [...others, `host:${host}`].join(' ');
    reload();
  },
});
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
  localStorage.setItem('trafficmcp.view', view);
  if (view === 'overview') {
    overview.start();
  } else {
    overview.stop();
    table.planRender(); // its size may have changed while it was hidden
  }
}

function updateOverview() {
  overview.update(table.rows, total, filterBox.value.trim() !== '');
}

let total = 0; // all requests, whether they match the filter or not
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
  try {
    list = await loadRows(filter, signal);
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
  total = list.total;
  table.replace(list.rows);
  showCount();
  updateOverview();
  stream?.close();
  stream = openStream({
    filter,
    lastID: list.lastID,
    onHello(run) {
      showConnection(true);
      if (run !== list.run) startOver();
    },
    onRow(row) {
      total++;
      if (row.match) table.append(row);
      showCount();
      updateOverview();
    },
    onLost(forGood) {
      showConnection(false);
      if (forGood) retryLater();
    },
  });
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
    ? 'No request matches this filter. Press Esc to clear it.'
    : 'Nothing captured yet. Send the traffic of a program through the proxy. ' +
      'Its address is in the terminal where trafficmcp runs; by default it is 127.0.0.1:8888, as in:';
  byID('empty-example').hidden = total > 0;
}

function showConnection(connected) {
  const output = byID('connection');
  output.textContent = connected ? 'live' : 'not connected, retrying';
  output.className = connected ? 'live' : 'lost';
}

// Wait for a short pause in typing, or each letter would load all rows.
let typingTimer;
filterBox.addEventListener('input', () => {
  clearTimeout(typingTimer);
  typingTimer = setTimeout(reload, 150);
});

function clearFilter() {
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
  const inDetail = detailPane.contains(event.target);
  const inLog = document.body.dataset.view === 'log';
  if (event.target instanceof HTMLButtonElement && !inDetail && event.key === 'Enter') return;

  if (event.key === '/' && !inFilter) {
    filterBox.focus();
    filterBox.select();
  } else if (event.key === 'Escape' && inDetail) {
    tableBox.focus();
  } else if (event.key === 'Escape') {
    clearFilter();
  } else if ((event.key === 'o' || event.key === 'l') && !inFilter) {
    showView(event.key === 'o' ? 'overview' : 'log');
  } else if (event.key === 'Enter' && inFilter && inLog) {
    tableBox.focus();
  } else if (event.key === 'Enter' && inLog && !inFilter && !inDetail && detail.isOpen()) {
    detail.focus();
  } else if (event.key === 'ArrowDown' && inLog && !inFilter && !inDetail) {
    table.move(1);
  } else if (event.key === 'ArrowUp' && inLog && !inFilter && !inDetail) {
    table.move(-1);
  } else {
    return; // not our key, so let the browser handle it
  }
  event.preventDefault();
});

showView(localStorage.getItem('trafficmcp.view') === 'log' ? 'log' : 'overview');
reload();
