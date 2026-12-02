// Inject a missing or corrupt response on a single object from an actual static mirror.
import { createServer } from "node:http";
import { once } from "node:events";
export async function withObjectFault(origin, blocked, run, corrupt = false) {
  let refused = 0;
  const server = createServer(async (req, res) => {
    try {
      const path = new URL(req.url, "http://localhost").pathname.slice(1);
      if (path === blocked && !corrupt) {
        refused++;
        res.writeHead(503).end();
        return;
      }
      const upstream = await fetch(new URL(path, origin));
      const bytes = Buffer.from(await upstream.arrayBuffer());
      if (path === blocked && corrupt) {
        refused++;
        bytes[0] ^= 1;
      }
      res.writeHead(upstream.status).end(bytes);
    } catch {
      res.writeHead(502).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const result = await run("http://127.0.0.1:" + server.address().port + "/");
    if (!refused) throw Error("wallet did not read the selected faulted object");
    return result;
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}
