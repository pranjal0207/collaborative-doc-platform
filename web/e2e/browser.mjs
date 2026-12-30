// Two people edit one document in real Chrome, against the real services and a local DynamoDB:
//   AWS_ENDPOINT_URL=http://127.0.0.1:8000 npm run test:browser
// Uses ports 20051-20053, 20063, 8081, 8082, 18080 and 3100. CHROME points at the browser if it is not found.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import puppeteer from 'puppeteer-core';

if (!/127\.0\.0\.1|localhost/.test(process.env.AWS_ENDPOINT_URL ?? '')) {
  console.error('set AWS_ENDPOINT_URL to a local DynamoDB; this test never runs against AWS');
  process.exit(1);
}
const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'editor-e2e-'));
const chrome = process.env.CHROME
  || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : '/usr/bin/google-chrome');
const web = 'http://localhost:3100';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const env = { ...process.env, JWT_SECRET: randomUUID(), NEXT_TELEMETRY_DISABLED: '1' };
const procs = [];
async function start(cmd, args, port, extra = {}, cwd = dir) {
  const log = fs.openSync(`${dir}/${port}.log`, 'a');
  const p = spawn(cmd, args, { cwd, env: { ...env, ...extra }, stdio: ['ignore', log, log], detached: true });
  procs.push(p);
  for (let i = 0; i < 300; i++) {
    const up = await new Promise((r) => { const s = net.connect(port, 'localhost', () => { s.end(); r(true); }); s.on('error', () => r(false)); });
    if (up) return p;
    await sleep(100);
  }
  throw new Error(`nothing on ${port}`);
}
let browser;
try {
  for (const service of ['api-gateway', 'user-service', 'document-service', 'collaboration-service']) {
    execFileSync('go', ['build', '-o', path.join(dir, service), '.'], { cwd: path.join(repo, service), stdio: 'inherit' });
  }
  execFileSync('go', ['run', './cmd/createtables'], { cwd: path.join(repo, 'collaboration-service'), stdio: 'inherit' });
  // Below 32768, where Linux and macOS never take a port for an outgoing connection.
  await start('./user-service', [], 20051, { GRPC_ADDR: '127.0.0.1:20051' });
  await start('./document-service', [], 20052, { GRPC_ADDR: '127.0.0.1:20052' });
  const collab = () => start('./collaboration-service', [], 8081, { ALLOWED_ORIGINS: web, GRPC_ADDR: '127.0.0.1:20053' });
  // A second node, started late: until then both gateway and browser must manage with the first.
  const secondNode = () => start('./collaboration-service', [], 8082, { ALLOWED_ORIGINS: web, GRPC_ADDR: '127.0.0.1:20063', WS_ADDR: ':8082' });
  let node = await collab();
  await start('./api-gateway', [], 18080, { HTTP_ADDR: '127.0.0.1:18080', USER_ADDR: '127.0.0.1:20051', DOCUMENT_ADDR: '127.0.0.1:20052', COLLAB_ADDR: '127.0.0.1:20053,127.0.0.1:20063' });
  await start(path.join(repo, 'web/node_modules/.bin/next'), ['dev', '-p', '3100'], 3100, { GATEWAY_URL: 'http://127.0.0.1:18080', NEXT_PUBLIC_WS_URL: 'ws://localhost:8081,ws://localhost:8082' }, path.join(repo, 'web'));

  browser = await puppeteer.launch({ executablePath: chrome, headless: 'new' });
  const errors = [];
  const person = async (email) => {
    const context = await browser.createBrowserContext();
    const page = await context.newPage();
    await page.setViewport({ width: 900, height: 900 });
    page.on('pageerror', (e) => errors.push(`${email}: ${e.message}`));
    await page.goto(web, { waitUntil: 'networkidle0' });
    await page.type('input[name=email]', email);
    await page.type('input[name=password]', 'pw-123456');
    await page.click('button[value=register]');
    await page.waitForSelector('input[name=title]');
    return page;
  };
  const run = Date.now();
  const a = await person(`a${run}@example.test`);
  const b = await person(`b${run}@example.test`);

  await a.type('input[name=title]', 'Shared notes');
  await a.click('form.row button');
  await a.waitForSelector('textarea:not([readonly])');
  const doc = await a.evaluate(() => location.hash.slice(1));
  await a.type('input[name=user]', `b${run}@example.test`);
  await a.click('section form button');
  await a.waitForFunction(() => [...document.querySelectorAll('button')].some((x) => x.textContent === 'Remove'));
  await b.goto(`${web}/#${doc}`);
  await b.reload({ waitUntil: 'networkidle0' });
  await b.waitForSelector('textarea:not([readonly])');

  const value = (p) => p.$eval('textarea', (e) => e.value);
  const serverText = () => a.evaluate(async (id) => {
    const { token } = JSON.parse(sessionStorage.getItem('user'));
    return (await (await fetch(`/api/document/${id}`, { headers: { Authorization: `Bearer ${token}` } })).json()).content ?? '';
  }, doc);
  const settle = async (what) => {
    for (let i = 0; i < 300; i++) {
      const saved = await Promise.all([a, b].map((p) => p.$eval('[role=status]', (e) => e.textContent.endsWith('saved'))));
      const [x, y, z] = [await value(a), await value(b), await serverText()];
      if (saved.every(Boolean) && x === y && y === z) return x;
      await sleep(100);
    }
    throw new Error(`${what}: did not converge\nA=${JSON.stringify(await value(a))}\nB=${JSON.stringify(await value(b))}\nS=${JSON.stringify(await serverText())}`);
  };
  const caret = (p, at) => p.$eval('textarea', (e, n) => { e.focus(); e.setSelectionRange(n ?? e.value.length, n ?? e.value.length); }, at);
  const only = (text, re) => (text.match(re) ?? []).join('');
  let typedA = '', typedB = '';
  const lower = 'abcdefghijklmnopqrstuvwxyz'.repeat(5), upper = lower.toUpperCase();
  const both = async (from, to, delay) => {
    typedA += lower.slice(from, to); typedB = upper.slice(from, to) + typedB; // B types at the start, so newer text goes in front
    await Promise.all([a.keyboard.type(lower.slice(from, to), { delay }), b.keyboard.type(upper.slice(from, to), { delay })]);
  };
  const check = (text, what) => {
    assert.equal(only(text, /[a-z]/g), typedA, `${what}: A's characters lost, repeated or reordered`);
    assert.equal(only(text, /[A-Z]/g), typedB, `${what}: B's characters lost, repeated or reordered`);
    console.log('ok', what);
  };

  await caret(a, 0); await caret(b, 0);
  await both(0, 60, 15);
  const first = await settle('same spot');
  assert.ok([typedA + typedB, typedB + typedA].includes(first), `words interleaved: ${first}`);
  check(first, 'two people typing at the same spot keep their words whole');

  await caret(a); await caret(b, 0);
  await both(60, 130, 0);
  check(await settle('burst'), 'fast burst');

  await caret(a); await caret(b, 0);
  const typing = both(0, 80, 40);
  await sleep(700);
  node.kill('SIGTERM');
  await sleep(1500);
  node = await collab();
  await typing;
  check(await settle('restart'), 'collaboration service restarted mid-typing');

  console.log(`screenshots and logs in ${dir}`);
  const before = await value(b);
  const mid = Math.floor(before.length / 2);
  await caret(b, mid);
  await caret(a, 0);
  await a.keyboard.type('123 🙂 ');
  await settle('caret');
  const [after, position] = await b.$eval('textarea', (e) => [e.value, e.selectionStart]);
  assert.equal(after.slice(position), before.slice(mid), 'caret moved relative to its text');
  console.log('ok caret stays with its text; emoji survive');

  // an input method composing while the other person types
  await caret(b); await caret(a, 0);
  const ime = await b.createCDPSession();
  await ime.send('Input.imeSetComposition', { text: 'に', selectionStart: 1, selectionEnd: 1 });
  await a.keyboard.type('456');
  await sleep(1200);
  await ime.send('Input.imeSetComposition', { text: '日本', selectionStart: 2, selectionEnd: 2 });
  await ime.send('Input.insertText', { text: '日本' });
  const composed = await settle('composition');
  assert.ok(composed.startsWith('456') && composed.endsWith('日本') && !composed.includes('に'), composed);
  console.log('ok composed input while receiving edits');

  // Deletes. With the service stopped, both people's edits are made from the same version.
  const press = async (p, ...keys) => { for (const key of keys) await p.keyboard.press(key); };
  const select = (p, from, to) => p.$eval('textarea', (e, f, t) => { e.focus(); e.setSelectionRange(f, t); }, from, to);
  const whileDown = async (edits) => {
    node.kill('SIGTERM');
    await sleep(1000);
    await edits();
    await sleep(500);
    node = await collab();
  };

  let base = await value(a);
  await whileDown(async () => {
    await select(b, 50, 80);
    await press(b, 'Delete');
    await caret(a, 65);
    await a.keyboard.type('<kept>');
  });
  assert.equal(await settle('delete around insert'), `${base.slice(0, 50)}<kept>${base.slice(80)}`);
  console.log('ok a delete keeps what was typed inside it at the same time');

  base = await value(a);
  await whileDown(async () => {
    await select(a, 20, 45);
    await press(a, 'Delete', 'Backspace', 'Backspace', 'Backspace'); // removes 17..45
    await select(b, 35, 60);
    await press(b, 'Delete', 'Backspace', 'Backspace'); // removes 33..60
  });
  assert.equal(await settle('overlapping deletes'), base.slice(0, 17) + base.slice(60));
  console.log('ok overlapping deletes and backspaces remove each character once');

  // live deletes while the other person types
  await select(b, 30, 70);
  await caret(a, 50);
  await Promise.all([a.keyboard.type('while you delete', { delay: 20 }), sleep(60).then(() => press(b, 'Delete', 'Backspace', 'Backspace'))]);
  await settle('deleting while typing');
  console.log('ok deleting while the other types converges');

  await select(b, 20, 30);
  const chosen = await b.$eval('textarea', (e) => e.value.slice(e.selectionStart, e.selectionEnd));
  await caret(a, 0);
  await a.keyboard.type('zz');
  await settle('selection');
  assert.equal(await b.$eval('textarea', (e) => e.value.slice(e.selectionStart, e.selectionEnd)), chosen);
  console.log('ok a selection stays on its words while others type');

  // leaving the document with edits still unsent
  await whileDown(async () => {
    await caret(a, 0);
    await a.keyboard.type('KEEPME ');
    await a.click('h1 a');
    await a.waitForSelector('input[name=title]');
  });
  await a.click(`a[href="#${doc}"]`);
  await a.waitForSelector('textarea:not([readonly])');
  await a.waitForFunction(() => document.querySelector('textarea').value.startsWith('KEEPME '), { timeout: 20000 });
  await settle('leave while unsaved');
  console.log('ok edits made just before leaving the document are still saved');

  // undo takes back one's own typing and nobody else's, by key and from the menu
  const ctrl = async (p, ...keys) => {
    for (const k of keys) {
      if (k === 'redo') await p.keyboard.down('Shift');
      await p.keyboard.down('Control');
      await p.keyboard.press('KeyZ');
      await p.keyboard.up('Control');
      if (k === 'redo') await p.keyboard.up('Shift');
    }
  };
  base = await value(a);
  await sleep(600); // a pause starts a new undo step
  await caret(b);
  await b.keyboard.type(' MINE');
  await settle('before undo');
  await caret(a, 0);
  await a.keyboard.type('THEIRS ');
  await settle('before undo');
  await caret(b);
  await ctrl(b, 'undo');
  assert.equal(await settle('undo'), `THEIRS ${base}`);
  await ctrl(b, 'redo');
  assert.equal(await settle('redo'), `THEIRS ${base} MINE`);
  // The browser only offers its own Undo after typing; choosing it must run ours, a burst at a time.
  await sleep(600);
  await caret(b);
  await b.keyboard.type(' AGAIN');
  await settle('before menu undo');
  // An editing command, as the Edit menu issues it (execCommand would skip the beforeinput event).
  await b.keyboard.press('F9', { commands: ['Undo'] });
  assert.equal(await settle('menu undo'), `THEIRS ${base} MINE`);
  console.log('ok undo and redo touch only your own typing');

  // cursors: B sees where A is, it moves with the text, and it goes when A leaves
  // One step in the page: $$eval finds the marks first and reads them later, and a repaint in between detaches them.
  const marked = () => b.evaluate(() => [...document.querySelectorAll('.marks .caret')].map((mark) => {
    let text = '';
    for (const n of mark.parentNode.childNodes) {
      if (n === mark) break;
      text += n.textContent;
    }
    return [mark.dataset.name, text];
  }));
  const seenAt = async (prefix) => {
    const want = JSON.stringify([[`a${run}`, prefix]]);
    for (let i = 0; i < 100; i++) {
      if (JSON.stringify(await marked()) === want) return;
      await sleep(100);
    }
    assert.fail(`cursor: want ${want}, got ${JSON.stringify(await marked())}`);
  };
  await caret(a, 4);
  await a.keyboard.press('ArrowRight');
  await seenAt((await value(a)).slice(0, 5));
  await caret(b, 0);
  await b.keyboard.type('>> ');
  await settle('typing before a cursor');
  await seenAt((await value(b)).slice(0, 8));
  assert.match(await b.$eval('main', (e) => e.innerText), new RegExp(`Also here: a${run}`));
  await a.screenshot({ path: `${dir}/a.png` });
  await b.screenshot({ path: `${dir}/b.png` });
  await a.click('h1 a');
  await a.waitForSelector('input[name=title]');
  for (let i = 0; (await marked()).length; i++) {
    assert.ok(i < 50, 'cursor stayed after its owner left');
    await sleep(100);
  }
  await a.click(`a[href="#${doc}"]`);
  await a.waitForSelector('textarea:not([readonly])');
  console.log('ok the other person\'s cursor follows the text and disappears when they leave');

  // the first node is lost for good: the second takes over, with no load balancer
  await secondNode();
  node.kill('SIGTERM');
  await sleep(1000);
  await caret(a, 0); await caret(b);
  await Promise.all([a.keyboard.type('still ', { delay: 30 }), b.keyboard.type(' here', { delay: 30 })]);
  const moved = await settle('failover');
  assert.ok(moved.startsWith('still ') && moved.endsWith(' here'), moved);
  console.log('ok editing carries on through a second node when the first is lost');

  const clickText = (p, text) => p.evaluate((t) => [...document.querySelectorAll('button')].find((x) => x.textContent === t).click(), text);
  await clickText(a, 'Show versions');
  await a.waitForSelector('select option[value="0"]');
  await a.select('select', '0');
  await a.waitForSelector('pre');
  await clickText(a, 'Restore this version');
  await a.waitForFunction(() => document.querySelector('textarea').value === '');
  assert.equal(await settle('restore'), '');
  console.log('ok restored version 0 for both');

  await clickText(a, 'Remove');
  await b.waitForSelector('textarea[readonly]', { timeout: 5000 });
  console.log('ok unshared user is locked out:', await b.$eval('[role=alert]', (e) => e.textContent));

  await a.setViewport({ width: 390, height: 800 });
  assert.ok(await a.evaluate(() => document.documentElement.scrollWidth <= 390), 'overflows a phone screen');
  assert.deepEqual(errors, []);
  console.log('ALL PASSED');
} catch (error) {
  console.error(error.message);
  console.error(`service logs are in ${dir}`);
  process.exitCode = 1;
} finally {
  await browser?.close();
  // Each was started as its own process group, so children such as Next's server go with it.
  for (const p of procs) {
    try { process.kill(-p.pid, 'SIGKILL'); } catch { /* already gone */ }
  }
}
