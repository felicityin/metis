use crate::{
    Hash, NetworkInstanceID,
    smt::{DEPTH, Helpers, bit, empty_nodes, hash, node, take},
};
use alloy_primitives::U256;
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;

type Bytes = [u8; 32];
const SIBLING_BITMAP_BYTES: usize = DEPTH / 8;
const SCHEMA: u16 = 1;
type Result<T> = std::result::Result<T, &'static str>;

#[derive(Debug, PartialEq, Eq, Clone, Copy, serde::Serialize, serde::Deserialize)]
pub struct ConsensusStateRoot(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub enum RewardKey {
    Validator([u8; 20]),
    Sequencer(u64, [u8; 20]),
}
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Reward {
    pub total: U256,
    pub reserved: U256,
}
#[derive(Debug, Clone, Copy, serde::Serialize, serde::Deserialize)]
pub enum Action {
    Read,
    Credit(U256),
    Reserve(U256),
    Pay(U256),
    Delete,
}
#[derive(Debug, Clone, Copy, serde::Serialize, serde::Deserialize)]
pub struct Operation {
    pub key: RewardKey,
    pub action: Action,
}

#[derive(serde::Serialize, serde::Deserialize)]
pub struct RewardBatch {
    pub network: NetworkInstanceID,
    pub parent: ConsensusStateRoot,
    pub operations: Vec<Operation>,
    pub witness: Vec<u8>,
}

impl RewardBatch {
    pub fn verify(&self) -> Result<ConsensusStateRoot> {
        Verifier::new(self.network).batch(self.parent, &self.operations, &self.witness)
    }
}

struct RewardSchema {
    namespace: u16,
    value_type: u16,
}
impl RewardKey {
    fn schema(self) -> RewardSchema {
        match self {
            Self::Validator(_) => RewardSchema {
                namespace: crate::namespace::VALIDATOR_BID,
                value_type: 1,
            },
            Self::Sequencer(..) => RewardSchema {
                namespace: crate::namespace::SEQUENCER_REWARD,
                value_type: 2,
            },
        }
    }
    fn path(self, network: NetworkInstanceID) -> Result<Bytes> {
        let kind = self.schema().namespace.to_le_bytes();
        let network = (network.0).0;
        Ok(match self {
            Self::Validator(a) => hash(b"METIS_STATE_KEY", &[&network, &kind, &a]),
            Self::Sequencer(0, _) => return Err("reserved sequencer index"),
            Self::Sequencer(i, a) => {
                hash(b"METIS_STATE_KEY", &[&network, &kind, &i.to_le_bytes(), &a])
            }
        })
    }
}
fn read_record(data: &mut &[u8]) -> Result<Option<Reward>> {
    match take(data, 1)?[0] {
        0 => Ok(None),
        1 => {
            let total = U256::from_le_slice(take(data, U256::BYTES)?);
            let reserved = U256::from_le_slice(take(data, U256::BYTES)?);
            if total < reserved {
                return Err("reserved exceeds total");
            }
            Ok(Some(Reward { total, reserved }))
        }
        _ => Err("invalid reward record"),
    }
}
struct Entry {
    path: Bytes,
    key: RewardKey,
    value: Option<Reward>,
}
impl Entry {
    fn leaf(&self, empty: Bytes) -> Bytes {
        let Some(v) = self.value else { return empty };
        let root = Sha256::new()
            .chain_update(v.total.to_le_bytes::<32>())
            .chain_update(v.reserved.to_le_bytes::<32>())
            .finalize();
        hash(
            b"METIS_STATE_LEAF",
            &[
                &self.path,
                &self.key.schema().value_type.to_le_bytes(),
                &SCHEMA.to_le_bytes(),
                &root,
            ],
        )
    }
    fn apply(&mut self, action: Action) -> Result<()> {
        let mut v = self.value.unwrap_or_default();
        match action {
            Action::Read => return Ok(()),
            Action::Delete => {
                if v.total != U256::ZERO {
                    return Err("outstanding reward cannot be deleted");
                }
                self.value = None;
                return Ok(());
            }
            Action::Credit(n) => v.total = v.total.checked_add(n).ok_or("reward total overflow")?,
            Action::Reserve(n) => {
                if n == U256::ZERO || n > v.total - v.reserved {
                    return Err("insufficient available reward");
                }
                v.reserved += n;
            }
            Action::Pay(n) => {
                if n == U256::ZERO || n > v.reserved {
                    return Err("insufficient reservation");
                }
                v.total -= n;
                v.reserved -= n;
            }
        }
        self.value = Some(v);
        Ok(())
    }
}

/// Fixed development profile. The caller authenticates the network and the expected parent root.
pub struct Verifier {
    network: NetworkInstanceID,
    empty: [Bytes; DEPTH + 1],
}
impl Verifier {
    pub fn new(network: NetworkInstanceID) -> Self {
        let empty = empty_nodes(network);
        Self { network, empty }
    }
    pub fn single(
        &self,
        parent: ConsensusStateRoot,
        key: RewardKey,
        mut proof: &[u8],
    ) -> Result<Option<Reward>> {
        let entry = Entry {
            path: key.path(self.network)?,
            key,
            value: read_record(&mut proof)?,
        };
        let mut cur = entry.leaf(self.empty[0]);
        let mut siblings = Helpers {
            bits: take(&mut proof, SIBLING_BITMAP_BYTES)?,
            hashes: proof,
            index: 0,
        };
        for (height, &default) in self.empty[..DEPTH].iter().enumerate() {
            let other = siblings.next(default)?;
            cur = if bit(&entry.path, DEPTH - 1 - height) {
                node(&other, &cur)
            } else {
                node(&cur, &other)
            };
        }
        if !siblings.hashes.is_empty() || Hash(cur) != parent.0 {
            return Err("invalid proof or root");
        }
        Ok(entry.value)
    }
    pub fn batch(
        &self,
        parent: ConsensusStateRoot,
        ops: &[Operation],
        mut proof: &[u8],
    ) -> Result<ConsensusStateRoot> {
        if ops.is_empty() {
            return Err("empty reward batch");
        }
        let mut keys = BTreeMap::new();
        let mut paths = Vec::with_capacity(ops.len());
        for op in ops {
            let path = op.key.path(self.network)?;
            keys.insert(path, op.key);
            paths.push(path);
        }
        let mut entries = Vec::with_capacity(keys.len());
        for (path, key) in keys {
            if take(&mut proof, path.len())? != path {
                return Err("unexpected batch key");
            }
            entries.push(Entry {
                path,
                key,
                value: read_record(&mut proof)?,
            });
        }
        // Every unary node of the induced trie contributes one frontier position.
        let slots = frontier_size(&entries, 0);
        let bits = take(&mut proof, usize::div_ceil(slots, 8))?;
        if !slots.is_multiple_of(8) && bits[slots / 8] >> (slots % 8) != 0 {
            return Err("nonzero unused bitmap bits");
        }
        let root = |entries: &[Entry]| -> Result<ConsensusStateRoot> {
            let mut helpers = Helpers {
                bits,
                hashes: proof,
                index: 0,
            };
            let reconstructed = self.subtree(entries, 0, &mut helpers)?;
            if !helpers.hashes.is_empty() {
                return Err("trailing proof bytes");
            }
            Ok(ConsensusStateRoot(Hash(reconstructed)))
        };
        if root(&entries)? != parent {
            return Err("incorrect parent root");
        }
        for (p, op) in paths.iter().zip(ops) {
            let i = entries.binary_search_by_key(p, |e| e.path).unwrap();
            entries[i].apply(op.action)?;
        }
        root(&entries)
    }
    fn subtree(&self, entries: &[Entry], level: usize, helpers: &mut Helpers<'_>) -> Result<Bytes> {
        if entries.is_empty() {
            return helpers.next(self.empty[DEPTH - level]);
        }
        if level == DEPTH {
            return Ok(entries[0].leaf(self.empty[0]));
        }
        let (left, right) = split(entries, level);
        Ok(node(
            &self.subtree(left, level + 1, helpers)?,
            &self.subtree(right, level + 1, helpers)?,
        ))
    }
}
fn split(entries: &[Entry], level: usize) -> (&[Entry], &[Entry]) {
    entries.split_at(entries.partition_point(|e| !bit(&e.path, level)))
}
fn frontier_size(entries: &[Entry], level: usize) -> usize {
    match entries.len() {
        0 => 1,
        1 => DEPTH - level,
        _ => {
            let (left, right) = split(entries, level);
            frontier_size(left, level + 1) + frontier_size(right, level + 1)
        }
    }
}
