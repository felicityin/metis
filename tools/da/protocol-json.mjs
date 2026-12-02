// Go encodes protocol heights as JSON integers and viem expects exact uint64 values.
export function parseProtocolJSON(data) {
  return JSON.parse(data, (_, value, context) =>
    typeof value === "number" && !Number.isSafeInteger(value) ? BigInt(context.source) : value,
  );
}
export function stringifyProtocolJSON(value) {
  return JSON.stringify(
    value,
    (_, v) => (typeof v === "bigint" ? JSON.rawJSON(v.toString()) : v),
    2,
  );
}
