'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../lib/api.js';
import { openDocument } from '../lib/live.js';
import { moveCaret } from '../lib/ot.js';

export default function Page() {
  const [user, setUser] = useState(undefined); // undefined: not read yet, null: signed out
  const [documentId, setDocumentId] = useState('');

  useEffect(() => {
    // sessionStorage is per tab, so two tabs can be two different people.
    const stored = sessionStorage.getItem('user');
    setUser(stored ? JSON.parse(stored) : null);
    const read = () => setDocumentId(window.location.hash.slice(1));
    read();
    window.addEventListener('hashchange', read);
    return () => window.removeEventListener('hashchange', read);
  }, []);

  function signIn(next) {
    if (next) sessionStorage.setItem('user', JSON.stringify(next));
    else sessionStorage.removeItem('user');
    setUser(next);
  }

  if (user === undefined) return null;
  return (
    <main>
      <header>
        <h1><a href="#">Collaborative editor</a></h1>
        {user && (
          <div className="row">
            <span>{user.email}</span>
            <button onClick={() => signIn(null)}>Sign out</button>
          </div>
        )}
      </header>
      {!user ? <SignIn onSignIn={signIn} />
        : documentId ? <Document key={documentId} id={documentId} user={user} />
        : <Home user={user} />}
    </main>
  );
}

// Runs a request and keeps its error message for the screen.
function useAction() {
  const [error, setError] = useState('');
  const run = useCallback(async (action) => {
    setError('');
    try {
      await action();
    } catch (failure) {
      setError(failure.message);
    }
  }, []);
  return [error && <p className="error" role="alert">{error}</p>, run];
}

function SignIn({ onSignIn }) {
  const [error, run] = useAction();

  function submit(event) {
    event.preventDefault();
    const { email, password } = Object.fromEntries(new FormData(event.target));
    const register = event.nativeEvent.submitter.value === 'register';
    run(async () => {
      if (register) await api('POST', '/user/register', null, { email, password, name: email.split('@')[0] });
      const { token } = await api('POST', '/login', null, { email, password });
      const profile = await api('GET', '/user', token);
      onSignIn({ token, id: profile.user_id, email: profile.email });
    });
  }

  return (
    <form onSubmit={submit}>
      <label>Email <input name="email" type="email" autoComplete="username" required /></label>
      <label>Password <input name="password" type="password" autoComplete="current-password" required /></label>
      <div className="row">
        <button value="login">Sign in</button>
        <button value="register">Create account</button>
      </div>
      {error}
    </form>
  );
}

const recentKey = (user) => `recent:${user.id}`;
const recents = (user) => JSON.parse(localStorage.getItem(recentKey(user)) || '[]');

function Home({ user }) {
  const [error, run] = useAction();

  function create(event) {
    event.preventDefault();
    const title = new FormData(event.target).get('title');
    run(async () => {
      const { document_id } = await api('POST', '/document/create', user.token, { title });
      window.location.hash = document_id;
    });
  }

  function openById(event) {
    event.preventDefault();
    window.location.hash = new FormData(event.target).get('id').trim();
  }

  return (
    <>
      <form onSubmit={create} className="row">
        <input name="title" placeholder="Title" aria-label="New document title" required />
        <button>New document</button>
      </form>
      <form onSubmit={openById} className="row">
        <input name="id" placeholder="Document ID" aria-label="Document ID to open" required />
        <button>Open</button>
      </form>
      {error}
      {recents(user).length > 0 && (
        <section>
          <h2>Recent in this browser</h2>
          <ul>{recents(user).map((d) => <li key={d.id}><a href={`#${d.id}`}>{d.title || d.id}</a></li>)}</ul>
        </section>
      )}
    </>
  );
}

