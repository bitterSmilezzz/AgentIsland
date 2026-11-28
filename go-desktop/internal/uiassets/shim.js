(function () {
  const requestedShell = new URLSearchParams(window.location?.search).get('shell');
  const shell = ['workbench', 'sidebar'].includes(requestedShell) ? requestedShell : 'island';

  async function invoke(cmd, args) {
    const response = await fetch('/api/invoke', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'X-AgentIsland-Shell': shell },
      body: JSON.stringify({ cmd, args: args === undefined ? {} : args }),
    });
    const text = await response.text();
    let value;
    try { value = JSON.parse(text); } catch (error) { value = text; }
    if (!response.ok) {
      const error = new Error(typeof value === 'string' ? value : (value && (value.error || value.message)) || 'invoke failed');
      if (typeof value?.code === 'string') error.code = value.code;
      throw error;
    }
    return value;
  }

  // One shared stream carries every event name; the payload envelope decides
  // which handlers run. A connection opened lazily keeps pages that never
  // listen from holding a socket open.
  const handlers = new Map();
  let stream = null;
  function connect() {
    if (stream) return;
    const connection = new EventSource('/api/events?shell=' + shell);
    stream = connection;
    connection.onmessage = (message) => {
      if (connection !== stream) return;
      let envelope;
      try { envelope = JSON.parse(message.data); } catch (error) { return; }
      const set = handlers.get(envelope.event);
      if (!set) return;
      for (const handler of [...set]) {
        try { handler({ event: envelope.event, payload: envelope.payload }); } catch (error) { /* a page handler must not stop the others */ }
      }
    };
  }

  window.__TAURI__ = {
    core: { invoke },
    event: {
      listen: async (name, handler) => {
        connect();
        let set = handlers.get(name);
        if (!set) { set = new Set(); handlers.set(name, set); }
        const listener = (event) => handler(event);
        set.add(listener);
        return () => {
          if (!set.delete(listener)) return;
          if (set.size === 0) handlers.delete(name);
          if (handlers.size === 0) {
            stream.close();
            stream = null;
          }
        };
      },
    },
  };
})();
