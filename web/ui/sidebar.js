// The sidebar: every host as a folder, with its endpoints inside. It counts all
// captured requests, whatever the filter says, so that it stays a stable map of
// the traffic while the filter changes.

import { element, methodClass, methodShort } from './dom.js';
import { endpoint, sameScope } from './scope.js';

const shownHosts = 300;
const shownEndpoints = 100; // in each host
const pause = 250; // milliseconds between two renders, at least

// The hosts of the developer's own machine come first, and start open.
const localHost = /^(localhost|127(\.\d+){3}|\[::1\]|.+\.(local|localhost|test))(:\d+)?$/i;

export class Sidebar {
  // onPick gets a scope, or null for all requests.
  constructor(root, onPick) {
    this.root = root;
    this.onPick = onPick;
    this.find = root.querySelector('#find');
    this.all = root.querySelector('#all-requests');
    this.allCount = root.querySelector('#all-count');
    this.tree = root.querySelector('#tree');
    this.none = root.querySelector('#tree-none');
    this.scope = null;
    this.timer = null;
    this.reset([], 0, null);

    this.all.addEventListener('click', () => this.onPick(null));
    this.find.addEventListener('input', () => this.render());
    this.find.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && this.find.value !== '') {
        this.find.value = '';
        this.render();
        event.stopPropagation(); // or it would clear the filter too
      }
    });
    root.addEventListener('keydown', (event) => this.moveFocus(event));
    root.addEventListener('focusin', (event) => {
      if (event.target.matches('.tree-item')) this.markTabStop(event.target);
    });
  }

  // reset starts again with these rows. run is the run of trafficmcp that they
  // are from, and lastID the newest session they include.
  reset(rows, lastID, run) {
    const open = new Map([...(this.hosts?.values() ?? [])].map((host) => [host.name, host.open]));
    this.hosts = new Map();
    this.count = 0;
    this.lastID = lastID;
    this.run = run;
    this.unfinished = new Map(); // rows whose end is not known yet, by ID
    for (const row of rows) this.tally(row);
    for (const host of this.hosts.values()) host.open = open.get(host.name) ?? host.open;
    this.render();
  }

  // add counts a row that has just arrived. The stream can send one twice.
  add(row) {
    if (row.id <= this.lastID) return;
    this.lastID = row.id;
    this.tally(row);
    this.renderSoon();
  }

  // finish counts a row again that has waited at a breakpoint, now that its end
  // is known. The user can also have changed where it goes.
  finish(row) {
    const old = this.unfinished.get(row.id);
    if (!old || row.unfinished) return;
    this.unfinished.delete(row.id);
    this.untally(old);
    this.tally(row);
    this.renderSoon();
  }

  renderSoon() {
    this.timer ??= setTimeout(() => {
      this.timer = null;
      this.render();
    }, pause);
  }

  // untally takes an unfinished row back. It has no status, so it is only in the
  // counts of requests.
  untally(row) {
    this.count--;
    const host = this.hosts.get(row.host);
    const key = `${row.method} ${endpoint(row.path)}`;
    host.endpoints.get(key).count--;
    if (host.endpoints.get(key).count === 0) host.endpoints.delete(key);
    if (--host.count === 0) this.hosts.delete(row.host);
  }

  tally(row) {
    this.count++;
    if (row.unfinished) this.unfinished.set(row.id, row);
    let host = this.hosts.get(row.host);
    if (!host) {
      const local = localHost.test(row.host);
      host = { name: row.host, local, open: local, count: 0, client: 0, server: 0, endpoints: new Map() };
      this.hosts.set(row.host, host);
    }
    const path = endpoint(row.path);
    const key = `${row.method} ${path}`;
    let target = host.endpoints.get(key);
    if (!target) {
      target = { method: row.method, path, count: 0, client: 0, server: 0 };
      host.endpoints.set(key, target);
    }
    for (const each of [host, target]) {
      each.count++;
      if (row.unfinished) continue;
      if (row.failed || row.status >= 500) each.server++;
      else if (row.status >= 400) each.client++;
    }
  }

  setScope(scope) {
    this.scope = scope;
    this.render();
  }

  render() {
    const wanted = this.find.value.trim().toLowerCase();
    const found = [];
    for (const host of this.hosts.values()) {
      const hostMatches = host.name.toLowerCase().includes(wanted);
      const endpoints = [...host.endpoints.values()].filter((each) =>
        hostMatches || each.path.toLowerCase().includes(wanted));
      if (hostMatches || endpoints.length > 0) {
        found.push({ host, endpoints, open: host.open || (wanted !== '' && !hostMatches) });
      }
    }
    // The order never depends on the traffic, so nothing moves under the mouse
    // except to make room for something new.
    found.sort((a, b) => (b.host.local - a.host.local) || compare(a.host.name, b.host.name));

    this.allCount.textContent = this.count.toLocaleString('en');
    markCurrent(this.all, this.scope === null);
    place(this.tree, found.slice(0, shownHosts).map((each) => this.folder(each)));
    const left = found.length - shownHosts;
    this.none.hidden = found.length > 0 && left <= 0;
    this.none.textContent = left > 0
      ? `${left} more hosts. Find one by its name.`
      : wanted ? 'No host or path contains this text.' : 'Hosts appear here as requests come in.';
    if (!this.root.querySelector('.tree-item[tabindex="0"]')) this.markTabStop(this.all);
  }

  // folder makes the elements of a host once, and brings them up to date after.
  folder({ host, endpoints, open }) {
    if (!host.item) {
      host.twist = element('button', 'twist');
      host.twist.type = 'button';
      host.twist.tabIndex = -1; // with the keyboard, Left and Right do this
      host.twist.setAttribute('aria-label', `Endpoints of ${host.name}`);
      host.twist.addEventListener('click', () => this.toggle(host));
      host.button = itemButton([element('span', 'tree-name', host.name)]);
      host.button.addEventListener('click', () => {
        const scope = { host: host.name };
        if (sameScope(this.scope, scope)) {
          this.toggle(host);
          return;
        }
        host.open = true;
        this.onPick(scope);
      });
      host.button.host = host;
      host.list = element('ul', 'endpoints');
      host.item = element('li', 'folder', [element('div', 'folder-row', [host.twist, host.button]), host.list]);
    }
    writeCounts(host.button, host, host.name);
    markCurrent(host.button, sameScope(this.scope, { host: host.name }));
    host.twist.setAttribute('aria-expanded', String(open));
    host.list.hidden = !open;
    if (open) {
      endpoints.sort((a, b) => compare(a.path, b.path) || compare(a.method, b.method));
      const items = endpoints.slice(0, shownEndpoints).map((each) => this.endpoint(host, each));
      if (endpoints.length > shownEndpoints) {
        items.push(element('li', 'quiet', `${endpoints.length - shownEndpoints} more. Find one by its path.`));
      }
      place(host.list, items);
    }
    return host.item;
  }

  endpoint(host, target) {
    const scope = { host: host.name, method: target.method, path: target.path };
    const name = target.path || 'tunnel';
    if (!target.item) {
      target.button = itemButton([
        element('span', `method ${methodClass(target.method)}`, methodShort(target.method)),
        element('span', 'tree-path', name),
      ]);
      target.button.addEventListener('click', () => this.onPick(scope));
      target.button.host = host;
      target.item = element('li', '', [target.button]);
    }
    writeCounts(target.button, target, `${target.method} ${name}`);
    markCurrent(target.button, sameScope(this.scope, scope));
    return target.item;
  }

  toggle(host) {
    host.open = !host.open;
    this.render();
  }

  // moveFocus goes through the tree with the arrow keys. Right opens a host, and
  // Left closes it, or goes from an endpoint up to its host.
  moveFocus(event) {
    const from = event.target;
    if (!from.matches('.tree-item, #find')) return;
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (step) {
      const items = [this.find, ...this.root.querySelectorAll('.tree-item')].filter((each) => each.offsetParent);
      items[items.indexOf(from) + step]?.focus();
    } else if (event.key === 'ArrowRight' && from.host?.button === from) {
      if (!from.host.open) this.toggle(from.host);
    } else if (event.key === 'ArrowLeft' && from.host) {
      if (from.host.button !== from) from.host.button.focus();
      else if (from.host.open) this.toggle(from.host);
    } else {
      return;
    }
    event.preventDefault();
    event.stopPropagation(); // or the table would move its selection
  }

  // The Tab key stops once in the tree, not at every item.
  markTabStop(item) {
    for (const old of this.root.querySelectorAll('.tree-item[tabindex="0"]')) old.tabIndex = -1;
    item.tabIndex = 0;
  }
}

