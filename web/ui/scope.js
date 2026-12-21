// A scope narrows the page to one host, one endpoint, or one kind of problem,
// picked with the mouse in the sidebar or the Overview. It comes on top of the
// text in the filter box, which stays as the user wrote it. The filter language
// ignores ports; a scope does not, so that localhost:3000 and localhost:4010
// stay apart.
//
// A scope is {host, method, path, label}. All but the host can be missing.

import { statusText } from './dom.js';

export function inScope(row, scope) {
  if (!scope) return true;
  return row.host === scope.host &&
    (scope.method === undefined || row.method === scope.method) &&
    (scope.label === undefined || statusText(row) === scope.label) &&
    (scope.path === undefined || endpoint(row.path) === scope.path);
}

export function scopeText(scope) {
  const target = scope.host + (scope.path ?? '');
  return [scope.label, scope.method, target].filter(Boolean).join(' ');
}

export function sameScope(a, b) {
  return a?.host === b?.host && a?.method === b?.method && a?.path === b?.path && a?.label === b?.label;
}

// endpoint is a path without its query, with IDs replaced by ":id", so that
// /users/41 and /users/42 count as one endpoint.
export function endpoint(path) {
  return pathOnly(path).split('/').map((part) =>
    /^\d+$|^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$|^[0-9a-f]{16,}$/i.test(part) ? ':id' : part,
  ).join('/');
}

export function pathOnly(path) {
  return path.replace(/[?#].*$/, '');
}
