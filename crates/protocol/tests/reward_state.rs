#[path = "support/hash.rs"]
mod hash;
use hash::tagged;

use alloy_primitives::{U256, hex};
use metis_protocol::{
    Hash, NetworkInstanceID,
    reward_state::{
        Action, ConsensusStateRoot, Operation, Reward, RewardBatch, RewardKey, Verifier,
    },
};
use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::{collections::BTreeMap, env, fs};

#[derive(Deserialize)]
struct Proofs {
    singles: Vec<String>,
    batch: String,
}
#[derive(Deserialize)]
struct Key {
    kind: u16,
    index: u64,
    address: String,
    identity: String,
    key: String,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct LeafRecord {
    value: String,
    value_root: String,
    leaf: String,
}
#[derive(Deserialize)]
struct Op {
    action: String,
    key: usize,
    amount: String,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Fixture {
    network: String,
    keys: Vec<Key>,
    initial: Vec<[usize; 3]>,
    ops: Vec<Op>,
    records: Vec<LeafRecord>,
    single_leaf_root: String,
    zero_leaf_root: String,
    old_root: String,
    new_root: String,
    empty_root: String,
    batch_slots: usize,
    read_only_batch: String,
    wrong_roots: BTreeMap<String, String>,
    #[serde(flatten)]
    proofs: Proofs,
}
fn decode<const N: usize>(s: &str) -> [u8; N] {
    hex::decode(s).unwrap().try_into().unwrap()
}
fn root(s: &str) -> ConsensusStateRoot {
    ConsensusStateRoot(Hash(decode(s)))
}
impl Fixture {
    fn load() -> Self {
        serde_json::from_str(include_str!("../../../spec/testvectors/reward_state.json")).unwrap()
    }
    fn verifier(&self) -> Verifier {
        Verifier::new(NetworkInstanceID(Hash(decode(&self.network))))
    }
    fn key(&self, i: usize) -> RewardKey {
        let key = &self.keys[i];
        match key.kind {
            1 if key.index == 0 => RewardKey::Validator(decode(&key.address)),
            2 => RewardKey::Sequencer(key.index, decode(&key.address)),
            _ => panic!("unknown fixture key"),
        }
    }
    fn ops(&self) -> Vec<Operation> {
        self.ops
            .iter()
            .map(|op| {
                let n = op.amount.parse().unwrap();
                let action = match op.action.as_str() {
                    "read" if n == U256::ZERO => Action::Read,
                    "delete" if n == U256::ZERO => Action::Delete,
                    "credit" => Action::Credit(n),
                    "reserve" => Action::Reserve(n),
                    "pay" => Action::Pay(n),
                    _ => panic!("unknown fixture action"),
                };
                Operation {
                    key: self.key(op.key),
                    action,
                }
            })
            .collect()
    }
}
#[test]
fn reward_leaf_commitments() {
    let f = Fixture::load();
    let verifier = f.verifier();
    let schema: serde_json::Value =
        serde_json::from_str(include_str!("../../../spec/state/rewards.json")).unwrap();
    let namespaces = schema["namespaces"].as_array().unwrap();
    for k in &f.keys {
        let mut identity = Vec::new();
        if k.kind == 2 {
            identity.extend(k.index.to_le_bytes());
        }
        identity.extend(decode::<20>(&k.address));
        assert_eq!(hex::encode(&identity), k.identity);
        assert_eq!(
            hex::encode(tagged(
                b"METIS_STATE_KEY",
                &[&decode::<32>(&f.network), &k.kind.to_le_bytes(), &identity]
            )),
            k.key
        );
    }
    assert_eq!(f.initial.len(), f.records.len());
    for (i, (&[index, total, reserved], record)) in f.initial.iter().zip(&f.records).enumerate() {
        let key = f.key(index);
        let k = &f.keys[index];
        let value = [
            U256::from(total).to_le_bytes::<32>(),
            U256::from(reserved).to_le_bytes::<32>(),
        ]
        .concat();
        assert_eq!(hex::encode(&value), record.value);
        let ns = namespaces
            .iter()
            .find(|ns| ns["namespaceU16"].as_u64() == Some(k.kind.into()))
            .unwrap();
        let value_type = u16::try_from(ns["valueTypeU16"].as_u64().unwrap()).unwrap();
        let schema_id = u16::try_from(ns["schemaU16"].as_u64().unwrap()).unwrap();
        let value_root = Sha256::digest(&value);
        assert_eq!(hex::encode(value_root), record.value_root);
        assert_eq!(
            hex::encode(tagged(
                b"METIS_STATE_LEAF",
                &[
                    &decode::<32>(&k.key),
                    &value_type.to_le_bytes(),
                    &schema_id.to_le_bytes(),
                    &value_root
                ]
            )),
            record.leaf
        );
        if i == 0 || total == 0 && reserved == 0 {
            // A present record opens with selector 1; isolated leaves have only default siblings.
            let mut proof = vec![1];
            proof.extend_from_slice(&value);
            let singleton = root(if i == 0 {
                &f.single_leaf_root
            } else {
                &f.zero_leaf_root
            });
            proof.extend([0; 32]);
            assert_eq!(
                verifier.single(singleton, key, &proof).unwrap(),
                Some(Reward {
                    total: U256::from(total),
                    reserved: U256::from(reserved)
                })
            );
            assert_ne!(singleton, root(&f.empty_root));
        }
    }
}

#[test]
fn verify_reward_exchange() {
    let f = Fixture::load();
    let verifier = f.verifier();
    let parent = root(&f.old_root);
    let exported = env::var_os("METIS_REWARD_PROOFS")
        .map(|path| serde_json::from_slice::<Proofs>(&fs::read(path).unwrap()).unwrap());
    let proofs = exported.as_ref().unwrap_or(&f.proofs);
    assert_eq!(proofs.singles.len(), f.keys.len());
    for (i, encoded) in proofs.singles.iter().enumerate() {
        let expected = f
            .initial
            .iter()
            .find(|row| row[0] == i)
            .map(|[_, total, reserved]| Reward {
                total: U256::from(*total),
                reserved: U256::from(*reserved),
            });
        assert_eq!(
            verifier
                .single(parent, f.key(i), &hex::decode(encoded).unwrap())
                .unwrap(),
            expected
        );
    }
    let proof = hex::decode(&proofs.batch).unwrap();
    let ops = f.ops();
    assert_eq!(
        verifier.batch(parent, &ops, &proof).unwrap(),
        root(&f.new_root)
    );
    if let Some(path) = env::var_os("METIS_REWARD_WORKLOAD") {
        let batch = RewardBatch {
            network: NetworkInstanceID(Hash(decode(&f.network))),
            parent,
            operations: ops.clone(),
            witness: proof.clone(),
        };
        fs::write(
            path,
            serde_json::to_vec(&(batch, root(&f.new_root))).unwrap(),
        )
        .unwrap();
    }
    let mut reordered = ops.clone();
    reordered.swap(3, 4);
    assert_eq!(
        verifier.batch(parent, &reordered, &proof),
        Err("insufficient available reward")
    );
    // Reject mutations to the actual exchanged bytes as well as the static vectors.
    for (index, reason) in [
        (0, "unexpected batch key"),
        (32, "unexpected batch key"),
        (66, "incorrect parent root"),
        (proof.len() - 1, "incorrect parent root"),
    ] {
        let mut altered = proof.clone();
        altered[index] ^= 1;
        assert_eq!(
            verifier.batch(parent, &ops, &altered),
            Err(reason),
            "altered byte {index}"
        );
    }
    assert_eq!(
        verifier.batch(root(&f.new_root), &ops, &proof),
        Err("incorrect parent root")
    );
}

#[test]
fn canonical_proofs() {
    let f = Fixture::load();
    let v = f.verifier();
    let parent = root(&f.old_root);
    let ops = f.ops();
    let single = hex::decode(&f.proofs.singles[0]).unwrap();
    for wrong in f.wrong_roots.values() {
        assert_eq!(
            v.single(root(wrong), f.key(0), &single),
            Err("invalid proof or root")
        );
    }
    let other = Verifier::new(NetworkInstanceID(Hash([0; 32])));
    let batch = hex::decode(&f.proofs.batch).unwrap();
    assert_eq!(
        other.single(parent, f.key(0), &single),
        Err("invalid proof or root")
    );
    assert_eq!(
        other.batch(parent, &ops, &batch),
        Err("unexpected batch key")
    );
    assert_eq!(
        v.single(parent, f.key(1), &single),
        Err("invalid proof or root")
    );
    let mut bad = single.clone();
    bad[33] = 255;
    assert_eq!(
        v.single(parent, f.key(0), &bad),
        Err("reserved exceeds total")
    );
    assert_eq!(
        v.single(parent, f.key(0), &single[..single.len() - 1]),
        Err("truncated proof")
    );
    bad = single.clone();
    bad.push(0);
    assert_eq!(
        v.single(parent, f.key(0), &bad),
        Err("invalid proof or root")
    );
    let mut bad = batch.clone();
    bad.push(0);
    assert_eq!(v.batch(parent, &ops, &bad), Err("trailing proof bytes"));
    assert_eq!(
        v.batch(parent, &ops, &batch[..batch.len() - 1]),
        Err("truncated proof")
    );
    bad = batch.clone();
    bad[32] = 2;
    assert_eq!(v.batch(parent, &ops, &bad), Err("invalid reward record"));
    // First entry is absent, next entry has a value.
    bad = batch.clone();
    bad.copy_within(0..32, 33);
    assert_eq!(v.batch(parent, &ops, &bad), Err("unexpected batch key"));
    bad = batch.clone();
    bad[33 + 32 + 1 + 32] = 255;
    assert_eq!(v.batch(parent, &ops, &bad), Err("reserved exceeds total"));
    // Bitmap padding is not a second representation of the same batch.
    let bitmap_start = 4 * 33 + 3 * 64;
    assert!(!f.batch_slots.is_multiple_of(8));
    bad = batch.clone();
    bad[bitmap_start + f.batch_slots / 8] |= 0x80;
    assert_eq!(
        v.batch(parent, &ops, &bad),
        Err("nonzero unused bitmap bits")
    );
    let read = [Operation {
        key: f.key(0),
        action: Action::Read,
    }];
    let mut helpers = hex::decode(&f.read_only_batch).unwrap();
    assert_eq!(v.batch(parent, &read, &helpers).unwrap(), parent);
    let hashes = &mut helpers[32 + 65 + 32..];
    assert!(hashes.len() >= 64);
    hashes[..64].rotate_left(32);
    assert_eq!(
        v.batch(parent, &read, &helpers),
        Err("incorrect parent root")
    );
    // An absence proof for the empty tree normally has no explicit hashes.
    let empty_leaf = tagged(b"METIS_STATE_EMPTY", &[&decode::<32>(&f.network)]);
    let mut redundant = vec![0; 33];
    redundant[1] = 1;
    redundant.extend(empty_leaf);
    assert_eq!(
        v.single(root(&f.empty_root), f.key(0), &redundant),
        Err("redundant default helper")
    );
    // For one key, the leaf sibling's DFS slot follows the left branches emitted
    // before the target. Their count equals the number of set bits above the leaf.
    let path = decode::<32>(&f.keys[0].key);
    let slot =
        path.iter().map(|b| b.count_ones() as usize).sum::<usize>() - (path[31] & 1) as usize;
    let mut batch = path.to_vec();
    batch.extend([0; 33]);
    batch[33 + slot / 8] |= 1 << (slot % 8);
    batch.extend(empty_leaf);
    assert_eq!(
        v.batch(root(&f.empty_root), &read, &batch),
        Err("redundant default helper")
    );
}
#[test]
fn uint256_and_deletion() {
    let f = Fixture::load();
    let key = f.key(0);
    let verifier = f.verifier();
    let empty = root(&f.empty_root);
    // A single requested key in an empty tree has 256 default frontier positions.
    let mut proof = hex::decode(&f.keys[0].key).unwrap();
    proof.extend([0; 33]);
    let run = |actions: &[Action]| {
        let ops = actions
            .iter()
            .map(|a| Operation { key, action: *a })
            .collect::<Vec<_>>();
        verifier.batch(empty, &ops, &proof)
    };
    assert_eq!(
        run(&[Action::Credit(U256::MAX), Action::Credit(U256::ONE)]),
        Err("reward total overflow")
    );
    assert_eq!(
        run(&[Action::Pay(U256::ONE)]),
        Err("insufficient reservation")
    );
    assert_eq!(
        run(&[Action::Reserve(U256::ONE)]),
        Err("insufficient available reward")
    );
    assert_eq!(
        run(&[Action::Credit(U256::ONE), Action::Delete]),
        Err("outstanding reward cannot be deleted")
    );
    assert_eq!(
        run(&[Action::Credit(U256::ONE), Action::Reserve(U256::ZERO)]),
        Err("insufficient available reward")
    );
    assert_eq!(
        run(&[
            Action::Credit(U256::ONE),
            Action::Reserve(U256::ONE),
            Action::Pay(U256::ZERO)
        ]),
        Err("insufficient reservation")
    );
    let lifecycle = [
        Action::Credit(U256::MAX),
        Action::Reserve(U256::MAX),
        Action::Pay(U256::MAX),
    ];
    assert_ne!(run(&lifecycle).unwrap(), empty);
    let mut deleted = lifecycle.to_vec();
    deleted.push(Action::Delete);
    assert_eq!(run(&deleted).unwrap(), empty);
    assert_eq!(run(&[Action::Read]).unwrap(), empty);
}

// The same independently generated sparse-tree roots must hold through the
// RLP frontier used by a signed Replay Witness.
#[test]
fn replay_frontier_open_update_and_remove() {
    use metis_native_state::frontier::Frontier;
    let f = Fixture::load();
    let network = NetworkInstanceID(Hash(decode(&f.network)));
    let path = decode::<32>(&f.keys[0].key);
    let expected = decode::<32>(&f.records[0].value_root);
    let value = hex::decode(&f.records[0].value).unwrap();
    let empty = tagged(b"METIS_STATE_EMPTY", &[&network.0.0]);
    #[derive(alloy_rlp::RlpEncodable)]
    struct Leaf<'a> {
        path: [u8; 32],
        hash: [u8; 32],
        value: &'a [u8],
    }
    #[derive(alloy_rlp::RlpEncodable)]
    struct Proof<'a> {
        leaves: Vec<Leaf<'a>>,
        bitmap: [u8; 32],
        helpers: &'a [u8],
    }
    let make = |hash, value: &[u8]| {
        alloy_rlp::encode(Proof {
            leaves: vec![Leaf { path, hash, value }],
            bitmap: [0; 32],
            helpers: &[],
        })
    };
    let encoded = make(empty, &[]);
    let empty_root = Hash(decode(&f.empty_root));
    let full_root = Hash(decode(&f.single_leaf_root));
    let mut frontier = Frontier::open(network, empty_root, &encoded).unwrap();
    assert_eq!(
        frontier
            .read(path, 1, |_| Err::<((), _), _>("unexpected preimage"))
            .unwrap(),
        None
    );
    assert_eq!(
        frontier.write([7; 32], 1, Some(expected)),
        Err("missing native witness path")
    );
    frontier.store(path, 1, expected, value.clone()).unwrap();
    assert_eq!(frontier.root().unwrap(), full_root);
    let check = |raw: &[u8]| Ok(((), Sha256::digest(raw).into()));
    assert_eq!(frontier.read(path, 1, check).unwrap(), Some(()));
    frontier.write(path, 1, None).unwrap();
    assert_eq!(frontier.root().unwrap(), empty_root);
    let bad = make(decode(&f.records[0].leaf), &[0; 64]);
    let f = Frontier::open(network, full_root, &bad).unwrap();
    assert_eq!(
        f.read(path, 1, check),
        Err("native preimage commitment mismatch")
    );
    assert!(matches!(
        Frontier::open(network, empty_root, &bad),
        Err("native frontier parent root mismatch")
    ));
}
