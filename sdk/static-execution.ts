import {
  decodeAbiParameters,
  decodeFunctionData,
  encodeAbiParameters,
  encodeFunctionData,
  isHash,
  keccak256,
  parseAbi,
  parseAbiParameters,
  stringToHex,
  toHex,
  zeroHash,
  type Address,
  type Hash,
  type Hex,
  type PublicClient,
} from "viem";
import {
  bridgeEnvelope,
  bridgeLeaf,
  bridgeMessageID,
  bridgeRootIdentityID,
  genericKind,
  rootIdentityType,
  type RootIdentity,
} from "./bridge.ts";
import { verifyOutboxOpening } from "./outbox-opening.ts";
import { StaticReader } from "./static-reader.ts";
import { staticRangeProof } from "./imt.ts";

const tag = (name: string) => keccak256(stringToHex("METIS_" + name + "_V1"));
const tagged = (name: string, bytes: Hex) =>
  keccak256(
    encodeAbiParameters(parseAbiParameters("bytes32,bytes32"), [tag(name), keccak256(bytes)]),
  );
export const tileProfile = tag("TILE_H8_RAW");
export function bridgeTreeID(
  r: Pick<
    RootIdentity,
    "sourceDomain" | "outboxInstanceId" | "commitmentVersion" | "epochCapacity"
  >,
) {
  if (r.commitmentVersion !== 1) throw Error("unsupported bridge commitment");
  // Commitment version 1 fixes the leaf, ordered pair and zero-padding rules.
  return keccak256(
    encodeAbiParameters(parseAbiParameters("bytes32,bytes32,bytes32,uint32,uint64,uint8"), [
      tag("TREE_ID"),
      r.sourceDomain,
      r.outboxInstanceId,
      r.commitmentVersion,
      r.epochCapacity,
      32,
    ]),
  );
}
const rootCodec = [rootIdentityType] as const;
const refCodec = parseAbiParameters("bytes32 rootIdentity,bytes32 profile,bytes32 evidence");
const evidenceCodec = parseAbiParameters(
  "uint64 height,bytes32 acceptedID,bytes32 finalityDigest,bytes32 recordDigest,bytes[] account,bytes[] counts,bytes[] roots",
);
const finalityCodec = parseAbiParameters("bytes32 checkpoint,bytes publicValues,bytes proof");
const recordCodec = parseAbiParameters(
  "bytes32 batchID,bytes32 settlementProfileID,(uint64 consensusHeight,bytes32 consensusBlockID,bytes32 consensusStateRoot,uint64 executionHeight,bytes32 executionBlockHash,bytes32 executionStateRoot,(bool present,bytes32 identity,bytes32 root,uint64 count) outbox) postAnchor",
);
export const settlementRecord = [
  {
    type: "function",
    name: "readAcceptedRecord",
    stateMutability: "view",
    inputs: [{ name: "height", type: "uint64" }],
    outputs: [
      { name: "record", type: "tuple", components: recordCodec },
      { name: "id", type: "bytes32" },
    ],
  },
] as const;
const contracts = parseAbi([
  "struct RootIdentity { bytes32 sourceDomain; bytes32 outboxInstanceId; uint32 commitmentVersion; uint64 epochCapacity; uint64 epoch; uint64 epochStartNonce; uint64 epochCount; uint64 rootGlobalCount; bytes32 root; }",
  "struct TreeProof { bytes[] count; bytes[] root; }",
  "struct RootProof { uint64 height; bytes32 acceptedID; bytes[] outboxAccount; TreeProof tree; }",
  "struct RootInput { RootIdentity identity; bytes authenticationEvidence; }",
  "struct MessageSpan { uint32 rootIndex; uint64 startNonce; bytes[] envelopes; bytes32[] auxiliaryHashes; }",
  "struct ExecutionBatch { RootInput[] roots; MessageSpan[] ranges; }",
  "function executeMessages(ExecutionBatch batch)",
  "function execute(RootIdentity r,RootProof proof,bytes canonical,bytes32[] aux)",
  "function executeGenericOrRevert(RootIdentity r,RootProof proof,bytes canonical,bytes32[] aux)",
  "function executeRange(RootIdentity r,RootProof proof,bytes[] canonicals,bytes32[] aux)",
  "function authenticatedRoots(bytes32) view returns (bool,bytes32)",
  "function isAcceptedFinalized(bytes32) view returns (bool)",
  "function authenticateAcceptedFinality(bytes32 acceptedID,bytes32 checkpoint,bytes proof)",
  "function registered(bytes32) view returns (bool)",
  "function finality() view returns (address)",
  "function settlement() view returns (address)",
  "function historyRegistry() view returns (address)",
  "function outbox() view returns (address)",
  "function outboxCodeHash() view returns (bytes32)",
]);
type RecordData = ReturnType<typeof decodeRecord>;
const decodeRecord = (raw: Hex) => decodeAbiParameters(recordCodec, raw);
type FinalityData = { checkpoint: Hash; publicValues: Hex; proof: Hex };
type Opening = {
  height: bigint;
  acceptedID: Hash;
  outboxAccount: readonly Hex[];
  tree: { count: readonly Hex[]; root: readonly Hex[] };
};
export function staticRootObjects(
  identity: RootIdentity,
  proof: Opening,
  record: RecordData,
  finality: FinalityData,
) {
  const rootIdentity = bridgeRootIdentityID(identity);
  const tree = bridgeTreeID(identity);
  const recordBytes = encodeAbiParameters(recordCodec, record);
  const finalityBytes = encodeAbiParameters(finalityCodec, [
    finality.checkpoint,
    finality.publicValues,
    finality.proof,
  ]);
  const evidenceBytes = encodeAbiParameters(evidenceCodec, [
    proof.height,
    proof.acceptedID,
    keccak256(finalityBytes),
    keccak256(recordBytes),
    proof.outboxAccount,
    proof.tree.count,
    proof.tree.root,
  ]);
  const evidence = tagged("ROOT_EVIDENCE", evidenceBytes);
  const refBytes = encodeAbiParameters(refCodec, [rootIdentity, tileProfile, evidence]);
  const rootRef = tagged("ROOT_REF", refBytes);
  return {
    manifest: {
      tree,
      epoch: String(identity.epoch),
      count: String(identity.epochCount),
      profile: tileProfile,
      rootIdentity,
      evidence,
      rootRef,
    },
    objects: {
      [`v1/roots/${rootIdentity}/root.bin`]: encodeAbiParameters(rootCodec, [identity]),
      [`v1/rootrefs/${rootRef}.bin`]: refBytes,
      [`v1/root-evidence/${rootIdentity}/${evidence}.bin`]: evidenceBytes,
      [`v1/finality/${proof.acceptedID}/${evidence}.bin`]: finalityBytes,
      [`v1/accepted/${proof.acceptedID}/record.bin`]: recordBytes,
    },
  };
}
export type StaticExecutionRoute = {
  dispatcher: Address;
  transition?: { primary: Hash; successor: Hash; activationBlock: string };
  finality: Address;
  registry: Address;
  settlement: Address;
  network: Hash;
  instance: Hash;
  settlementProfile: Hash;
  chainId: number;
  genesisHash: Hash;
};
type Tx = { to: Address; data: Hex; value: bigint };
export type MessageRange = {
  tree: Hash;
  epoch: bigint;
  nonce: bigint;
  width?: bigint;
  expectedMessageID?: Hash;
};

