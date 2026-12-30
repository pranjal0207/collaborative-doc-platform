// Keeps one document open: a session, a socket of committed edits, and sending with retries.
import { api } from './api.js';
import { Editor } from './sync.js';

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

// Documents with edits the server has not confirmed, including ones no longer on screen.
const unsaved = new Set();
if (typeof window !== 'undefined') {
  window.addEventListener('beforeunload', (event) => unsaved.size && event.preventDefault());
}

// view: { composing(), show(text, remoteOps), saved(bool), status(text), lost(text), stopped(message),
//         caret(), cursors([{ name, pos }]) }
export async function openDocument(documentId, { token, id: userId, email }, screen) {
  let view = screen;
  // Several addresses, comma-separated, are several collaboration nodes: a lost one is skipped.
  const nodes = (process.env.NEXT_PUBLIC_WS_URL || `ws://${window.location.hostname}:8081`).split(',');
  let node = 0;
  const join = () => api('POST', `/document/join/${documentId}`, token);
  let joined;
  // A node may be restarting: try for about half a minute before giving up.
  for (let attempt = 1, wait = 500; !joined; attempt++, wait = Math.min(wait * 2, 4000)) {
    try {
      joined = await join();
    } catch (error) {
      if (error.status < 500 || attempt === 9) throw error;
      await sleep(wait);
    }
  }
  let session = joined.session_id;
  let socket, timer;
  let closed = false;
  let failures = 0;
  const held = []; // received while an input method was composing
  let others = []; // other tabs' cursors, as the server last listed them
  let pointed = false; // this tab has put its cursor somewhere
  let publishing;

  const editor = new Editor({ version: joined.version, content: joined.content, userId }, send);

  // Positions refer to the server's text, so a cursor is sent only when nothing is unconfirmed.
  function publish() {
    if (publishing || !pointed) return;
    publishing = setTimeout(() => {
      publishing = undefined;
      if (closed || detached || !editor.saved || socket?.readyState !== WebSocket.OPEN) return;
      socket.send(JSON.stringify({ cursor: view.caret(), version: editor.version, name: (email ?? '').split('@')[0] }));
    }, 150);
  }
  const heartbeat = setInterval(publish, 3000);

  function draw() {
    view.cursors(others.map((c) => ({ name: c.name, pos: editor.place(c.version, c.pos) })).filter((c) => c.pos !== null));
  }

  function end() {
    closed = true;
    unsaved.delete(editor);
    clearTimeout(timer);
    clearTimeout(publishing);
    clearInterval(heartbeat);
    socket?.close();
  }

  function stop(message) {
    if (closed) return;
    end();
    if (!editor.saved) view.lost(editor.text, message);
    view.stopped(message);
  }

  function leave() {
    end();
    api('POST', `/document/leave/${documentId}`, token, { session_id: session }).catch(() => {});
  }

  let detached = false;
  function report() {
    if (editor.saved) unsaved.delete(editor);
    else unsaved.add(editor);
    view.saved(editor.saved);
    draw();
    if (detached && editor.saved && !closed) leave();
  }

  // Resends the same request until the socket shows it committed; the server applies an op_id once.
  async function send(request) {
    for (let wait = 250; !closed && editor.inflight?.request === request; wait = Math.min(wait * 2, 4000)) {
      try {
        await api('POST', `/document/sync/${documentId}`, token, { session_id: session, ...request });
        return;
      } catch (error) {
        const busy = error.status === 409 && !error.message.startsWith('conflict:');
        if (error.status === 401) {
          try {
            session = (await join()).session_id;
          } catch (again) {
            if (again.status < 500) return stop(again.message);
          }
        } else if (error.status < 500 && !busy) {
          return stop(error.message);
        }
      }
      await sleep(wait);
    }
  }

  function drain() {
    while (!closed && held.length && !view.composing()) {
      let result;
      const unconfirmed = !editor.saved;
      try {
        result = editor.receive(held.shift());
      } catch (error) {
        return stop(`out of step with the server (${error.message}), reload the page`);
      }
      view.show(editor.text, result.remote);
      if (result.lost !== undefined) view.lost(result.lost, 'the document was replaced');
      report();
      if (unconfirmed && editor.saved) publish(); // the server can now be told where this edit left the cursor
    }
  }

  function listen() {
    socket = new WebSocket(`${nodes[node % nodes.length]}/ws?session_id=${session}&since=${editor.version}`);
    socket.onopen = () => {
      failures = 0;
      view.status('connected');
      publish();
    };
    socket.onmessage = (message) => {
      const data = JSON.parse(message.data);
      if (data.cursors) {
        others = data.cursors;
        draw();
      } else {
        held.push(data);
        drain();
      }
    };
    socket.onclose = async (event) => {
      if (closed) return;
      if (event.code === 1008) return stop(event.reason || 'your access to this document ended');
      view.status('reconnecting');
      node++;
      others = [];
      draw();
      // A browser hides why a handshake failed, so after a few tries ask over HTTP.
      if (++failures >= 3) {
        try {
          session = (await join()).session_id;
        } catch (error) {
          if (error.status < 500) return stop(error.message);
        }
      }
      if (!closed) timer = setTimeout(listen, Math.min(500 * failures, 4000));
    };
  }

  view.show(editor.text);
  view.saved(true);
  listen();

  return {
    edit(text, caret) {
      if (closed) return;
      editor.edit(text, caret);
      report();
    },
    composed: drain,
    // The cursor moved.
    point() {
      pointed = true;
      publish();
    },
    // Undo or redo this tab's own edits. Returns the new caret, or null if there was nothing to do.
    history(direction) {
      if (closed) return null;
      const caret = editor[direction]();
      if (caret !== null) {
        view.show(editor.text);
        report();
      }
      return caret;
    },
    get version() {
      return editor.version;
    },
    // The screen is going away. Anything unconfirmed keeps being sent; then the session ends.
    close() {
      if (closed || detached) return;
      detached = true;
      view = {
        composing: () => false,
        show() {},
        saved() {},
        status() {},
        stopped() {},
        caret: () => 0,
        cursors() {},
        // shortcut: a blunt dialog for the rare failure after leaving, keep drafts if it happens in practice.
        lost: (text, message) => window.alert(`Edits could not be saved (${message}):\n\n${text.slice(0, 2000)}`),
      };
      drain();
      if (editor.saved && !closed) leave();
    },
  };
}
