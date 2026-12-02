import {
  encodeFunctionData,
  isHex,
  toFunctionSignature,
  type Abi,
  type AbiFunction,
  type AbiParameter,
} from "viem";

export function functions(raw: string): AbiFunction[] {
  const abi: Abi = JSON.parse(raw);
  if (!Array.isArray(abi)) throw Error("Expected a JSON ABI array");
  const entries = abi.filter((item): item is AbiFunction => item.type === "function");
  if (!entries.length) throw Error("No callable functions");
  entries.forEach((fn) => toFunctionSignature(fn));
  return entries;
}

// Keep integer input as text so large Solidity integers never pass through a JS float.
function parameter(p: AbiParameter, value: unknown): unknown {
  const array = p.type.match(/^(.*)\[(\d*)\]$/);
  if (array) {
    if (!Array.isArray(value) || (array[2] && value.length !== Number(array[2])))
      throw Error("Invalid ABI array");
    return value.map((v) => parameter({ ...p, type: array[1] } as AbiParameter, v));
  }
  if (p.type === "tuple" && "components" in p) {
    if (!Array.isArray(value) || value.length !== p.components.length)
      throw Error("Enter tuple as an ordered JSON array");
    return p.components.map((component, i) => parameter(component, value[i]));
  }
  if (/^u?int\d*$/.test(p.type)) {
    if (
      (typeof value !== "string" && !(typeof value === "number" && Number.isSafeInteger(value))) ||
      !/^-?\d+$/.test(String(value))
    )
      throw Error("Enter an exact decimal integer");
    return BigInt(String(value));
  }
  if (p.type === "bool") {
    if (value === true || value === "true") return true;
    if (value === false || value === "false") return false;
    throw Error("Expected true or false");
  }
  if (
    /^bytes(\d+)?$/.test(p.type) &&
    (typeof value !== "string" || !isHex(value) || value.length % 2)
  )
    throw Error("Enter whole 0x-prefixed hexadecimal bytes");
  if (typeof value !== "string") throw Error("Expected text");
  return value;
}
export function encodeArguments(fn: AbiFunction, fields: string[]) {
  if (fields.length !== fn.inputs.length) throw Error("Missing function argument");
  return encodeFunctionData({
    abi: [fn],
    functionName: fn.name,
    args: fn.inputs.map((p, i) =>
      parameter(
        p,
        p.type.includes("[") || p.type === "tuple"
          ? JSON.parse(fields[i], (_key, value: unknown, context?: { source?: string }) => {
              // Check the original token before JSON rounding can turn a fraction into an integer.
              if (
                typeof value === "number" &&
                (!context?.source ||
                  !/^-?\d+$/.test(context.source) ||
                  !Number.isSafeInteger(value))
              )
                throw Error("Enter an exact decimal integer; quote large integers in JSON");
              return value;
            })
          : fields[i],
      ),
    ),
  });
}
export async function explorerAbi(endpoint: string, chainId: number, address: string) {
  const url = new URL(endpoint);
  Object.entries({
    chainid: String(chainId),
    module: "contract",
    action: "getabi",
    address,
  }).forEach(([k, v]) => url.searchParams.set(k, v));
  const response = await fetch(url, { signal: AbortSignal.timeout(12000) });
  if (!response.ok) throw Error("ABI lookup failed (" + response.status + ")");
  const result = await response.json();
  if (result.status !== "1" || typeof result.result !== "string")
    throw Error("No verified ABI at this address");
  functions(result.result);
  return result.result as string;
}
