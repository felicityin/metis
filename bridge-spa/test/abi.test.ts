import test from "node:test";
import assert from "node:assert/strict";
import { functions, encodeArguments } from "../src/abi.ts";
import {
  toFunctionSignature,
  decodeAbiParameters,
  parseAbiParameters,
  toHex,
  toFunctionSelector,
} from "viem";

test("select overload by exact signature and preserve nested integer precision", () => {
  const [simple, complex] = functions(
    JSON.stringify([
      {
        type: "function",
        name: "transfer",
        inputs: [{ type: "address" }, { type: "uint256" }],
        outputs: [],
      },
      {
        type: "function",
        name: "transfer",
        inputs: [{ type: "tuple[]", components: [{ type: "uint256" }, { type: "bool[2]" }] }],
        outputs: [],
      },
    ]),
  );
  const amount = "79228162514264337593543950337";
  const recipient = "0x0000000000000000000000000000000000000001";
  assert.equal(
    encodeArguments(simple, [recipient, amount]),
    "0xa9059cbb" +
      recipient.slice(2).padStart(64, "0") +
      toHex(BigInt(amount), { size: 32 }).slice(2),
  );
  assert.equal(toFunctionSignature(complex), "transfer((uint256,bool[2])[])");
  const raw = encodeArguments(complex, [JSON.stringify([[amount, [true, false]]])]);
  assert.equal(raw.slice(0, 10), toFunctionSelector("transfer((uint256,bool[2])[])"));
  assert.deepEqual(
    decodeAbiParameters(
      parseAbiParameters("(uint256,bool[2])[]"),
      ("0x" + raw.slice(10)) as `0x${string}`,
    ),
    [[[BigInt(amount), [true, false]]]],
  );
  assert.throws(
    () => encodeArguments(complex, ["[[79228162514264337593543950337,[true,false]]]"]),
    /exact decimal/,
  );
  for (const input of ["1.0000000000000001", "9007199254740991.25"]) {
    assert.throws(
      () => encodeArguments(complex, ["[[" + input + ",[true,false]]]"]),
      /exact decimal/,
    );
  }
  assert.throws(() => encodeArguments(complex, ['[["1",[true]]]']), /ABI array/);
});

test("bytes arguments must specify whole hexadecimal bytes", () => {
  const [fn] = functions(
    JSON.stringify([{ type: "function", name: "write", inputs: [{ type: "bytes" }] }]),
  );
  for (const input of ["0xabc", "cafe", "0xzz"])
    assert.throws(() => encodeArguments(fn, [input]), /hexadecimal bytes/);
  assert.equal(encodeArguments(fn, ["0xcafe"]).slice(-64), "cafe".padEnd(64, "0"));
});
