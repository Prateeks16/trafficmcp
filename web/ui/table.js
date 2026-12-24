// The table of requests. It can have a hundred thousand rows, but a browser gets
// slow with that many elements. So only the rows in view exist in the page, plus
// a few above and below. An empty box as high as all rows together gives the
// scroll bar its right size, and each row is placed inside of it by its number.

import { element, formatDuration, formatSize, methodClass, ruleMarks, statusClass, statusText } from './dom.js';

const rowHeight = 24; // in pixels, the same as --row-height in style.css
const headHeight = 28; // the row of column names, the same as --head-height in style.css
const margin = 10; // extra rows above and below, so that fast scrolling shows no gaps

export class Table {
  // scroller is the element with the scroll bar, and box the one for the rows.
  // onView hears which rows are in view, after each render. onPair gets the selected
  // row and another one that was clicked with Ctrl.
  constructor(scroller, box, onSelect, onView, onPair) {
    this.scroller = scroller;
    this.box = box;
    this.onSelect = onSelect;
    this.onView = onView;
    this.onPair = onPair;
    this.rows = []; // all rows, oldest first
    this.elements = new Map(); // the rows that are in the page now, by ID
    this.selectedID = null;
    this.following = true; // the user is at the bottom, so keep new rows in view
    this.renderPlanned = false;
    this.fresh = new Set(); // IDs of rows that arrived and are not drawn yet

    scroller.addEventListener('scroll', () => {
      this.following = this.isAtBottom();
      this.planRender();
    });
    new ResizeObserver(() => this.planRender()).observe(scroller);
    // A row is selected when the button goes down, not when it comes up, so
    // the answer comes at once.
    box.addEventListener('pointerdown', (event) => {
      if (event.button !== 0) return;
      const clicked = event.target.closest('.row');
      if (!clicked) return;
      const id = Number(clicked.dataset.id);
      if ((event.ctrlKey || event.metaKey) && this.selectedID !== null) this.onPair(this.selectedID, id);
      else this.select(id);
    });
  }

  // replace shows other rows, after the filter has changed.
  replace(rows) {
    this.rows = rows;
    const selected = this.indexOfSelected();
    if (selected >= 0) {
      this.resize();
      this.scrollTo(selected);
    } else {
      this.following = true;
    }
    this.planRender();
  }

  // append adds a row that has just arrived. It lights up once when it is first
  // drawn, so that a new request catches the eye.
  append(row) {
    this.fresh.add(row.id);
    this.rows.push(row);
    this.planRender();
  }

  select(id) {
    if (id === this.selectedID) return;
    this.selectedID = id;
    this.planRender();
    this.onSelect(id);
  }

  // mark selects a row without telling anybody. The row may still be on its way.
  mark(id) {
    this.selectedID = id;
    this.planRender();
  }

  // selectNewest selects the last row, if there is one.
  selectNewest() {
    const row = this.rows.at(-1);
    if (row) this.select(row.id);
  }

  // showSelected scrolls the selected row back into view, after the table has
  // become smaller.
  showSelected() {
    const index = this.indexOfSelected();
    if (index >= 0) this.scrollTo(index);
  }

  clearSelection() {
    this.selectedID = null;
    this.planRender();
  }

  // move selects the row that is some steps below the selected one, or above it
  // if steps is negative. Without a selection, it starts with the newest row.
  move(steps) {
    if (this.rows.length === 0) return;
    const last = this.rows.length - 1;
    const current = this.indexOfSelected();
    const index = current < 0 ? last : Math.min(Math.max(current + steps, 0), last);
    this.scrollTo(index);
    this.select(this.rows[index].id);
  }

  indexOfSelected() {
    return this.rows.findIndex((row) => row.id === this.selectedID);
  }

  // visibleHeight leaves out the column names, which always stay on top.
  visibleHeight() {
    return this.scroller.clientHeight - headHeight;
  }

  isAtBottom() {
    const below = this.box.offsetHeight - this.visibleHeight() - this.scroller.scrollTop;
    return below < rowHeight / 2;
  }

  // scrollTo scrolls just as far as needed to show a row.
  scrollTo(index) {
    const top = index * rowHeight;
    const lowest = top + rowHeight - this.visibleHeight();
    if (this.scroller.scrollTop > top) {
      this.scroller.scrollTop = top;
    } else if (this.scroller.scrollTop < lowest) {
      this.scroller.scrollTop = lowest;
    }
    // The scroll event comes later. Until then, render would go by the old value.
    this.following = this.isAtBottom();
  }