function Document({ id, user }) {
  const [info, setInfo] = useState(null);
  const [status, setStatus] = useState('opening');
  const [saved, setSaved] = useState(true);
  const [stopped, setStopped] = useState('');
  const [lost, setLost] = useState(null);
  const [here, setHere] = useState('');
  const box = useRef(null);
  const marks = useRef(null);
  const cursors = useRef([]);
  const live = useRef(null);
  const composing = useRef(false);
  const [error, run] = useAction();

  const refresh = useCallback(() => run(async () => {
    const next = await api('GET', `/document/${id}`, user.token);
    setInfo(next);
    const others = recents(user).filter((d) => d.id !== id);
    localStorage.setItem(recentKey(user), JSON.stringify([{ id, title: next.title }, ...others].slice(0, 10)));
  }), [id, user, run]);

  // Draws the others' cursors on a copy of the text that lies behind the textarea.
  const paint = useCallback(() => {
    const layer = marks.current;
    const area = box.current;
    if (!layer || !area) return;
    const chars = Array.from(area.value);
    let from = 0;
    const nodes = [];
    for (const { name, pos } of [...cursors.current].sort((a, b) => a.pos - b.pos)) {
      const mark = document.createElement('span');
      mark.className = 'caret';
      mark.dataset.name = name;
      nodes.push(chars.slice(from, pos).join(''), mark);
      from = pos;
    }
    layer.replaceChildren(...nodes, `${chars.slice(from).join('')}\u200b`);
    layer.scrollTop = area.scrollTop;
  }, []);

  useEffect(() => {
    let cancelled = false;
    const view = {
      composing: () => composing.current,
      // The textarea counts UTF-16 units; the protocol counts code points.
      caret: () => (box.current ? Array.from(box.current.value.slice(0, box.current.selectionEnd)).length : 0),
      cursors(list) {
        cursors.current = list;
        setHere([...new Set(list.map((c) => c.name))].join(', '));
        paint();
      },
      // Replaces the text, keeping the caret or selection on the words it was on.
      show(text, remote = []) {
        const area = box.current;
        if (!area || area.value === text) return;
        // The textarea counts UTF-16 units; the protocol counts code points.
        const points = (units) => Array.from(area.value.slice(0, units)).length;
        const units = (count) => Array.from(text).slice(0, count).join('').length;
        const { selectionStart, selectionEnd, selectionDirection, scrollTop } = area;
        const selected = selectionStart !== selectionEnd;
        const start = moveCaret(points(selectionStart), remote, selected);
        const end = selected ? Math.max(start, moveCaret(points(selectionEnd), remote)) : start;
        const focused = document.activeElement === area;
        area.value = text;
        if (focused) area.setSelectionRange(units(start), units(end), selectionDirection);
        area.scrollTop = scrollTop;
      },
      saved: setSaved,
      status: setStatus,
      lost: setLost,
      stopped: setStopped,
    };
    refresh();
    run(async () => {
      const opened = await openDocument(id, user, view);
      if (cancelled) opened.close();
      else live.current = opened;
    });
    return () => {
      cancelled = true;
      live.current?.close();
      live.current = null;
    };
  }, [id, user, run, refresh, paint]);

  // The browser's own undo knows nothing of other people's edits, so it is replaced.
  function history(direction) {
    if (composing.current) return;
    const caret = live.current?.history(direction);
    if (caret === null || caret === undefined) return;
    const at = Array.from(box.current.value).slice(0, caret).join('').length;
    box.current.setSelectionRange(at, at);
  }

  function keyed(event) {
    const key = event.key.toLowerCase();
    if (!(event.metaKey || event.ctrlKey) || event.altKey || (key !== 'z' && key !== 'y')) return;
    event.preventDefault();
    history(key === 'y' || event.shiftKey ? 'redo' : 'undo');
  }

  // Undo from a menu arrives as beforeinput rather than a key.
  useEffect(() => {
    const area = box.current;
    const menu = (event) => {
      if (!event.inputType.startsWith('history')) return;
      event.preventDefault();
      history(event.inputType === 'historyRedo' ? 'redo' : 'undo');
    };
    area.addEventListener('beforeinput', menu);
    return () => area.removeEventListener('beforeinput', menu);
  }, []);

  function changed() {
    if (composing.current) return;
    const area = box.current;
    live.current?.edit(area.value, Array.from(area.value.slice(0, area.selectionStart)).length);
  }

  const owner = info?.author === user.id;
  return (
    <>
      <header>
        <h2>{info?.title || 'Document'}</h2>
        <span role="status">{stopped ? 'closed' : `${status} · ${saved ? 'saved' : 'saving…'}`}</span>
      </header>
      {stopped && <p className="error" role="alert">{stopped}</p>}
      {error}
      {here && <p>Also here: {here}</p>}
      <div className="editor">
        <div className="marks" aria-hidden="true" ref={marks} />
        <textarea
          ref={box}
          onSelect={() => live.current?.point()}
          onScroll={paint}
          aria-label="Document text"
          readOnly={status === 'opening' || Boolean(stopped)}
          onChange={changed}
          onKeyDown={keyed}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; changed(); live.current?.composed(); }}
        />
      </div>
      {lost !== null && (
        <section>
          <h2>Edits that could not be saved</h2>
          <p>The text as you had it. Copy what you need.</p>
          <pre>{lost}</pre>
          <button onClick={() => setLost(null)}>Dismiss</button>
        </section>
      )}
      <p>Document ID: <code>{id}</code></p>
      {info && owner && <Sharing id={id} user={user} info={info} onChange={refresh} />}
      {info && <History id={id} user={user} live={live} canRestore={saved && !stopped} />}
    </>
  );
}

