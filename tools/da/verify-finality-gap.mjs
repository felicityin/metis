// Read both L2 APIs while only the first Fulu Blob is unavailable to the observer.
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { once } from "node:events";
import { readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { join } from "node:path";
import { promisify } from "node:util";
import { createPublicClient, http } from "viem";
import { parseProtocolJSON, stringifyProtocolJSON } from "./protocol-json.mjs";

const [work, full, rpc] = process.argv.slice(2);
const read = (path) => parseProtocolJSON(readFileSync(join(work, path)));
const route = read("route.json");
const first = read("fulu.batch.json");
const tip = read("head.json");
const finalID = read("gloas.accepted.json").acceptedID;
const blob = "0x" + readFileSync(join(work, "fulu.blobs")).toString("hex");
const client = createPublicClient({ transport: http(rpc), cacheTime: 0 });
let blocked = true;
let withheld = 0;
const proxy = createServer(async (req, res) => {
  res.setHeader("Connection", "close");
  try {
    const upstream = await fetch(new URL(req.url, route.beacon), {
      headers: { accept: "application/json" },
    });
    res.statusCode = upstream.status;
    if (blocked && upstream.ok && req.url.startsWith("/eth/v1/beacon/blobs/")) {
      const body = await upstream.json();
      if (body.data.includes(blob)) {
        assert.deepEqual(body.data, [blob]);
        withheld++;
        res.writeHead(503).end();
        return;
      }
      res.end(JSON.stringify(body));
    } else {
      res.end(await upstream.text());
    }
  } catch (error) {
    res.writeHead(502).end(error.message);
  }
});
proxy.listen(0, "127.0.0.1");
try {
  await once(proxy, "listening");
  const config = join(full, "observer-route.json");
  writeFileSync(
    config,
    stringifyProtocolJSON({
      ...route,
      beacon: "http://127.0.0.1:" + proxy.address().port,
      archives: [],
    }),
  );
  const expected = { number: "0x" + tip.E.toString(16), hash: tip.ExecutionHash };
  const evidence = [];
  for (const phase of ["blocked", "restored"]) {
    blocked = phase === "blocked";
    await promisify(execFile)(process.execPath, [
      "tools/da/derive.mjs",
      config,
      join(work, "source"),
      join(full, "observer"),
      join(work, "history"),
      "--evidence",
      join(work, "accepted-finality"),
      "--index-dir",
      full,
    ]);
    const heads = await client.request({ method: "metis_getSettlementHeads" });
    assert.equal(heads.Local.BlockID, tip.BlockID);
    assert.equal(heads.FinalizedID, finalID);
    assert.equal(heads.Finalized.H, tip.H);
    assert.deepEqual(heads.executionTags, {
      safe: { ...expected, source: "finalizedSettlement" },
      finalized: expected,
    });
    for (const tag of ["safe", "finalized"]) {
      const { number, hash } = await client.request({
        method: "eth_getBlockByNumber",
        params: [tag, false],
      });
      assert.deepEqual({ number, hash }, expected);
    }
    const progress = heads.officialDARecovery;
    assert.equal(progress.safeView, heads.SafeView);
    if (blocked) {
      assert(withheld > 0);
      assert.equal(heads.StrictDASafe, null);
      assert.equal(progress.height, 0);
      assert.deepEqual(progress.next, {
        height: 1,
        reason: "dataUnavailable",
        batchID: first.ID,
        startHeight: 1,
        endHeight: 2,
        blobIndex: 0,
      });
    } else {
      assert.equal(heads.StrictDASafe.BlockID, tip.BlockID);
      assert.equal(progress.height, tip.H);
      assert.deepEqual(progress.next, { height: tip.H + 1 });
    }
    evidence.push({
      phase,
      finalizedH: heads.Finalized.H,
      finalizedID: finalID,
      ...heads.executionTags,
      officialDARecovery: progress,
    });
  }
  writeFileSync(join(work, "finality-gap.json"), stringifyProtocolJSON(evidence) + "\n");
} finally {
  proxy.close();
}
