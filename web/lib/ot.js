// The browser's half of collaboration-service/ot. Positions and lengths count Unicode code points.

export const length = (s) => Array.from(s).length;

export function apply(text, ops) {
  const chars = Array.from(text);
  for (const op of ops) {
    if (op.pos < 0 || op.pos + (op.delete || 0) > chars.length) throw new Error('op is outside the document');
    chars.splice(op.pos, op.delete || 0, ...Array.from(op.insert || ''));
  }
  return chars.join('');
}

// Moves op past other; both were made against the same text. Returns a list, because a delete that
// spans an insert splits in two (highest position first). Between two inserts at one position,
// opFirst says whose text ends up in front.
export function transform(op, other, opFirst = false) {
  if (other.insert) {
    const n = length(other.insert);
    const tieOpFirst = opFirst && op.insert && other.pos === op.pos;
    if (other.pos <= op.pos && !tieOpFirst) return [{ ...op, pos: op.pos + n }];
    if (op.delete && other.pos > op.pos && other.pos < op.pos + op.delete) {
      return [
        { pos: other.pos + n, delete: op.pos + op.delete - other.pos },
        { pos: op.pos, delete: other.pos - op.pos },
      ];
    }
    return [{ ...op }];
  }
  const before = Math.max(0, Math.min(other.delete, op.pos - other.pos));
  if (op.delete) {
    const overlap = Math.min(op.pos + op.delete, other.pos + other.delete) - Math.max(op.pos, other.pos);
    const rest = op.delete - Math.max(0, overlap);
    return rest ? [{ pos: op.pos - before, delete: rest }] : [];
  }
  return [{ ...op, pos: op.pos - before }];
}

// Both lists apply in order to the same text; theirs was committed first. Returns [mine moved past
// theirs, theirs moved past mine], so applying either side then the other gives the same text.
// mineFirst settles inserts at one position, and must match the server: my user id is the lower one.
export function xform(mine, theirs, mineFirst = false) {
  if (!mine.length || !theirs.length) return [mine, theirs];
  if (mine.length === 1 && theirs.length === 1) {
    return [transform(mine[0], theirs[0], mineFirst), transform(theirs[0], mine[0], !mineFirst)];
  }
  if (mine.length > 1) {
    const [head, moved] = xform(mine.slice(0, 1), theirs, mineFirst);
    const [rest, movedAgain] = xform(mine.slice(1), moved, mineFirst);
    return [head.concat(rest), movedAgain];
  }
  const [moved, head] = xform(mine, theirs.slice(0, 1), mineFirst);
  const [movedAgain, rest] = xform(moved, theirs.slice(1), mineFirst);
  return [movedAgain, head.concat(rest)];
}

// The delete and insert that turn before into after, as small as possible. Where repeated characters
// allow several equally small answers, caret (code points, in after) picks where the typing happened.
export function diff(before, after, caret = length(after)) {
  const a = Array.from(before);
  const b = Array.from(after);
  const most = Math.min(a.length, b.length);
  let start = 0;
  while (start < most && a[start] === b[start]) start++;
  let end = 0;
  while (end < most && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  if (start + end > most) {
    end = Math.max(most - start, Math.min(end, b.length - caret));
    start = most - end;
  }
  const ops = [];
  if (a.length - start - end > 0) ops.push({ pos: start, delete: a.length - start - end });
  if (b.length - start - end > 0) ops.push({ pos: start, insert: b.slice(start, b.length - end).join('') });
  return ops;
}

// Where a position ends up after ops. pushed: text inserted exactly there goes in front of it.
export function moveCaret(caret, ops, pushed = false) {
  for (const op of ops) {
    if (op.insert && (op.pos < caret || (pushed && op.pos === caret))) caret += length(op.insert);
    else if (op.delete) caret -= Math.max(0, Math.min(op.delete, caret - op.pos));
  }
  return caret;
}
