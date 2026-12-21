// The Overview: a summary of the requests that match the filter, in a time
// window. It answers "is anything broken?" first: one sentence, then the
// problems grouped by endpoint, the traffic over time, and the hosts.
//
// Everything is worked out in the page, from the rows that the table already
// holds, so it needs nothing more from the server.

import { element, formatDuration } from './dom.js';

const slices = 60; // columns of the timeline
const laneSlices = 30; // cells in the activity lane of a host
const shownGroups = 12;
const shownHosts = 12;

export class Overview {
  // onOpenGroup gets a problem group, to show its requests in the log.
  // onPickHost gets a host name, to narrow the filter to it.
  constructor({ onOpenGroup, onPickHost }) {
    const byID = (id) => document.getElementById(id);
    this.parts = {
      verdict: byID('verdict'),
      empty: byID('overview-empty'),
      body: byID('overview-body'),
      problems: byID('problems'),
      problemsNone: byID('problems-none'),
      problemsMore: byID('problems-more'),
      timeline: byID('timeline'),
      peak: byID('peak'),
      bucketSize: byID('bucket-size'),
      axisStart: byID('axis-start'),
      mix: byID('mix'),
      mixLegend: byID('mix-legend'),
      speed: byID('speed'),
      hosts: byID('hosts'),
      hostsMore: byID('hosts-more'),
    };
    this.onOpenGroup = onOpenGroup;
    this.onPickHost = onPickHost;
    this.windowMS = Number(localStorage.getItem('trafficmcp.window') ?? 300_000);
    this.allGroups = false;
    this.allHosts = false;
    this.rows = [];
    this.total = 0;
    this.filtered = false;
    this.timer = null;

    this.windowButtons = [...document.querySelectorAll('[data-window]')];
    for (const button of this.windowButtons) {
      button.addEventListener('click', () => {
        this.windowMS = Number(button.dataset.window);
        localStorage.setItem('trafficmcp.window', String(this.windowMS));
        this.render();
      });
    }
    this.parts.problemsMore.addEventListener('click', () => {
      this.allGroups = !this.allGroups;
      this.render();
    });
    this.parts.hostsMore.addEventListener('click', () => {
      this.allHosts = !this.allHosts;
      this.render();
    });
  }

  // update gets the rows that match the filter, and the count of all rows.
  update(rows, total, filtered) {
    this.rows = rows;
    this.total = total;
    this.filtered = filtered;
    this.planRender();
  }

  // While the Overview is on screen, it draws itself again every second: the
  // window moves on, and "8s ago" has to become "9s ago".
  start() {
    this.render();
    clearInterval(this.timer);
    this.timer = setInterval(() => this.render(), 1000);
  }

  stop() {
    clearInterval(this.timer);
    this.timer = null;
  }

  planRender() {
    if (this.timer === null || this.planned) return;
    this.planned = true;
    requestAnimationFrame(() => {
      this.planned = false;
      this.render();
    });
  }

  render() {
    for (const button of this.windowButtons) {
      button.setAttribute('aria-pressed', String(Number(button.dataset.window) === this.windowMS));
    }
    const nothingYet = this.total === 0;
    this.parts.empty.hidden = !nothingYet;
    this.parts.body.hidden = nothingYet;
    if (nothingYet) {
      this.parts.verdict.replaceChildren('Nothing captured yet.');
      return;
    }

    const now = Date.now();
    const stats = summarize(this.rows, this.windowMS, now);
    this.parts.verdict.replaceChildren(...verdict(stats, this.windowMS, this.filtered, now));
    this.renderProblems(stats, now);
    this.renderTimeline(stats);
    this.renderMix(stats);
    this.renderHosts(stats, now);
  }

  renderProblems(stats, now) {
    const groups = stats.groups;
    const shown = this.allGroups ? groups : groups.slice(0, shownGroups);
    this.parts.problems.replaceChildren(...shown.map((group) => {
      const button = element('button', 'problem', [
        element('span', group.failed ? 'status-failed' : `status-${Math.floor(group.status / 100)}xx`, group.label),
        element('span', '', group.method),
        element('span', 'endpoint', [group.host, element('span', 'dim', group.path)]),
        element('span', 'number', String(group.count)),
        element('span', 'number dim', ago(group.last, now)),
      ]);
      button.type = 'button';
      button.title = `Show these ${group.count} requests in the log, newest first selected`;
      button.setAttribute('aria-label',
        `${group.label} ${group.method} ${group.host}${group.path}, ${group.count} times, last ${ago(group.last, now)} ago`);
      button.addEventListener('click', () => this.onOpenGroup(group));
      return element('li', '', [button]);
    }));
    const none = groups.length === 0;
    this.parts.problemsNone.hidden = !none;
    if (none) {
      this.parts.problemsNone.textContent = stats.count === 0
        ? 'No requests in this window.'
        : `None. All ${stats.count.toLocaleString('en')} requests in this window got an answer below 400.`;
    }
    this.moreButton(this.parts.problemsMore, groups.length, shownGroups, this.allGroups, 'problems');
  }

