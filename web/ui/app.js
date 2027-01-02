// The start of the UI: it connects the sidebar, the filter box, the table, the
// detail pane and the stream of new requests.

import { continueAll, exportFile, importFile, loadMock, loadRow, loadRows, openStream } from './api.js';
import { choose } from './compare-view.js';
import { Compare } from './compare.js';
import { Composer } from './composer.js';
import { Detail } from './detail.js';
import { changedParts } from './message-form.js';
import { Network } from './network.js';
import { Overview } from './overview.js';
import { Rules } from './rules.js';
import { inScope, scopeText } from './scope.js';
import { Sidebar } from './sidebar.js';
import { Table } from './table.js';
import { hideToast, showToast } from './toast.js';
import { Waiting } from './waiting.js';

const byID = (id) => document.getElementById(id);
const filterBox = byID('filter');
const filterError = byID('filter-error');
const tableBox = byID('table');
const detailPane = byID('detail');
const exportButton = byID('export-file');
const exportMenu = byID('export-menu');
const importButton = byID('import-file');
const filePicker = byID('archive-file');

for (const format of ['har', 'saz']) {
  byID(`export-${format}`).addEventListener('click', () => {
    exportMenu.hidePopover();
    const name = format.toUpperCase();
    runFile(exportButton, `Exporting ${name}…`, async () => {
      await exportFile(format, filterBox.value);
      // The export knows the filter only, so say it when the page shows less.
      return scope
        ? `${name} export ready. It has every request that matches the filter, not only ${scopeText(scope)}.`
        : `${name} export ready.`;
    });
  });
}
importButton.addEventListener('click', () => filePicker.click());
filePicker.addEventListener('change', () => {
  const file = filePicker.files[0];
  filePicker.value = '';
  if (!file) return;
  runFile(importButton, `Importing ${file.name}…`, async () => {
    const { imported, skipped, first_skip_reason: reason } = await importFile(file);
    await reload();
    const note = reason ? ` (${reason})` : '';
    return `Imported ${imported} entries, skipped ${skipped}${note}.`;
  });
});

async function runFile(button, progress, action) {
  showToast(progress, { stays: true });
  button.disabled = true;
  try {
    showToast(await action());
  } catch (error) {
    showToast(error.message);
  } finally {
    button.disabled = false;
  }
}

const detail = new Detail(detailPane, { onClose() {
  table.clearSelection();
  tableBox.focus();
}, onUpdate(changed) {
  const row = matching.find((each) => each.id === changed.id);
  if (!row?.open) return;
  // The stream sent the row when the connection opened. It sends it only once.
  Object.assign(row, {
    open: changed.websocket.open, response_size: changed.response_size, duration_ms: changed.duration_ms,
  });
  table.update(row);
}, async onMock(id) {
  rules.edit(await loadMock(id)); // already filled in, so Save is all that is left
}, onEdit: (id) => composer.edit(id) });
const table = new Table(tableBox, byID('rows'), async (id) => {
  composer.close();
  // The pane takes its room from the table, and may cover the row just picked.
  if (await showExchange(id)) table.showSelected();
}, showSpan, comparePair);

// showExchange opens what belongs to a row: the form if it waits, or else the
// details. It returns true if there was no pane before.
async function showExchange(id) {
  compare.hide();
  const opened = !detail.isOpen() && !waiting.isOpen();
  if (waits.get(id)) {
    if (await waiting.show(id)) {
      if (waiting.isOpen()) detail.hide(true);
      return opened;
    }
  }
  waiting.hide();
  await detail.show(id);
  return opened;
}

// The composer has the place of the details while it is open.
const composer = new Composer(byID('composer'), {
  onOpen() {
    showView('log');
    compare.hide();
    waiting.hide();
    detail.hide(true);
  },
  async onClose() {
    if (table.selectedID !== null) await showExchange(table.selectedID);
    if (document.activeElement === document.body) tableBox.focus();
  },
  async onSent(id) {
    table.mark(id);
    await detail.showWithOriginal(id);
    table.showSelected();
    detail.focus();
  },
});
// The comparison has that place too. The first request is picked with C or with the
// button in the details, and the second one in the same way. Ctrl and a click on
// another row does both at once.
const compare = new Compare(byID('compare'), {
  async onClose() {
    if (table.selectedID !== null) await showExchange(table.selectedID);
    tableBox.focus();
  },
});
const compareButton = byID('compare-this');
compareButton.addEventListener('click', () => pickToCompare());
let firstToCompare = null; // an ID, while the second one is missing

function pickToCompare() {
  const { first, pair } = choose(firstToCompare, table.selectedID);
  setFirstToCompare(first);
  if (pair) {
    comparePair(...pair);
  } else if (first !== null) {
    showToast(`Now select the request to compare #${first} with, and press C or Compare again.`, {
      onUndo: () => setFirstToCompare(null), button: 'Cancel', stays: true,
    });
  } else {
    hideToast();
  }
}

