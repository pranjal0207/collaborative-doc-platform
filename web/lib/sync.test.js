import assert from 'node:assert/strict';
import { test } from 'node:test';
import { apply, diff, moveCaret, transform, xform } from './ot.js';
import { Editor } from './sync.js';

function random(seed) {
  let s = seed >>> 0 || 1;
  return (n) => {
    s ^= s << 13; s >>>= 0;
    s ^= s >>> 17;
    s ^= s << 5; s >>>= 0;
    return s % n;
  };
}

const alphabet = Array.from('ab é世🙂');
const word = (r, max) => Array.from({ length: 1 + r(max) }, () => alphabet[r(alphabet.length)]).join('');

function randomOps(r, text) {
  const ops = [];
  let n = Array.from(text).length;
  for (let i = 0; i < 1 + r(3); i++) {
    if (!n || r(2)) {
      const insert = word(r, 3);
      ops.push({ pos: r(n + 1), insert });
      n += Array.from(insert).length;
    } else {
      const pos = r(n);
      const del = 1 + r(n - pos);
      ops.push({ pos, delete: del });
      n -= del;
    }
  }
  return ops;
}

test('xform converges from either side, including ties and split deletes', () => {
  const r = random(7);
  for (let i = 0; i < 100000; i++) {
    const text = r(5) ? word(r, 10) : '';
    const mine = randomOps(r, text);
    const theirs = randomOps(r, text);
    const [mine2, theirs2] = xform(mine, theirs, i % 2 === 0);
    assert.equal(apply(apply(text, theirs), mine2), apply(apply(text, mine), theirs2), JSON.stringify({ text, mine, theirs }));
  }
});

test('diff describes the change at the caret', () => {
  assert.deepEqual(diff('aaa', 'aaaa', 1), [{ pos: 0, insert: 'a' }]);
  assert.deepEqual(diff('aaa', 'aaaa', 4), [{ pos: 3, insert: 'a' }]);
  assert.deepEqual(diff('a🙂c', 'axc', 2), [{ pos: 1, delete: 1 }, { pos: 1, insert: 'x' }]);
  const r = random(3);
  for (let i = 0; i < 20000; i++) {
    const a = word(r, 8);
    const b = word(r, 8);
    const ops = diff(a, b, r(Array.from(b).length + 1));
    assert.equal(apply(a, ops), b);
    const size = (list) => list.reduce((n, o) => n + (o.delete ?? Array.from(o.insert).length), 0);
    assert.equal(size(ops), size(diff(a, b)), 'the caret must not make the edit bigger');
  }
});

// The server, as collaboration-service does it: the lower user id and op id wins ties, pieces of one request
// move independently, and an op id already in the log is not applied again.
class Server {
  log = [];
  content = '.'.repeat(30);
  submit({ op_id, base_version, op, user_id = 'z' }) {
    const since = this.log.slice(base_version);
    if (since.some((e) => e.op_id === op_id)) return;
    let ops = [op];
    for (const past of since) for (const c of past.ops) ops = ops.flatMap((o) => transform(o, c, `${user_id}/${op_id}` < `${past.user_id}/${past.op_id}`));
    this.content = apply(this.content, ops);
    this.log.push({ version: this.log.length + 1, op_id, user_id, ops });
  }
}

