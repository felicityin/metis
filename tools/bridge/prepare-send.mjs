// Quote the source contract and freeze its domain and tariff in one unsigned transaction.
import { readFileSync } from "node:fs";
import { createPublicClient, encodeFunctionData, http, toHex } from "viem";

const [routeFile, direction, ...params] = process.argv.slice(2);
const asset = params[0] === "asset";
if (!routeFile || !["e2m", "m2e"].includes(direction) || params.length !== (asset ? 6 : 3))
  throw Error(
    "usage: node tools/bridge/prepare-send.mjs ROUTE e2m|m2e TARGET DATA TARGET_GAS | asset ID VERSION AMOUNT RECIPIENT REFUND_RECIPIENT",
  );
const cfg = JSON.parse(readFileSync(routeFile));
const inbound = direction === "e2m";
const profile = JSON.parse(readFileSync(new URL("../../genesis/profile.json", import.meta.url)));
const name = inbound ? "L1BridgeHub" : "L2Outbox";
const abi = JSON.parse(
  readFileSync(new URL("../../contracts/out/" + name + ".sol/" + name + ".json", import.meta.url)),
).abi;
const to = inbound ? cfg.l1Hub : profile.SystemAddresses.L2Outbox;
const client = createPublicClient({ transport: http(inbound ? cfg.l1RPC : cfg.l2RPC) });
let args, domain, amount, version;
if (asset) {
  const [, id, mappingVersion, principal, recipient, refundRecipient] = params;
  const [sourceDomain, , fee] = await client.readContract({
    abi,
    address: to,
    functionName: "quoteAssetFee",
    args: [id, Number(mappingVersion)],
  });
  args = [id, Number(mappingVersion), BigInt(principal), recipient, refundRecipient];
  domain = sourceDomain;
  const registry = inbound ? cfg.l1Registry : profile.SystemAddresses.L2AssetAdapterRegistry;
  const registryABI = JSON.parse(
    readFileSync(
      new URL(
        "../../contracts/out/AssetMappingRegistry.sol/AssetMappingRegistry.json",
        import.meta.url,
      ),
    ),
  ).abi;
  const route = await client.readContract({
    address: registry,
    abi: registryABI,
    functionName: "route",
    args: [id, Number(mappingVersion)],
  });
  const nativePrincipal = inbound ? route.assetType === 2 : route.assetType === 3;
  amount = fee.amountWei + (nativePrincipal ? BigInt(principal) : 0n);
  version = fee.feeVersion;
} else {
  const [target, payload, gas] = params;
  args = [target, payload, BigInt(gas)];
  [domain, amount, version] = await client.readContract({
    abi,
    address: to,
    functionName: "quoteGenericFee",
    args,
  });
}
console.log(
  JSON.stringify({
    to,
    value: toHex(amount),
    data: encodeFunctionData({
      abi,
      functionName: asset ? "sendAsset" : "sendGeneric",
      args: [...args, domain, version],
    }),
  }),
);