function setFirstToCompare(id) {
  firstToCompare = id;
  compareButton.textContent = id === null ? 'Compare' : `Compare with #${id}`;
}

async function comparePair(a, b) {
  if (a === b) return;
  setFirstToCompare(null);
  hideToast();
  try {
    if (!await compare.show(a, b)) return;
  } catch (error) {
    showToast(`Not possible: ${error.message}.`);
    return;
  }
  composer.close({ quiet: true });
  waiting.hide();
  detail.hide(true);
}

byID('new-request').addEventListener('click', () => composer.openNew());

// Breakpoints. waits has the exchanges whose end is not known yet, by ID: with the
// part that waits, or "" while they go on. known is what the rows here say.
let waits = new Map();
const known = new Map();
const waiting = new Waiting(byID('waiting'), {
  async onGone(id, part) {
    // The stream says it too, a moment later. Or it was faster, and the next part
    // waits already.
    if (waits.get(id) === part) waits.set(id, '');
    showPausedNotice();
    if (table.selectedID === id) await showExchange(id);
    if (document.activeElement === document.body) tableBox.focus();
  },
  onShowLost(id) {
    showView('log');
    composer.close({ quiet: true });
    detail.hide(true);
    table.mark(id);
  },
  onRescue: (id, state) => composer.rescue(id, state),
  async onClose() {
    if (table.selectedID !== null) await showExchange(table.selectedID);
    if (document.activeElement === document.body) tableBox.focus();
  },
});
byID('show-paused').addEventListener('click', () => {
  const [id] = [...waits].find(([, part]) => part !== '') ?? [];
  if (id === undefined) return;
  showView('log');
  if (!table.rows.some((row) => row.id === id)) showAll(); // the filter hides it
  composer.close();
  table.mark(id);
  showExchange(id).then(() => {
    table.showSelected();
    waiting.focus();
  });
});
byID('continue-all').addEventListener('click', async () => {
  try {
    const { continued } = await continueAll();
    showToast(continued === 1 ? '1 exchange goes on.' : `${continued} exchanges go on.`);
  } catch (error) {
    showToast(error.message);
  }
  if (document.activeElement === document.body) tableBox.focus();
});

function showPausedNotice() {
  const count = [...waits.values()].filter(Boolean).length;
  const text = count === 1 ? '1 exchange waits at a breakpoint' : `${count} exchanges wait at a breakpoint`;
  if (byID('paused-count').textContent !== text) byID('paused-count').textContent = text;
  byID('paused-notice').hidden = count === 0;
  document.title = count > 0 ? `(${count}) trafficmcp` : 'trafficmcp';
  showNoticeBar();
}

// followPaused brings the rows up to date whose exchanges have stopped, gone on
// or finished. The stream sends each row only once.
async function followPaused(list) {
  waits = new Map(list.map(({ id, part }) => [id, part]));
  waiting.forget(waits);
  showPausedNotice();
  // Text that came too late stays in view until the user puts it away.
  const canShow = () => !composer.isOpen() && !compare.isOpen() && !waiting.isEnded();
  await Promise.all(changedParts(known, waits).map(async (id) => {
    const row = await loadRow(id, filterBox.value).catch(() => undefined);
    if (row === undefined) return; // the connection is lost, and the next list tries again
    noteUnfinished(id, row);
    replaceRow(id, row);
    if (row) sidebar.finish(row);
    if (id === table.selectedID && canShow() && !(row?.waits && waiting.isOpen())) showExchange(id);
  }));
  // A row can be here, and be selected, a moment before the list names it.
  const id = table.selectedID;
  if (waits.get(id) && !waiting.isOpen() && canShow()) showExchange(id);
}

function noteUnfinished(id, row) {
  if (row?.unfinished) known.set(id, row.waits ?? '');
  else known.delete(id);
}

// replaceRow puts a newer version of a row in its place. It can match the filter
// now, or no longer. row is null if it is gone.
function replaceRow(id, row) {
  const index = matching.findIndex((each) => each.id >= id);
  const found = matching[index]?.id === id;
  if (found && row?.match) {
    matching[index] = row;
    if (inScope(row, scope) && table.rows.some((each) => each.id === id)) {
      table.update(row);
      updateOverview();
      return;
    }
  } else if (found) {
    matching.splice(index, 1);
  } else if (row?.match) {
    matching.splice(index < 0 ? matching.length : index, 0, row);
  } else {
    return;
  }
  showRows();
}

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

// The three views: the Overview of what went wrong, the Log of every request, and
// the Rules that change them.
const rules = new Rules(byID('rules'), () => showView('rules'));
byID('show-rules').addEventListener('click', () => {
  showView('rules');
  byID('new-rule').focus(); // the button that was pressed may be far away now
});

// showNotice says at all times that rules change the traffic, and that agents
// may make some.
function showNotice({ active, agents_may_write: agentsMayWrite }) {
  byID('rules-notice').hidden = active === 0;
  byID('rules-count').textContent = active === 1 ? '1 rule changes traffic' : `${active} rules change traffic`;
  byID('agents-notice').hidden = !agentsMayWrite;
  showNoticeBar();
}

