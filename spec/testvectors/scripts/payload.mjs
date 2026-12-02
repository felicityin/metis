import { emit, keccak, uintLE } from "./reference.mjs";

function domain(label) {
  const out = Buffer.alloc(32);
  out.write(label);
  return out;
}
function descriptor(kind, original) {
  const bytes = Buffer.from(original, "hex");
  const digest = keccak(Buffer.concat([domain("METIS_OBJECT"), bytes]));
  return Buffer.concat([
    uintLE(kind, 2),
    uintLE(1, 2),
    uintLE(bytes.length, 8),
    Buffer.from(digest, "hex"),
  ]);
}
const auction = Buffer.from(Array.from({ length: 32 }, (_, i) => i));
const candidate = "000102ff00";
emit(
  [[], ["ff", "0011"], ["0011", "ff"]].map((sidecars) => {
    const payload = Buffer.concat([
      domain("METIS_PAYLOAD_INPUT"),
      auction,
      descriptor(1, candidate),
      uintLE(sidecars.length, 8),
      ...sidecars.map((bytes) => descriptor(2, bytes)),
    ]);
    return { auction: auction.toString("hex"), candidate, sidecars, commitment: keccak(payload) };
  }),
);