class CatalogRootMismatch extends Error {}

export async function staticExecution(
  origin: URL,
  client: PublicClient,
  route: StaticExecutionRoute,
  wanted: MessageRange & { requireGenericSuccess?: boolean },
  rootRef: Hash,
  expectedRoot?: Hash,
  reader = new StaticReader(),
): Promise<Tx[]> {
  const [chainId, genesis] = await Promise.all([
    client.getChainId(),
    client.getBlock({ blockNumber: 0n }),
  ]);
  if (!isHash(rootRef) || chainId !== route.chainId || genesis.hash !== route.genesisHash)
    throw Error("invalid root reference or target chain");
  const binary = async (path: string, limit = 2 * 1024 * 1024) =>
    toHex(await reader.read(origin, path, limit));
  const raw = await binary(`v1/rootrefs/${rootRef}.bin`, 96);
  if (tagged("ROOT_REF", raw) !== rootRef) throw Error("RootRef identity mismatch");
  const [rootID, profile, evidenceID] = decodeAbiParameters(refCodec, raw);
  if (expectedRoot && rootID !== expectedRoot)
    throw new CatalogRootMismatch("entry belongs to another root");
  if (profile !== tileProfile) throw Error("unsupported TileProfile");
  const [r] = decodeAbiParameters(rootCodec, await binary(`v1/roots/${rootID}/root.bin`, 288));
  const tree = bridgeTreeID(r);
  const index = wanted.nonce - r.epochStartNonce;
  if (
    bridgeRootIdentityID(r) !== rootID ||
    tree !== wanted.tree ||
    r.epoch !== wanted.epoch ||
    r.epochCapacity === 0n ||
    r.epochCapacity > 1n << 32n ||
    r.epochStartNonce !== r.epoch * r.epochCapacity ||
    r.rootGlobalCount !== r.epochStartNonce + r.epochCount ||
    r.epochCount > r.epochCapacity ||
    index < 0n ||
    index >= r.epochCount
  )
    throw Error("requested message outside authenticated root identity");
  const width = wanted.width ?? 1n;
  if (width < 1n || width > r.epochCount - index) throw Error("range outside authenticated epoch");
  if (wanted.expectedMessageID !== undefined && width !== 1n)
    throw Error("receipt must identify a single message");
  if (wanted.requireGenericSuccess && width !== 1n)
    throw Error("protected delivery requires one Generic message");
  const canonicals: Hex[] = [];
  let remaining = 2 * 1024 * 1024;
  for (let offset = 0n; offset < width; offset++) {
    const canonical = await binary(
      `v1/trees/${tree}/epochs/${r.epoch}/messages/${index + offset}`,
      remaining,
    );
    const [sourceDomain, sourceNonce, , kind] = bridgeEnvelope(canonical);
    if (wanted.requireGenericSuccess && kind !== genericKind)
      throw Error("protected delivery requires a Generic envelope");
    if (sourceDomain !== r.sourceDomain || sourceNonce !== wanted.nonce + offset)
      throw Error("Envelope differs from requested source position");
    if (
      wanted.expectedMessageID !== undefined &&
      bridgeMessageID(canonical) !== wanted.expectedMessageID
    )
      throw Error("published message differs from source receipt");
    remaining -= (canonical.length - 2) / 2;
    canonicals.push(canonical);
  }
  const aux = await staticRangeProof(
    origin,
    { profile, tree, epoch: r.epoch },
    r.root,
    zeroHash,
    r.epochCount,
    index,
    canonicals.map(bridgeLeaf),
    reader,
  );
  const [cached] = await client.readContract({
    address: route.dispatcher,
    abi: contracts,
    functionName: "authenticatedRoots",
    args: [rootID],
  });
  let proof: Opening = {
    height: 0n,
    acceptedID: zeroHash,
    outboxAccount: [],
    tree: { count: [], root: [] },
  };
  const txs: Tx[] = [];
  if (!cached) {
    const [finality, settlement, registry] = await Promise.all([
      client.readContract({ address: route.dispatcher, abi: contracts, functionName: "finality" }),
      client.readContract({ address: route.finality, abi: contracts, functionName: "settlement" }),
      client.readContract({
        address: route.settlement,
        abi: contracts,
        functionName: "historyRegistry",
      }),
    ]);
    if (
      finality.toLowerCase() !== route.finality.toLowerCase() ||
      settlement.toLowerCase() !== route.settlement.toLowerCase() ||
      registry.toLowerCase() !== route.registry.toLowerCase()
    )
      throw Error("target certification route differs from wallet configuration");
    const blob = await binary(`v1/root-evidence/${rootID}/${evidenceID}.bin`);
    if (tagged("ROOT_EVIDENCE", blob) !== evidenceID)
      throw Error("root evidence identity mismatch");
    const [height, acceptedID, finalityDigest, recordDigest, account, counts, roots] =
      decodeAbiParameters(evidenceCodec, blob);
    const record = await binary(`v1/accepted/${acceptedID}/record.bin`);
    if (keccak256(record) !== recordDigest) throw Error("AcceptedRecord digest mismatch");
    const [batch, profileID, post] = decodeRecord(record);
    const acceptedCodec = [
      ...parseAbiParameters("bytes32,bytes32,bytes32,bytes32,bytes32"),
      recordCodec[2],
    ] as const;
    const computed = keccak256(
      encodeAbiParameters(acceptedCodec, [
        tag("ACCEPTED"),
        route.network,
        route.instance,
        batch,
        profileID,
        post,
      ]),
    );
    if (
      computed !== acceptedID ||
      profileID !== route.settlementProfile ||
      post.consensusHeight !== height ||
      !post.outbox.present
    )
      throw Error("AcceptedRecord identity mismatch");
    if (post.outbox.identity === r.sourceDomain && post.outbox.count === r.rootGlobalCount) {
      if (post.outbox.root !== r.root) throw Error("root differs from Accepted checkpoint");
    } else {
      if (post.outbox.identity === r.sourceDomain) {
        if (post.outbox.count <= r.rootGlobalCount || r.epochCount !== r.epochCapacity)
          throw Error("invalid sealed Epoch");
      } else if (
        !route.transition ||
        route.transition.primary !== r.sourceDomain ||
        route.transition.successor !== post.outbox.identity ||
        BigInt(route.transition.activationBlock) <= 0n ||
        post.executionHeight < BigInt(route.transition.activationBlock)
      ) {
        throw Error("unconfigured historical Outbox instance");
      }
      const [outbox, codeHash] = await Promise.all([
        client.readContract({ address: route.dispatcher, abi: contracts, functionName: "outbox" }),
        client.readContract({
          address: route.dispatcher,
          abi: contracts,
          functionName: "outboxCodeHash",
        }),
      ]);
      await verifyOutboxOpening(
        post.executionStateRoot,
        outbox,
        codeHash,
        r,
        account,
        counts,
        roots,
      );
    }
    // The finality verifier can accept an ID before the Dispatcher can read it at this height.
    const [, installedID] = await client.readContract({
      address: route.settlement,
      abi: settlementRecord,
      functionName: "readAcceptedRecord",
      args: [height],
    });
    if (installedID !== acceptedID) throw Error("AcceptedRecord differs from target settlement");
    if (
      !(await client.readContract({
        address: route.finality,
        abi: contracts,
        functionName: "isAcceptedFinalized",
        args: [acceptedID],
      }))
    ) {
      const final = await binary(`v1/finality/${acceptedID}/${evidenceID}.bin`);
      if (keccak256(final) !== finalityDigest) throw Error("finality evidence digest mismatch");
      const [checkpoint, publicValues, bytes] = decodeAbiParameters(finalityCodec, final);
      const expected = encodeAbiParameters(
        parseAbiParameters("bytes32,address,bytes32,bytes32,bytes32,bytes32"),
        [route.network, route.settlement, route.instance, profileID, checkpoint, acceptedID],
      );
      if (
        publicValues !== expected ||
        !(await client.readContract({
          address: route.registry,
          abi: contracts,
          functionName: "registered",
          args: [checkpoint],
        }))
      )
        throw Error("unregistered checkpoint or incorrect finality public values");
      await client.simulateContract({
        address: route.finality,
        abi: contracts,
        functionName: "authenticateAcceptedFinality",
        args: [acceptedID, checkpoint, bytes],
      });
      txs.push({
        to: route.finality,
        data: encodeFunctionData({
          abi: contracts,
          functionName: "authenticateAcceptedFinality",
          args: [acceptedID, checkpoint, bytes],
        }),
        value: 0n,
      });
    }
    proof = { height, acceptedID, outboxAccount: account, tree: { count: counts, root: roots } };
  }
  const data =
    width === 1n
      ? encodeFunctionData({
          abi: contracts,
          functionName: wanted.requireGenericSuccess ? "executeGenericOrRevert" : "execute",
          args: [r, proof, canonicals[0], aux],
        })
      : encodeFunctionData({
          abi: contracts,
          functionName: "executeRange",
          args: [r, proof, canonicals, aux],
        });
  // The wallet simulates protected business execution with the actual payer and fee terms.
  if (txs.length === 0 && !wanted.requireGenericSuccess)
    await client.call({ to: route.dispatcher, data });
  txs.push({ to: route.dispatcher, data, value: 0n });
  return txs;
}