  // planRender renders once before the browser draws the next picture, however
  // many rows arrive until then.
  planRender() {
    if (this.renderPlanned) return;
    this.renderPlanned = true;
    requestAnimationFrame(() => {
      this.renderPlanned = false;
      this.render();
    });
  }

  resize() {
    this.box.style.height = `${this.rows.length * rowHeight}px`;
  }

  render() {
    this.resize();
    if (this.following) this.scroller.scrollTop = this.scroller.scrollHeight;

    const top = this.scroller.scrollTop;
    const first = Math.max(Math.floor(top / rowHeight) - margin, 0);
    const end = Math.ceil((top + this.visibleHeight()) / rowHeight) + margin;

    // Keep the elements that stay in view. If all were made anew, one could
    // disappear between pressing and releasing the mouse, and the click be lost.
    const shown = new Map();
    this.rows.slice(first, end).forEach((row, i) => {
      let made = this.elements.get(row.id);
      if (!made) {
        made = rowElement(row);
        if (this.fresh.has(row.id)) made.classList.add('fresh');
      }
      made.style.top = `${(first + i) * rowHeight}px`;
      made.setAttribute('aria-rowindex', first + i + 2); // 1 is the row of column names
      made.setAttribute('aria-selected', row.id === this.selectedID);
      if (!made.isConnected) this.box.append(made);
      shown.set(row.id, made);
    });
    for (const [id, old] of this.elements) {
      if (!shown.has(id)) old.remove();
    }
    this.elements = shown;
    this.fresh.clear(); // a row scrolled into view later is not new any more
    this.describe();
    this.reportView();
  }

  // reportView names the first and last row that can be seen, like the guide
  // words at the top of a dictionary page.
  reportView() {
    if (this.rows.length === 0) {
      this.onView(null);
      return;
    }
    const top = this.scroller.scrollTop;
    const first = Math.min(Math.floor(top / rowHeight), this.rows.length - 1);
    const last = Math.min(Math.ceil((top + this.visibleHeight()) / rowHeight), this.rows.length) - 1;
    this.onView({ first: this.rows[first], last: this.rows[Math.max(last, first)] });
  }

  // describe tells screen readers what the page leaves out.
  describe() {
    this.scroller.setAttribute('aria-rowcount', this.rows.length + 1);
    if (this.elements.has(this.selectedID)) {
      this.scroller.setAttribute('aria-activedescendant', `row-${this.selectedID}`);
    } else {
      this.scroller.removeAttribute('aria-activedescendant');
    }
  }

  // update shows a row that has changed, such as a WebSocket that has closed.
  update(row) {
    const index = this.rows.findIndex((each) => each.id === row.id);
    if (index < 0) return;
    this.rows[index] = row;
    this.elements.get(row.id)?.remove();
    this.elements.delete(row.id);
    this.planRender();
  }

  // reset forgets everything. After a restart of trafficmcp, the IDs start again,
  // and an old row must not be taken for a new one with the same ID.
  reset() {
    this.box.replaceChildren();
    this.elements.clear();
    this.fresh.clear();
    this.rows = [];
    this.clearSelection();
  }
}

function rowElement(row) {
  const path = element('span', '', [...ruleMarks(row), row.path]);
  path.title = row.path;
  const process = element('span', 'process dim', row.process || '-');
  process.title = row.process || 'Not known';
  const cells = [
    element('span', 'number dim', row.id),
    element('span', statusClass(row), statusText(row)),
    element('span', `method ${methodClass(row.method)}`, row.method),
    element('span', '', row.host),
    path,
    process,
    element('span', 'dim', row.type || '-'),
    element('span', 'number', row.open || row.unfinished ? '-' : formatSize(row.response_size)),
    element('span', 'number', row.unfinished ? '-' : row.open ? 'open' : formatDuration(row.duration_ms)),
  ];
  for (const cell of cells) cell.setAttribute('role', 'gridcell');

  const made = element('div', row.failed ? 'row failed' : 'row', cells);
  made.id = `row-${row.id}`;
  made.dataset.id = row.id;
  made.setAttribute('role', 'row');
  return made;
}
