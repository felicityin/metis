// Historical storage positions of the approved L1Settlement implementation.
import { encodeAbiParameters, keccak256, parseAbiParameters, toHex } from "viem";

export const implementationSlot =
  "0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc";

export function acceptedSlots(height) {
  const base = BigInt(
    keccak256(encodeAbiParameters(parseAbiParameters("uint64,uint256"), [BigInt(height), 13n])),
  );
  const word = (n) => toHex(n, { size: 32 });
  return {
    config: [5n, 6n, 7n].map(word),
    record: Array.from({ length: 12 }, (_, i) => word(base + BigInt(i))),
  };
}