test('several people typing through delays, lost replies and reconnects', () => {
  for (let seed = 1; seed <= 1500; seed++) {
    const r = random(seed);
    const server = new Server();
    const typed = [];
    const people = Array.from({ length: 2 + r(3) }, (_, id) => {
      const p = { id, userId: `u${r(3)}`, seen: 0, requests: [] };
      p.editor = new Editor({ content: server.content, userId: p.userId }, (req) => p.requests.push({ ...structuredClone(req), user_id: p.userId }), () => `w${id}`);
      return p;
    });
    const deliver = (p) => {
      if (p.seen < server.log.length) p.editor.receive(structuredClone(server.log[p.seen++]));
    };
    for (let step = 0; step < 300; step++) {
      const p = people[r(people.length)];
      const chars = Array.from(p.editor.text);
      switch (r(8)) {
        case 0:
        case 1: { // type a token between other tokens, so it stays whole
          const gaps = [0, ...chars.flatMap((c, i) => (c === '.' ? [i] : c === ']' ? [i + 1] : []))];
          const at = gaps[r(gaps.length)];
          const token = `[${p.id}:${typed.length}🙂]`;
          typed.push(token);
          chars.splice(at, 0, ...Array.from(token));
          p.editor.edit(chars.join(''), at + Array.from(token).length);
          break;
        }
        case 2: { // delete a run of filler
          const dots = chars.flatMap((c, i) => (c === '.' ? [i] : []));
          if (!dots.length) break;
          const at = dots[r(dots.length)];
          let n = 1;
          while (n < 4 && chars[at + n] === '.') n++;
          chars.splice(at, n);
          p.editor.edit(chars.join(''), at);
          break;
        }
        case 3: // the request arrives (maybe a second time later, as after a lost reply)
          if (p.requests.length) {
            const req = p.requests[0];
            server.submit(req);
            if (r(4)) p.requests.shift();
          }
          break;
        case 4: // reconnect: the socket replays from the client's version
          p.seen = p.editor.version;
          break;
        default:
          deliver(p);
      }
    }
    for (let guard = 0; people.some((p) => !p.editor.saved || p.editor.version < server.log.length); guard++) {
      assert.ok(guard < 10000, `seed ${seed} never settled`);
      for (const p of people) {
        if (p.editor.inflight) server.submit({ ...p.editor.inflight.request, user_id: p.userId });
        p.requests = [];
        deliver(p);
      }
    }
    for (const p of people) assert.equal(p.editor.text, server.content, `seed ${seed} person ${p.id}`);
    for (const token of typed) {
      assert.equal(server.content.split(token).length - 1, 1, `seed ${seed}: ${token} in ${server.content}`);
    }
  }
});

test('an unconfirmed edit looks the same before and after the server confirms it', () => {
  const r = random(11);
  for (let i = 0; i < 20000; i++) {
    const server = new Server();
    server.content = word(r, 10);
    const sent = [];
    const userId = r(2) ? 'a' : 'z';
    const editor = new Editor({ content: server.content, userId }, (req) => sent.push(req), () => 'mine');
    const [op] = randomOps(r, server.content);
    editor.edit(apply(server.content, [op]));
    if (!sent.length) continue;
    for (let j = 0; j < 1 + r(3); j++) server.submit({ user_id: 'm', op_id: `o${j}`, base_version: server.log.length, op: randomOps(r, server.content)[0] });
    for (const entry of server.log) editor.receive(entry);
    const before = editor.text;
    while (editor.inflight) {
      server.submit({ ...editor.inflight.request, user_id: userId });
      editor.receive(server.log.at(-1));
    }
    assert.equal(before, server.content);
  }
});

test('a replaced document reports the edits it could not keep', () => {
  const editor = new Editor({ content: 'abc' }, () => {}, () => 'mine');
  editor.edit('abcd', 4);
  assert.equal(editor.receive({ version: 1, replace: true, content: 'new' }).lost, 'abcd');
  assert.equal(editor.text, 'new');
  assert.ok(editor.saved);
});

test('two people typing at the same spot keep their words apart', () => {
  for (let seed = 1; seed <= 2000; seed++) {
    const r = random(seed);
    const server = new Server();
    server.content = '';
    const people = ['ab', 'AB'].map((letters, i) => {
      const p = { userId: seed % 2 ? `u${i}` : 'u0', letters, // every other seed: one account in two tabs
        seen: 0, sent: [], typed: '' };
      p.editor = new Editor({ userId: p.userId }, (req) => p.sent.push(req), () => `w${i}`);
      p.caret = 0;
      return p;
    });
    const deliver = (p) => {
      if (p.seen < server.log.length) p.caret = moveCaret(p.caret, p.editor.receive(structuredClone(server.log[p.seen++])).remote);
    };
    const submit = (p) => {
      if (p.sent.length) server.submit({ ...p.sent.shift(), user_id: p.userId });
    };
    for (let step = 0; step < 120; step++) {
      const p = people[r(2)];
      const act = r(3);
      if (act === 0 && p.typed.length < 12) {
        const chars = Array.from(p.editor.text);
        const c = p.letters[r(2)];
        chars.splice(p.caret++, 0, c);
        p.typed += c;
        p.editor.edit(chars.join(''), p.caret);
      } else if (act === 1) submit(p);
      else deliver(p);
    }
    while (people.some((p) => !p.editor.saved || p.editor.version < server.log.length)) {
      for (const p of people) { submit(p); deliver(p); }
    }
    const [x, y] = people.map((p) => p.typed);
    assert.ok([x + y, y + x].includes(server.content), `seed ${seed}: ${server.content} from ${x} and ${y}`);
    for (const p of people) assert.equal(p.editor.text, server.content, `seed ${seed}`);
  }
});