function itemButton(parts) {
  const button = element('button', 'tree-item', [
    ...parts, element('span', 'mark'), element('span', 'tree-count'),
  ]);
  button.type = 'button';
  button.tabIndex = -1;
  return button;
}

// writeCounts brings the numbers up to date. The mark is a disc for server
// errors and failures, and a ring for client errors, so it does not depend on
// colour alone.
function writeCounts(button, { count, client, server }, name) {
  const wrong = client + server;
  button.querySelector('.tree-count').textContent = count.toLocaleString('en');
  button.querySelector('.mark').className = `mark ${server ? 'server' : client ? 'client' : ''}`;
  button.title = `${name}\n${count} ${count === 1 ? 'request' : 'requests'}` + (wrong ? `, ${wrong} went wrong` : '');
}

function markCurrent(button, current) {
  if (current) button.setAttribute('aria-current', 'true');
  else button.removeAttribute('aria-current');
}

// place puts the elements into the list in this order, and moves only those
// that are in the wrong place: a moved element would lose its focus.
function place(list, items) {
  const wanted = new Set(items);
  for (const old of [...list.children]) if (!wanted.has(old)) old.remove();
  items.forEach((item, i) => {
    if (list.children[i] !== item) list.insertBefore(item, list.children[i] ?? null);
  });
}

function compare(a, b) {
  return a < b ? -1 : a > b ? 1 : 0;
}
