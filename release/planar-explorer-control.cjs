// Gives Planar Explorer the control socket a viewer has, so that lgts ps and
// stop reach it. Loaded into the page's process ahead of the page. With
// CTRN_CONTROL set it listens there once the page serves:
//   status      -> {"pid","uptime_ms","retires_in_ms":-2,"url"}
//   stop <pid>  -> answers, then ends the page as SIGTERM does, with no signal.
"use strict";
const fs = require("node:fs");
const net = require("node:net");

const socket = process.env.CTRN_CONTROL;
// What the page starts, such as Forma's viewer, must not take the socket.
delete process.env.CTRN_CONTROL;

if (socket) {
  const started = Date.now();
  const listen = net.Server.prototype.listen;
  let control;
  let stopping = false;

  const answer = (url, line, client) => {
    const status = (left) =>
      `${JSON.stringify({ pid: process.pid, uptime_ms: Date.now() - started, retires_in_ms: left, url })}\n`;
    if (line === "status") return client.end(status(-2));
    if (line !== `stop ${process.pid}` || stopping) return client.end();
    stopping = true;
    client.end(status(0), () => {
      // The page's own handler closes it and ends what it started.
      if (!process.emit("SIGTERM")) process.exit(0);
    });
  };

  const serve = (url) => {
    const server = net.createServer((client) => {
      let said = "";
      client.on("error", () => {});
      client.setEncoding("utf8").on("data", (part) => {
        said += part;
        const end = said.indexOf("\n");
        if (end >= 0) {
          client.removeAllListeners("data");
          answer(url, said.slice(0, end), client);
        } else if (said.length > 100) client.destroy();
      });
    });
    server.on("error", (error) => console.error(`planar-explorer: no control socket: ${error.message}`));
    listen.call(server, socket);
    server.unref();
    process.on("exit", () => {
      try {
        fs.unlinkSync(socket);
      } catch {
        // It was never made, or is gone.
      }
    });
    return server;
  };

  // The page's server is the first to listen on a port.
  net.Server.prototype.listen = function (...args) {
    this.once("listening", () => {
      const at = this.address();
      if (!control && at !== null && typeof at === "object") control = serve(`http://127.0.0.1:${at.port}/`);
    });
    return listen.apply(this, args);
  };
}