/** Try preferred evidence, other attestations for its root, then older covering roots. */
export async function discoverStaticExecution(
  origin: URL,
  client: PublicClient,
  route: StaticExecutionRoute,
  wanted: MessageRange & { requireGenericSuccess?: boolean },
  reader = new StaticReader(),
) {
  if (!isHash(wanted.tree) || wanted.epoch < 0n || wanted.nonce < 0n)
    throw Error("invalid message locator");
  const base = `v1/trees/${wanted.tree}/epochs/${wanted.epoch}`;
  const json = async (path: string) =>
    JSON.parse(new TextDecoder().decode(await reader.read(origin, path, 65536)));
  const tried = new Set<Hash>();
  let last: unknown;
  const attempt = async (id: unknown, expectedRoot?: Hash) => {
    if (typeof id !== "string" || !isHash(id) || tried.has(id)) return;
    tried.add(id);
    try {
      return {
        rootRef: id,
        transactions: await staticExecution(
          origin,
          client,
          route,
          wanted,
          id,
          expectedRoot,
          reader,
        ),
      };
    } catch (error) {
      if (error instanceof CatalogRootMismatch) tried.delete(id);
      last = error;
    }
  };
  async function* history(dir: string) {
    let { page } = await json(dir + "/index.json");
    const seen = new Set<Hash>();
    while (page) {
      if (!isHash(page) || seen.has(page) || seen.size >= 4096)
        throw Error("invalid static history chain");
      seen.add(page);
      const bytes = await reader.read(origin, dir + "/pages/" + page + ".json", 65536);
      if (keccak256(bytes) !== page) throw Error("static history page digest mismatch");
      const entry = JSON.parse(new TextDecoder().decode(bytes));
      yield entry.rootRef;
      page = entry.previous;
    }
  }
  try {
    const preferred = await json(base + "/latest.json");
    const result = await attempt(preferred.rootRef, preferred.rootIdentity);
    if (result) return result;
    if (isHash(preferred.rootIdentity)) {
      for await (const ref of history("v1/root-evidence/" + preferred.rootIdentity)) {
        const alternative = await attempt(ref, preferred.rootIdentity);
        if (alternative) return alternative;
      }
    }
  } catch (error) {
    last = error;
  }
  for await (const ref of history(base + "/roots")) {
    const result = await attempt(ref);
    if (result) return result;
  }
  throw Error("no usable published root for message", { cause: last });
}