  renderTimeline(stats) {
    const { buckets, bucketMS } = stats;
    const peak = Math.max(1, ...buckets.map((b) => b.total));
    this.parts.timeline.replaceChildren(...buckets.map((b) => {
      const column = element('span', 'slice', [
        bar('ok', b.total - b.client - b.server, peak),
        bar('client', b.client, peak),
        bar('server', b.server, peak),
      ]);
      column.title = `${clock(b.from)} to ${clock(b.from + bucketMS)}: ${b.total} requests` +
        (b.client + b.server > 0 ? `, ${b.client + b.server} went wrong` : '');
      return column;
    }));
    const wrong = stats.client + stats.server;
    this.parts.timeline.setAttribute('aria-label',
      `Requests over time: ${stats.count} in this window, ${wrong} went wrong. The busiest slice had ${peak}.`);
    this.parts.peak.textContent = `peak ${peak}`;
    this.parts.bucketSize.textContent = `one column = ${span(bucketMS)}`;
    this.parts.axisStart.textContent = this.windowMS ? `-${span(this.windowMS)}` : clock(stats.from);
  }

  renderMix(stats) {
    const parts = [
      ['2xx', stats.classes[2], 'mix-2xx'],
      ['3xx', stats.classes[3], 'mix-3xx'],
      ['4xx', stats.client, 'mix-4xx'],
      ['5xx', stats.classes[5], 'mix-5xx'],
      ['failed', stats.failed, 'mix-failed'],
    ];
    if (stats.classes[1] > 0) parts.unshift(['1xx', stats.classes[1], 'mix-3xx']);
    this.parts.mix.replaceChildren(...parts.filter(([, n]) => n > 0).map(([, n, kind]) => {
      const segment = element('span', kind);
      segment.style.setProperty('flex-grow', String(n));
      return segment;
    }));
    this.parts.mixLegend.replaceChildren(...parts.flatMap(([name, n, kind], i) => [
      i ? '   ' : '',
      element('span', n > 0 && kind !== 'mix-2xx' && kind !== 'mix-3xx' ? `legend ${kind}` : 'legend', [
        element('span', 'dim', `${name} `), String(n),
      ]),
    ]));

    if (!stats.slowest) {
      this.parts.speed.replaceChildren();
      return;
    }
    const slowest = stats.slowest;
    this.parts.speed.replaceChildren(
      element('span', 'dim', 'time '),
      `p50 ${formatDuration(stats.p50)}, p95 ${formatDuration(stats.p95)}`,
      element('span', 'dim', '; slowest '),
      `${formatDuration(slowest.duration_ms)} ${slowest.method} ${slowest.host}${pathOnly(slowest.path)}`,
    );
  }

  renderHosts(stats, now) {
    const hosts = stats.hosts;
    const shown = this.allHosts ? hosts : hosts.slice(0, shownHosts);
    this.parts.hosts.replaceChildren(...shown.map((host) => {
      const wrong = host.client + host.server;
      const lane = element('span', 'lane', host.lane.map((cell) => {
        const tick = element('span', cell.server ? 'tick server' : cell.client ? 'tick client' : cell.total ? 'tick ok' : 'tick');
        if (cell.total) tick.style.setProperty('--h', String(Math.max(0.25, cell.total / host.lanePeak)));
        return tick;
      }));
      const button = element('button', 'host', [
        element('span', 'host-name', host.name),
        element('span', 'number', String(host.count)),
        element('span', wrong ? `number ${host.server ? 'status-5xx' : 'status-4xx'}` : 'number dim', wrong ? String(wrong) : '0'),
        element('span', 'number', time(host.p50)),
        element('span', 'number', time(host.p95)),
        element('span', 'number dim', ago(host.last, now)),
        lane,
      ]);
      button.type = 'button';
      button.title = `Narrow the filter to host:${hostName(host.name)}`;
      button.setAttribute('aria-label',
        `${host.name}: ${host.count} requests, ${wrong} went wrong, p50 ${time(host.p50)}, last ${ago(host.last, now)} ago`);
      button.addEventListener('click', () => this.onPickHost(hostName(host.name)));
      return element('li', '', [button]);
    }));
    this.moreButton(this.parts.hostsMore, hosts.length, shownHosts, this.allHosts, 'hosts');
  }

