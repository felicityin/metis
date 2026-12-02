// Wrap one actual Solidity-exported top-up in canonical and rejected ABI frames.
import { readFileSync, writeFileSync } from "node:fs";
import { gzipSync, gunzipSync } from "node:zlib";
import { decodeAbiParameters, encodeAbiParameters, parseAbiParameters } from "viem";

const history = new URL("../requests/TestNativePayments.json.gz", import.meta.url);
const raw = JSON.parse(gunzipSync(readFileSync(history))).Steps[0].Requests[0];
const prefix = parseAbiParameters("bytes[]");
const [[item]] = decodeAbiParameters(prefix, "0x" + raw.slice(4));
const pack = (...items) => encodeAbiParameters(prefix, [items]);
const valid = pack(item);
const unknownKind = Buffer.from(item.slice(2), "hex");
// The current tuple begins at byte 32; kind is the fifth head word.
unknownKind[32 + 4 * 32 + 31] = 16;
const cases = [
  ["valid", valid, ""],
  ["outer trailing word", valid + "00".repeat(32), "noncanonical Hub prefix"],
  ["inner trailing word", pack(item + "00".repeat(32)), "unsupported or noncanonical Hub request"],
  [
    "unknown kind",
    pack("0x" + unknownKind.toString("hex")),
    "unsupported or noncanonical Hub request",
  ],
  ["oversized item", pack("0x" + "00".repeat(801)), "invalid Hub item length"],
  ["17 items", pack(...Array(17).fill(item)), "oversized Hub prefix"],
  ["one byte over budget", "0x" + "00".repeat(13889), "hub output exceeds byte budget"],
];
writeFileSync(
  new URL("../hub-prefix.json.gz", import.meta.url),
  gzipSync(JSON.stringify(cases.map(([name, data, error]) => ({ name, data, error })))),
);
