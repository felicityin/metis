// Capture the two submitted ordinary transactions and their applied origins for offline replay.
import { bridgeRootIdentityID } from "@metisl2/sdk/bridge";
import { zeroHash, encodeAbiParameters, decodeAbiParameters, decodeFunctionData } from "viem";

export async function cacheVector(client, profile, manifest, bridge, route, abi) {
  const address = profile.L2BridgeDispatcher,
    receiver = abi("L2BridgeDispatcher"),
    originABI = abi("L1Origin");
  const transaction = async (eventName) => {
    const logs = await client.getContractEvents({
      address,
      abi: receiver,
      eventName,
      fromBlock: 0n,
      strict: true,
    });
    if (new Set(logs.map((log) => log.transactionHash)).size !== 1)
      throw Error("expected one transaction for " + eventName);
    return (await client.getTransaction({ hash: logs[0].transactionHash })).input;
  };
  const enable = await transaction("ReceivePrepared"),
    execute = await transaction("MessageExecuted");
  const {
    args: [, start],
  } = decodeFunctionData({ abi: receiver, data: enable });
  const call = decodeFunctionData({ abi: receiver, data: execute });
  let [identity, proof] = call.args;
  if (call.functionName === "executeMessages") {
    const batch = call.args[0];
    const root = batch.roots[batch.ranges[0].rootIndex];
    identity = root.identity;
    [proof] = decodeAbiParameters(
      [receiver.find((entry) => entry.name === "execute").inputs[1]],
      root.authenticationEvidence,
    );
  }
  const applied = async (id) => {
    const origin = await client.readContract({
      address: profile.L1Origin,
      abi: originABI,
      functionName: "getOrigin",
      args: [id],
    });
    return encodeAbiParameters(originABI.find((f) => f.name === "getOrigin").outputs, [origin]);
  };
  const b = manifest.GenericBridge;
  const domain = [
    b.L1ChainID,
    route.genesisHash,
    manifest.ChainID,
    manifest.Instance,
    b.L1OutboxInstance,
    1,
    1,
    0,
  ];
  const binding = (x) => [
    [x.Proxy.Account, x.Proxy.CodeHash],
    [x.Implementation.Account, x.Implementation.CodeHash],
  ];
  const deployment = encodeAbiParameters(receiver.find((f) => f.type === "constructor").inputs, [
    b.Owner,
    domain,
    0,
    [binding(b.Settlement), manifest.Instance, b.SettlementInstance, b.SettlementProfile],
    binding(bridge.Hub),
    b.EpochCapacity,
    [
      b.L1Transition?.SuccessorInstance ?? zeroHash,
      b.L1Transition?.SuccessorCapacity ?? 0,
      b.L1Transition?.ActivationBlock ?? 0,
    ],
  ]);
  return {
    rootVector: { identity, id: bridgeRootIdentityID(identity) },
    chainId: manifest.ChainID,
    owner: b.Owner,
    deployment,
    initial: await applied(start),
    origin: await applied(proof.originIdentity),
    enable,
    execute,
  };
}