  moreButton(button, count, limit, all, noun) {
    button.hidden = count <= limit;
    button.textContent = all ? `Show the first ${limit}` : `Show all ${count} ${noun}`;
  }
}

// summarize counts the rows of one window: by status, by time slice, by host,
// and the problem groups.
function summarize(rows, windowMS, now) {
  let from = windowMS ? now - windowMS : Infinity;
  if (!windowMS) {
    for (const row of rows) if (row.start_ms > 0 && row.start_ms < from) from = row.start_ms;
    if (from === Infinity) from = now - 60_000;
    from = Math.min(from, now - 60_000);
  }
  const bucketMS = Math.ceil((now - from) / slices);
  const buckets = Array.from({ length: slices }, (_, i) => ({ from: from + i * bucketMS, total: 0, client: 0, server: 0 }));

  const stats = {
    from, bucketMS, buckets, count: 0, client: 0, server: 0, failed: 0,
    classes: [0, 0, 0, 0, 0, 0], groups: [], hosts: [], durations: [], slowest: null, newest: 0,
  };
  const groups = new Map();
  const hosts = new Map();
  const laneMS = (now - from) / laneSlices;

  for (const row of rows) {
    const known = row.start_ms > 0;
    if (known && row.start_ms > stats.newest) stats.newest = row.start_ms;
    if (windowMS && (!known || row.start_ms < from)) continue;
    if (row.tunnel_reason) continue; // a tunnel has no status to count

    stats.count++;
    const kind = row.failed || row.status >= 500 ? 'server' : row.status >= 400 ? 'client' : 'ok';
    if (row.failed) stats.failed++;
    else stats.classes[Math.min(5, Math.floor(row.status / 100))]++;
    if (kind === 'server') stats.server++;
    if (kind === 'client') stats.client++;
    if (!row.failed) {
      stats.durations.push(row.duration_ms);
      if (!stats.slowest || row.duration_ms > stats.slowest.duration_ms) stats.slowest = row;
    }

    if (known) {
      const b = buckets[Math.min(slices - 1, Math.max(0, Math.floor((row.start_ms - from) / bucketMS)))];
      b.total++;
      if (kind !== 'ok') b[kind]++;
    }

    let host = hosts.get(row.host);
    if (!host) {
      host = {
        name: row.host, count: 0, client: 0, server: 0, last: 0, durations: [],
        lane: Array.from({ length: laneSlices }, () => ({ total: 0, client: 0, server: 0 })),
      };
      hosts.set(row.host, host);
    }
    host.count++;
    if (kind !== 'ok') host[kind]++;
    if (!row.failed) host.durations.push(row.duration_ms);
    if (known) {
      host.last = Math.max(host.last, row.start_ms);
      const cell = host.lane[Math.min(laneSlices - 1, Math.max(0, Math.floor((row.start_ms - from) / laneMS)))];
      cell.total++;
      if (kind !== 'ok') cell[kind]++;
    }

    if (kind === 'ok') continue;
    const path = endpoint(row.path);
    const label = row.failed ? (row.status ? `${row.status} failed` : 'failed') : String(row.status);
    const key = `${label} ${row.method} ${row.host}${path}`;
    let group = groups.get(key);
    if (!group) {
      group = {
        label, status: row.status, failed: row.failed, method: row.method, host: row.host, path,
        count: 0, first: Infinity, last: 0, newestID: 0, severe: kind === 'server',
      };
      groups.set(key, group);
    }
    group.count++;
    if (known) {
      group.first = Math.min(group.first, row.start_ms);
      group.last = Math.max(group.last, row.start_ms);
    }
    group.newestID = Math.max(group.newestID, row.id);
  }

  // Server errors and failures come before client errors; then the latest.
  stats.groups = [...groups.values()].sort((a, b) =>
    (b.severe - a.severe) || (b.last - a.last) || (b.newestID - a.newestID));
  // The hosts with something wrong come first, then the busiest.
  stats.hosts = [...hosts.values()].sort((a, b) =>
    (b.server - a.server) || (b.client - a.client) || (b.count - a.count) || a.name.localeCompare(b.name));
  for (const host of stats.hosts) {
    host.durations.sort((a, b) => a - b);
    host.p50 = percentile(host.durations, 0.5);
    host.p95 = percentile(host.durations, 0.95);
    host.lanePeak = Math.max(1, ...host.lane.map((c) => c.total));
  }
  stats.durations.sort((a, b) => a - b);
  stats.p50 = percentile(stats.durations, 0.5);
  stats.p95 = percentile(stats.durations, 0.95);
  return stats;
}