function showNoticeBar() {
  byID('notice').hidden = [...byID('notice').children].every((each) => each.hidden);
}

const network = new Network(byID('network'), byID('network-notice'), showNoticeBar);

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
  if (picked?.path !== undefined) {
    openInLog(picked);
  } else {
    if (currentView() === 'rules') showView('log'); // rules have no hosts to pick
    setScope(picked);
  }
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
  const current = viewTabs.findIndex((tab) => tab.dataset.view === currentView());
  const next = viewTabs[(current + step + viewTabs.length) % viewTabs.length];
  showView(next.dataset.view);
  next.focus();
  event.preventDefault();
});

function currentView() {
  return document.body.dataset.view;
}

function showView(view) {
  document.body.dataset.view = view;
  for (const tab of viewTabs) {
    const selected = tab.dataset.view === view;
    tab.setAttribute('aria-selected', String(selected));
    tab.tabIndex = selected ? 0 : -1;
  }
  byID('overview').hidden = view !== 'overview';
  byID('log').hidden = view !== 'log';
  byID('rules').hidden = view !== 'rules';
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
  known.clear();
  for (const row of all?.rows ?? list.rows) noteUnfinished(row.id, row);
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
      noteUnfinished(row.id, row);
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
    onRules(state) {
      showNotice(state);
      rules.load();
    },
    onNetwork: (state) => network.show(state),
    onPaused: followPaused,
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
  composer.close();
  compare.hide();
  setFirstToCompare(null);
  waiting.reset();
  detail.hide();
  table.reset();
  overview.reset();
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
    : 'Nothing captured yet. To try it with a made-up shop, run "trafficmcp example' +
      (location.host === '127.0.0.1:8889' || location.host === 'localhost:8889' ? '' : ` -api ${location.host}`) + '" in a terminal. ' +
      'Or send the traffic of a program through the proxy. ' +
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

const views = { o: 'overview', l: 'log', u: 'rules' }; // by their keys

// Keys for the whole page. In the detail pane, the arrow keys and Enter keep
// their usual meaning, so that they can scroll and press buttons.
document.addEventListener('keydown', (event) => {
  if (event.ctrlKey || event.metaKey || event.altKey) return;
  if (exportMenu.matches(':popover-open')) return; // the browser handles its keys
  const inFilter = event.target === filterBox;
  const inText = event.target.matches('input, textarea, select');
  const inDetail = detailPane.contains(event.target);
  const inCompare = byID('compare').contains(event.target);
  const inComposer = event.target.closest('.composer') !== null;
  const inLog = currentView() === 'log';
  if (event.target instanceof HTMLButtonElement && !inDetail && event.key === 'Enter') return;
  if (inComposer && event.key !== 'Escape' && !event.target.matches('button')) return; // the keys are text here

  if (event.key === '/' && !inText) {
    if (currentView() === 'rules') showView('log'); // there is no filter
    filterBox.focus();
    filterBox.select();
  } else if (event.key === 'Escape' && inLog && composer.isOpen()) {
    composer.close();
  } else if (event.key === 'Escape' && inLog && compare.isOpen()) {
    compare.close();
  } else if (event.key === 'Escape' && inComposer) {
    tableBox.focus(); // what waits stays as it is, with the edits
  } else if (event.key === 'Escape' && inDetail) {
    tableBox.focus();
  } else if (event.key === 'Escape' && currentView() === 'rules') {
    if (rules.editor.isOpen()) rules.editor.close();
  } else if (event.key === 'Escape') {
    showAll();
  } else if (views[event.key] && !inText) {
    showView(views[event.key]);
  } else if (event.key === 'n' && !inText) {
    composer.openNew();
  } else if (event.key === 'c' && !inText && inLog) {
    pickToCompare();
  } else if (event.key === 's' && !inText) {
    toggleSidebar();
  } else if (event.key === 'r' && !inText) {
    refresh();
  } else if (event.key === 'Enter' && inFilter && inLog) {
    tableBox.focus();
  } else if (event.key === 'Enter' && inLog && !inText && !inDetail && !inCompare && detail.isOpen()) {
    detail.focus();
  } else if (event.key === 'Enter' && inLog && !inText && !inComposer && waiting.isOpen()) {
    waiting.fields.focus();
  } else if (event.key === 'ArrowDown' && inLog && !inText && !inDetail && !inCompare) {
    table.move(1);
  } else if (event.key === 'ArrowUp' && inLog && !inText && !inDetail && !inCompare) {
    table.move(-1);
  } else {
    return; // not our key, so let the browser handle it
  }
  event.preventDefault();
});

showSidebar(!narrow.matches && wantsSidebar());
showView(Object.values(views).find((view) => view === localStorage.getItem('trafficmcp.view')) ?? 'overview');
reload();