const remote = (editor, op) => editor.receive({ version: editor.version + 1, user_id: 'them', op_id: `x${editor.version}`, ops: [op] });
const confirm = (editor) => {
  while (editor.inflight) {
    const { op_id } = editor.inflight.request;
    editor.receive({ version: editor.version + 1, user_id: 'me', op_id, ops: editor.inflight.pieces });
  }
};

test('undo takes back only your own typing, a burst at a time', () => {
  const editor = new Editor({ content: '', userId: 'me' }, () => {});
  editor.edit('one', 3, 0);
  editor.edit('one two', 7, 2000);
  confirm(editor);
  remote(editor, { pos: 0, insert: 'THEIRS ' });
  remote(editor, { pos: 12, insert: '!' }); // inside " two"
  assert.equal(editor.text, 'THEIRS one t!wo');
  editor.undo();
  assert.equal(editor.text, 'THEIRS one!');
  editor.undo();
  assert.equal(editor.text, 'THEIRS !');
  assert.equal(editor.undo(), null);
  editor.redo();
  editor.redo();
  assert.equal(editor.text.replace('!', ''), 'THEIRS one two');
});

test('undo brings back deleted text where it was', () => {
  const editor = new Editor({ content: 'keep this word', userId: 'me' }, () => {});
  editor.edit('keep word', 5, 0);
  remote(editor, { pos: 0, insert: '> ' });
  assert.equal(editor.undo(), 12); // the caret lands after what came back, in code points
  assert.equal(editor.text, '> keep this word');
});

test('undoing everything leaves exactly what the others typed, through a real merge', () => {
  for (let seed = 1; seed <= 2000; seed++) {
    const r = random(seed);
    const server = new Server();
    server.content = '....';
    const people = ['a', 'b'].map((userId) => {
      const p = { userId, seen: 0, sent: [], typed: [] };
      p.editor = new Editor({ content: server.content, userId }, (req) => p.sent.push(req), () => userId);
      return p;
    });
    const settle = () => {
      while (people.some((p) => !p.editor.saved || p.editor.version < server.log.length)) {
        for (const p of people) {
          if (p.sent.length) server.submit({ ...p.sent.shift(), user_id: p.userId });
          if (p.seen < server.log.length) p.editor.receive(structuredClone(server.log[p.seen++]));
        }
      }
    };
    let now = 0;
    for (let step = 0; step < 60; step++) {
      const p = people[r(2)];
      const act = r(5);
      if (act < 2) {
        const chars = Array.from(p.editor.text);
        const gaps = [0, ...chars.flatMap((c, i) => (c === '.' ? [i] : c === ']' ? [i + 1] : []))];
        const at = gaps[r(gaps.length)];
        const token = `[${p.userId}${step}]`;
        p.typed.push(token);
        chars.splice(at, 0, ...token);
        p.editor.edit(chars.join(''), at + token.length, (now += 1000));
      } else if (act === 2) {
        if (p.sent.length) server.submit({ ...p.sent.shift(), user_id: p.userId });
      } else if (act === 3 && p.seen < server.log.length) p.editor.receive(structuredClone(server.log[p.seen++]));
      else if (act === 4 && r(3) === 0) {
        if (p.editor.undo() !== null && r(2)) p.editor.redo();
        else p.editor.redo(); // back again, so the final count below is complete
      }
    }
    settle();
    const [first, second] = people;
    while (first.editor.undo() !== null);
    settle();
    for (const p of people) assert.equal(p.editor.text, server.content, `seed ${seed}`);
    for (const token of first.typed) assert.ok(!server.content.includes(token), `seed ${seed}: ${token} left in ${server.content}`);
    for (const token of second.typed) assert.equal(server.content.split(token).length - 1, 1, `seed ${seed}: ${token} in ${server.content}`);
    assert.equal(server.content.replace(/\[b\d+\]/g, ''), '....', `seed ${seed}: ${server.content}`);
  }
});

test('a cursor seen at an older version lands on the same text', () => {
  const editor = new Editor({ content: 'hello world', userId: 'me' }, () => {});
  assert.equal(editor.place(0, 6), 6);
  remote(editor, { pos: 0, insert: '> ' });
  assert.equal(editor.place(0, 6), 8);
  assert.equal(editor.place(1, 8), 8);
  editor.edit('> say hello world', 6); // typed in front of it, not confirmed yet
  assert.equal(editor.place(0, 6), 12);
  assert.equal(editor.place(9, 0), null); // a version not seen yet
  const late = new Editor({ version: 5, content: 'x' }, () => {});
  assert.equal(late.place(4, 0), null); // older than anything this tab has seen
  assert.equal(late.place(5, 99), 1); // never past the end
});