/** Construct one ordinary transaction covering independently located ranges, in caller order. */
export async function discoverStaticBatch(
  origin: URL,
  client: PublicClient,
  route: StaticExecutionRoute,
  wanted: readonly (MessageRange & { rootRef?: Hash })[],
  reader = new StaticReader(),
) {
  // Both fresh Dispatchers apply the same workload bounds before any target call.
  if (!wanted.length || wanted.length > 32) throw Error("invalid execution batch range count");
  const messageCount = wanted.reduce((n, span) => n + (span.width ?? 1n), 0n);
  if (wanted.some((r) => (r.width ?? 1n) < 1n) || messageCount > 256n)
    throw Error("invalid execution batch message count");
  const roots: { identity: RootIdentity; authenticationEvidence: Hex }[] = [];
  const ranges: {
    rootIndex: number;
    startNonce: bigint;
    envelopes: readonly Hex[];
    auxiliaryHashes: readonly Hash[];
  }[] = [];
  const seen = new Map<Hash, number>();
  const positions = new Map<Hash, Set<bigint>>();
  const dependencies = new Map<Hash, Tx>();
  const refs: Hash[] = [];
  for (const request of wanted) {
    const plan =
      request.rootRef === undefined
        ? await discoverStaticExecution(origin, client, route, request, reader)
        : {
            rootRef: request.rootRef,
            transactions: await staticExecution(
              origin,
              client,
              route,
              request,
              request.rootRef,
              undefined,
              reader,
            ),
          };
    refs.push(plan.rootRef);
    const delivery = plan.transactions.at(-1)!;
    const call = decodeFunctionData({ abi: contracts, data: delivery.data });
    if (call.functionName !== "execute" && call.functionName !== "executeRange")
      throw Error("unexpected delivery ABI");
    const [identity, opening, raw, auxiliaryHashes] = call.args;
    const id = bridgeRootIdentityID(identity);
    let rootIndex = seen.get(id);
    if (rootIndex === undefined) {
      rootIndex = roots.length;
      seen.set(id, rootIndex);
      const evidence =
        opening.acceptedID === zeroHash
          ? "0x"
          : encodeAbiParameters(
              parseAbiParameters(
                "(uint64 height,bytes32 acceptedID,bytes[] outboxAccount,(bytes[] count,bytes[] root) tree)",
              ),
              [opening],
            );
      roots.push({ identity, authenticationEvidence: evidence });
      // Only this opening is included in the Dispatcher call for the shared root.
      const prerequisite = plan.transactions.at(-2);
      if (prerequisite && !dependencies.has(opening.acceptedID))
        dependencies.set(opening.acceptedID, prerequisite);
    }
    const envelopes = typeof raw === "string" ? [raw] : raw;
    const nonces = positions.get(identity.sourceDomain) ?? new Set<bigint>();
    positions.set(identity.sourceDomain, nonces);
    for (let i = 0; i < envelopes.length; i++) {
      const nonce = request.nonce + BigInt(i);
      if (nonces.has(nonce)) throw Error("overlapping source positions");
      nonces.add(nonce);
    }
    ranges.push({ rootIndex, startNonce: request.nonce, envelopes, auxiliaryHashes });
  }
  const data = encodeFunctionData({
    abi: contracts,
    functionName: "executeMessages",
    args: [{ roots, ranges }],
  });
  if (!dependencies.size) await client.call({ to: route.dispatcher, data });
  return {
    rootRefs: refs,
    transactions: [...dependencies.values(), { to: route.dispatcher, data, value: 0n }],
  };
}
