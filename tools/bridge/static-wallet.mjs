// Print unsigned Ethereum calls, reading only static objects and the configured Ethereum RPC.
import { readFileSync } from "node:fs";
import { createPublicClient, http } from "viem";
import { discoverStaticBatch, discoverStaticExecution } from "@metisl2/sdk/static-execution";
const [file, origin, tree, epoch, nonce, width = "1"] = process.argv.slice(2);
if (!(nonce || (tree === "--ranges" && epoch)))
  throw Error(
    "usage: static-wallet.mjs WALLET_ROUTE STATIC_ORIGIN TREE_ID EPOCH SOURCE_NONCE [WIDTH] | --ranges FILE",
  );
const route = JSON.parse(readFileSync(file));
const client = createPublicClient({ transport: http(route.rpc) });
const plan =
  tree === "--ranges"
    ? await discoverStaticBatch(
        new URL(origin),
        client,
        route,
        JSON.parse(readFileSync(epoch)).map((r) => ({
          tree: r.tree,
          rootRef: r.rootRef,
          epoch: BigInt(r.epoch),
          nonce: BigInt(r.nonce),
          width: BigInt(r.width ?? 1),
        })),
      )
    : await discoverStaticExecution(new URL(origin), client, route, {
        tree,
        epoch: BigInt(epoch),
        nonce: BigInt(nonce),
        width: BigInt(width),
      });
console.log(JSON.stringify(plan, (_, v) => (typeof v === "bigint" ? "0x" + v.toString(16) : v)));
