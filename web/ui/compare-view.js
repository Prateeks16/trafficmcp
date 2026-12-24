// Decides what the comparison of two requests shows, from the answer of
// GET /api/compare. Nothing in here touches the page, so web/testdata can test it.

// partsOf returns the parts of the comparison from top to bottom. Each has rows (a
// name and the two values), or lines, or both, and says how many rows it leaves out
// because they are the same.
export function partsOf(result, showSame) {
  return [
    part('Overview', result.facts, showSame),
    part('Request headers', result.request.headers, showSame),
    bodyPart('Request body', result.request.body),
    part('Response headers', result.response.headers, showSame),
    bodyPart('Response body', result.response.body),
  ];
}

function part(title, rows, showSame) {
  const same = rows.filter((row) => row.same).length;
  const notes = [];
  if (rows.length === 0) notes.push('None in either.');
  else if (same > 0 && !showSame) notes.push(same === rows.length ? 'All are the same.' : `The same in both: ${same} more.`);
  return { title, rows: showSame ? rows : rows.filter((row) => !row.same), lines: [], notes, differs: same < rows.length };
}

function bodyPart(title, body) {
  // What the two are, unless there is nothing to say about them.
  const kind = { name: 'Kind', a: body.a, b: body.b, same: body.a === body.b };
  const notes = [...body.notes];
  if (body.same) notes.unshift(body.a === 'empty' ? 'Both are empty.' : `The same in both: ${body.a}.`);
  return {
    title, rows: body.same ? [] : [kind, ...body.rows], lines: body.lines, notes, differs: !body.same,
  };
}

// valueOf is the text for one side of a row.
export function valueOf(row, side) {
  if (row.only && row.only !== side) return { text: 'missing', missing: true };
  return row[side] === '' ? { text: 'empty', missing: true } : { text: row[side], missing: false };
}

// verdictOf counts the differences for the title.
export function verdictOf(result) {
  const count = partsOf(result, false).filter((each) => each.differs).length;
  return count === 0 ? 'no differences' : count === 1 ? 'differences in 1 part' : `differences in ${count} parts`;
}

// choose is what happens when the user asks to compare the selected request. The
// first time, it is remembered. The second time, there is a pair.
export function choose(first, selected) {
  if (selected === null) return { first, pair: null };
  if (first === null || first === selected) return { first: first === selected ? null : selected, pair: null };
  return { first: null, pair: [first, selected] };
}