// verdict is the first sentence: how many requests, and what went wrong.
function verdict(stats, windowMS, filtered, now) {
  const when = windowMS ? `Last ${span(windowMS)}` : 'Everything captured';
  const scope = filtered ? `${when}, matching the filter: ` : `${when}: `;
  if (stats.count === 0) {
    const newest = stats.newest ? ` The newest request is ${ago(stats.newest, now)} old.` : '';
    return [scope, 'no requests.', newest];
  }
  const out = [scope, element('strong', '', `${stats.count.toLocaleString('en')} ${plural(stats.count, 'request')}`)];
  const wrong = stats.client + stats.server;
  if (wrong === 0) {
    out.push(', ', element('strong', '', 'nothing went wrong'), '.');
    return out;
  }
  const percent = Math.round((wrong / stats.count) * 100);
  out.push(`; ${wrong.toLocaleString('en')} went wrong (${percent || '<1'}%): `);
  const parts = [];
  if (stats.failed) parts.push(element('strong', 'status-failed', `${stats.failed} failed`));
  const fiveXX = stats.server - stats.failed;
  if (fiveXX) parts.push(element('strong', 'status-5xx', `${fiveXX} ${plural(fiveXX, 'server error')}`));
  if (stats.client) parts.push(element('strong', 'status-4xx', `${stats.client} ${plural(stats.client, 'client error')}`));
  parts.forEach((part, i) => out.push(i === 0 ? '' : i === parts.length - 1 ? ' and ' : ', ', part));
  const latest = stats.groups.reduce((max, g) => Math.max(max, g.last), 0);
  out.push(latest ? `. The latest ${ago(latest, now)} ago.` : '.');
  return out;
}

function bar(kind, count, peak) {
  const part = element('span', `bar ${kind}`);
  part.style.setProperty('--h', String(count / peak));
  return part;
}

// endpoint is a path without its query, with IDs replaced by ":id", so that
// /users/41 and /users/42 count as one endpoint.
function endpoint(path) {
  return pathOnly(path).split('/').map((part) =>
    /^\d+$|^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$|^[0-9a-f]{16,}$/i.test(part) ? ':id' : part,
  ).join('/');
}

function pathOnly(path) {
  return path.replace(/[?#].*$/, '');
}

// hostName drops the port, because the filter compares names only.
export function hostName(host) {
  if (host.startsWith('[')) return host.slice(1, host.indexOf(']'));
  return host.replace(/:\d+$/, '');
}

// groupFilter is the filter that shows the requests of a problem group.
export function groupFilter(group) {
  const terms = [`host:${hostName(group.host)}`, `method:${group.method}`];
  terms.push(group.failed ? 'error' : `status:${group.status}`);
  const literal = group.path.split('/:id')[0];
  if (literal && literal !== '/' && !/\s/.test(literal)) terms.push(literal);
  return terms.join(' ');
}

function percentile(sorted, p) {
  if (sorted.length === 0) return null; // nothing got an answer
  return sorted[Math.min(sorted.length - 1, Math.floor(p * sorted.length))];
}

// time writes a duration, or "-" when there is none to write.
function time(ms) {
  return ms === null ? '-' : formatDuration(ms);
}

function plural(n, word) {
  return n === 1 ? word : `${word}s`;
}

// ago writes how long ago a moment was: 8s, 4m, 2h, 3d.
function ago(ms, now) {
  if (!ms) return '-';
  const seconds = Math.max(0, Math.round((now - ms) / 1000));
  if (seconds < 60) return `${seconds}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`;
  return `${Math.floor(seconds / 86400)}d`;
}

function span(ms) {
  if (ms < 60_000) return `${Math.round(ms / 1000)}s`;
  if (ms < 3_600_000) return `${Math.round(ms / 60_000)} min`;
  return `${Math.round(ms / 3_600_000)} h`;
}

function clock(ms) {
  return new Date(ms).toLocaleTimeString('en-GB', { hour12: false });
}
