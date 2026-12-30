import { apply, diff, length, moveCaret, xform } from './ot.js';

// Adds op to the unsent queue, merging it into the previous one when they touch, so that a burst of
// typing becomes a few requests instead of one per key.
function push(queue, op) {
  const last = queue[queue.length - 1];
  if (last?.insert && op.insert && op.pos >= last.pos && op.pos <= last.pos + length(last.insert)) {
    const chars = Array.from(last.insert);
    chars.splice(op.pos - last.pos, 0, op.insert);
    last.insert = chars.join('');
  } else if (last?.insert && op.delete && op.pos >= last.pos && op.pos + op.delete <= last.pos + length(last.insert)) {
    const chars = Array.from(last.insert);
    chars.splice(op.pos - last.pos, op.delete);
    if (chars.length) last.insert = chars.join('');
    else queue.pop();
  } else if (last?.delete && op.delete && (op.pos === last.pos || op.pos + op.delete === last.pos)) {
    last.pos = op.pos;
    last.delete += op.delete;
  } else {
    queue.push({ ...op });
  }
}

const PAUSE = 500; // ms: edits of one kind closer together than this are one undo step

// The ops that take ops back, given the text they applied to.
function invert(ops, text) {
  const inverse = [];
  for (const op of ops) {
    inverse.unshift(op.insert ? { pos: op.pos, delete: length(op.insert) }
      : { pos: op.pos, insert: Array.from(text).slice(op.pos, op.pos + op.delete).join('') });
    text = apply(text, [op]);
  }
  return inverse;
}

// Moves undo steps (newest last) past someone else's ops.
function carry(steps, ops) {
  for (let i = steps.length - 1; i >= 0 && ops.length; i--) [steps[i].ops, ops] = xform(steps[i].ops, ops);
}

// One person's copy of a document: the server's text at a version, plus the edits it has not
// confirmed. One edit is in flight at a time; the rest wait in the queue.
export class Editor {
  constructor({ version = 0, content = '', userId = '' }, send, newId = () => crypto.randomUUID()) {
    this.userId = userId;
    this.version = version;
    this.server = content;
    this.inflight = null; // { request: what was sent and may be resent; pieces: it, rebased }
    this.queue = [];
    this.send = send;
    this.writer = newId(); // one per tab: with the user id it orders two inserts at one spot
    this.sent = 0;
    this.undos = []; // only this tab's own edits, each as the ops that take it back
    this.redos = [];
    this.recent = []; // the ops of the last versions seen, to place other people's cursors
  }

  get text() {
    return apply(apply(this.server, this.inflight?.pieces ?? []), this.queue);
  }

  // Where a position in the server's text at a version is in the text on screen now, or null if
  // this tab cannot tell.
  place(version, pos) {
    const since = this.version - version;
    if (since < 0 || since > this.recent.length) return null;
    for (const ops of this.recent.slice(this.recent.length - since)) pos = moveCaret(pos, ops);
    pos = moveCaret(pos, [...(this.inflight?.pieces ?? []), ...this.queue]);
    return Math.min(pos, length(this.text));
  }

  get saved() {
    return !this.inflight && !this.queue.length;
  }

  // The user changed the text; caret is their position in it, in code points.
  edit(text, caret, at = Date.now()) {
    const before = this.text;
    const ops = diff(before, text, caret);
    if (!ops.length) return;
    const kind = ops.some((op) => op.delete) ? 'delete' : 'insert';
    const inverse = invert(ops, before);
    const last = this.undos.at(-1);
    if (last?.kind === kind && at - last.at < PAUSE) {
      last.ops = [...inverse, ...last.ops];
      last.at = at;
    } else {
      this.undos.push({ ops: inverse, kind, at });
      // shortcut: 200 steps, raise it if anyone asks to go further back.
      if (this.undos.length > 200) this.undos.shift();
    }
    this.redos = [];
    this.change(ops);
  }

  change(ops) {
    for (const op of ops) push(this.queue, op);
    this.flush();
  }

  // Both return where the caret belongs, or null when there is nothing left to do.
  undo() {
    return this.step(this.undos, this.redos);
  }

  redo() {
    return this.step(this.redos, this.undos);
  }

  step(from, to) {
    let next;
    do next = from.pop();
    while (next && !next.ops.length); // someone else has since deleted all of it
    if (!next) return null;
    to.push({ ops: invert(next.ops, this.text) });
    this.change(next.ops);
    const last = next.ops.at(-1);
    return last.pos + (last.insert ? length(last.insert) : 0);
  }

  flush() {
    if (this.inflight || !this.queue.length) return;
    const op = this.queue.shift();
    const request = { op_id: `${this.writer}:${++this.sent}`, base_version: this.version, op };
    this.inflight = { request, pieces: [op] };
    this.send(request);
  }

  // Takes the next committed edit from the socket. Returns how it changed the visible text (remote,
  // for moving a selection) and, if the document was replaced under unconfirmed edits, the text that
  // could not be kept.
  receive(entry) {
    if (entry.version <= this.version) return { remote: [] };
    if (entry.version !== this.version + 1) throw new Error('missed a version');
    const ops = entry.ops ?? [];
    this.recent = entry.replace ? [] : [...this.recent.slice(-199), ops];
    if (this.inflight && entry.op_id === this.inflight.request.op_id) {
      this.server = apply(this.server, ops);
      this.version = entry.version;
      this.inflight = null;
      this.flush();
      return { remote: [] };
    }
    if (entry.replace) {
      const lost = this.saved ? undefined : this.text;
      this.server = entry.content ?? '';
      this.version = entry.version;
      this.inflight = null;
      this.queue = [];
      this.undos = [];
      this.redos = [];
      return { lost };
    }
    const mineFirst = `${this.userId}/${this.writer}` < `${entry.user_id}/${entry.op_id}`; // the server's tie rule
    let remote = ops;
    if (this.inflight) [this.inflight.pieces, remote] = xform(this.inflight.pieces, remote, mineFirst);
    [this.queue, remote] = xform(this.queue, remote, mineFirst);
    carry(this.undos, remote);
    carry(this.redos, remote);
    this.server = apply(this.server, ops);
    this.version = entry.version;
    return { remote };
  }
}