function Sharing({ id, user, info, onChange }) {
  const [error, run] = useAction();

  function share(event) {
    event.preventDefault();
    const form = event.target;
    const who = new FormData(form).get('user').trim();
    run(async () => {
      await api('POST', `/document/${id}/share`, user.token, who.includes('@') ? { email: who } : { user_id: who });
      form.reset();
      onChange();
    });
  }

  const remove = (other) => run(async () => {
    await api('DELETE', `/document/${id}/share/${encodeURIComponent(other)}`, user.token);
    onChange();
  });

  return (
    <section>
      <h2>Sharing</h2>
      <form onSubmit={share} className="row">
        <input name="user" placeholder="Their email or user ID" aria-label="Email or user ID to share with" required />
        <button>Share</button>
      </form>
      {(info.collaborators ?? []).map((other) => (
        <div key={other} className="row">
          <code>{other}</code>
          <button onClick={() => remove(other)}>Remove</button>
        </div>
      ))}
      {error}
    </section>
  );
}

function History({ id, user, live, canRestore }) {
  const [versions, setVersions] = useState([]);
  const [shown, setShown] = useState(null);
  const [error, run] = useAction();

  const load = () => run(async () => {
    const res = await api('GET', `/document/${id}/version`, user.token);
    setVersions((res.versions ?? []).reverse());
    setShown(null);
  });
  const show = (version) => run(async () => {
    const res = await api('GET', `/document/${id}/version/${version}`, user.token);
    setShown({ version, content: res.content ?? '', at: res.timestamp });
  });
  const restore = () => run(async () => {
    await api('PUT', `/document/${id}`, user.token, {
      content: shown.content, base_version: live.current.version, op_id: crypto.randomUUID(),
    });
    setShown(null);
    setVersions([]);
  });

  return (
    <section>
      <h2>History</h2>
      <div className="row">
        <button onClick={load}>Show versions</button>
        {versions.length > 0 && (
          <select aria-label="Version" value={shown?.version ?? ''} onChange={(e) => show(e.target.value)}>
            <option value="" disabled>Choose a version</option>
            {versions.map((v) => <option key={v} value={v}>Version {v}</option>)}
          </select>
        )}
      </div>
      {shown && (
        <>
          <p>Version {shown.version}{shown.at && `, ${new Date(shown.at).toLocaleString()}`}</p>
          <pre>{shown.content}</pre>
          <button onClick={restore} disabled={!canRestore}>Restore this version</button>
        </>
      )}
      {error}
    </section>
  );
}
