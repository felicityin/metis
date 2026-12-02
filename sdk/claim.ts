import {
  decodeFunctionResult,
  encodeFunctionData,
  parseAbi,
  zeroAddress,
  type Address,
  type Hash,
  type PublicClient,
} from "viem";

const roles = parseAbi(["function owner() view returns (address)"]);
const fees = parseAbi([
  "function claimableETHWei() view returns (uint256)",
  "function claimETH(address,uint256)",
]);

/** Fix both debt and authority at the same installed block. The Owner signs independently. */
export async function prepareFeeClaim(
  client: PublicClient,
  view: Hash,
  registry: Address,
  ledger: Address,
  recipient: Address,
  amount?: bigint,
) {
  if (recipient === zeroAddress) throw Error("invalid claim recipient");
  const read = async (to: Address, data: Hash) => {
    const { data: result } = await client.call({
      to,
      data,
      blockHash: view,
      requireCanonical: true,
    });
    if (!result) throw Error("missing claim state");
    return result;
  };
  const owner = decodeFunctionResult({
    abi: roles,
    functionName: "owner",
    data: await read(registry, encodeFunctionData({ abi: roles, functionName: "owner" })),
  });
  const available = decodeFunctionResult({
    abi: fees,
    functionName: "claimableETHWei",
    data: await read(ledger, encodeFunctionData({ abi: fees, functionName: "claimableETHWei" })),
  });
  const value = amount ?? available;
  if (owner === zeroAddress || value <= 0n || value > available)
    throw Error("unavailable fee claim");
  return {
    from: owner,
    to: ledger,
    value: 0n,
    data: encodeFunctionData({
      abi: fees,
      functionName: "claimETH",
      args: [recipient, value],
    }),
  };
}
