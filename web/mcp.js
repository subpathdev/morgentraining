// A small MCP client for the pages: Streamable HTTP with JSON responses, no build step.
//
//   const mcp = MCP.client("/mcp");
//   const out = await mcp.call("list_people", {});   // the tool's structuredContent
//
// The first call opens a session (initialize, then notifications/initialized) and
// later calls send its Mcp-Session-Id. If the server no longer knows the session
// (404, e.g. after a restart), the call opens a new one and is sent once more.
// A tool error throws an Error with the tool's text as message and tool = true;
// a failed request throws an Error with status set.
const MCP = (() => {
  const PROTOCOL = "2025-11-25";

  function client(url, info = { name: "morgentraining-page", version: "1" }) {
    let session = null; // promise of the session ID
    let id = 0;

    async function post(msg, sid) {
      const headers = {
        "Content-Type": "application/json",
        "Accept": "application/json, text/event-stream",
        "MCP-Protocol-Version": PROTOCOL,
      };
      if (sid) headers["Mcp-Session-Id"] = sid;
      const r = await fetch(url, { method: "POST", headers, body: JSON.stringify(msg) });
      // The service has a login and there is no session (any more): sign in and come back.
      if (r.status === 401) location.assign("/auth/login?return_to=" + encodeURIComponent(location.pathname + location.search));
      return r;
    }

    async function fail(r) {
      const e = new Error((await r.text()).trim() || r.statusText || "HTTP " + r.status);
      e.status = r.status;
      return e;
    }

    async function open() {
      const r = await post({ jsonrpc: "2.0", id: ++id, method: "initialize",
        params: { protocolVersion: PROTOCOL, capabilities: {}, clientInfo: info } });
      if (!r.ok) throw await fail(r);
      const body = await r.json();
      if (body.error) throw new Error(body.error.message);
      const sid = r.headers.get("Mcp-Session-Id");
      const done = await post({ jsonrpc: "2.0", method: "notifications/initialized" }, sid);
      if (!done.ok) throw await fail(done);
      await done.text(); // 202 without content; read it so the request completes cleanly
      return sid;
    }

    function current() {
      // Concurrent first calls share one handshake; a failed one is retried next time.
      if (!session) session = open().catch(e => { session = null; throw e; });
      return session;
    }

    async function call(name, args = {}) {
      for (let attempt = 0; ; attempt++) {
        const sid = await current();
        const r = await post({ jsonrpc: "2.0", id: ++id, method: "tools/call", params: { name, arguments: args } }, sid);
        if (r.status === 404 && attempt === 0) { session = null; continue; }
        if (!r.ok) throw await fail(r);
        const body = await r.json();
        if (body.error) throw new Error(body.error.message);
        const res = body.result;
        if (res.isError) {
          const e = new Error((res.content || []).map(c => c.text).join("\n") || "tool error");
          e.tool = true;
          throw e;
        }
        return res.structuredContent;
      }
    }

    return { call };
  }

  return { client };
})();
