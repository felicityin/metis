use crate::{NetworkInstanceID, keccak256};
type Bytes = [u8; 32];
type Result<T> = std::result::Result<T, &'static str>;
pub(crate) const DEPTH: usize = 256;
pub(crate) fn hash(label: &[u8], fields: &[&[u8]]) -> Bytes {
    let mut input = label.to_vec();
    input.resize(32, 0);
    for field in fields {
        input.extend_from_slice(field);
    }
    keccak256(&input).0
}
pub(crate) fn node(left: &Bytes, right: &Bytes) -> Bytes {
    hash(b"METIS_STATE_NODE", &[left, right])
}

pub(crate) fn take<'a>(data: &mut &'a [u8], count: usize) -> Result<&'a [u8]> {
    let (front, rest) = data.split_at_checked(count).ok_or("truncated proof")?;
    *data = rest;
    Ok(front)
}
pub(crate) fn bit(key: &Bytes, level: usize) -> bool {
    key[level / 8] & (0x80 >> (level % 8)) != 0
}

pub(crate) struct Helpers<'a> {
    pub(crate) bits: &'a [u8],
    pub(crate) hashes: &'a [u8],
    pub(crate) index: usize,
}
impl Helpers<'_> {
    pub(crate) fn next(&mut self, default: Bytes) -> Result<Bytes> {
        let i = self.index;
        self.index += 1;
        if self.bits.get(i / 8).ok_or("truncated proof")? & (1 << (i % 8)) == 0 {
            return Ok(default);
        }
        let sibling = take(&mut self.hashes, 32)?.try_into().unwrap();
        if sibling == default {
            return Err("redundant default helper");
        }
        Ok(sibling)
    }
}
pub(crate) fn empty_nodes(network: NetworkInstanceID) -> [Bytes; DEPTH + 1] {
    let mut empty = [[0; 32]; DEPTH + 1];
    empty[0] = hash(b"METIS_STATE_EMPTY", &[&(network.0).0]);
    for h in 1..=DEPTH {
        empty[h] = node(&empty[h - 1], &empty[h - 1]);
    }
    empty
}

pub(crate) struct Leaf {
    pub(crate) path: Bytes,
    pub(crate) before: Bytes,
    pub(crate) after: Bytes,
}
pub(crate) fn roots(
    leaves: &[Leaf],
    level: usize,
    empty: &[Bytes; DEPTH + 1],
    helpers: &mut Helpers<'_>,
) -> Result<(Bytes, Bytes)> {
    if leaves.is_empty() {
        let h = helpers.next(empty[DEPTH - level])?;
        return Ok((h, h));
    }
    if level == DEPTH {
        return Ok((leaves[0].before, leaves[0].after));
    }
    let (left, right) = leaves.split_at(leaves.partition_point(|v| !bit(&v.path, level)));
    let (l0, l1) = roots(left, level + 1, empty, helpers)?;
    let (r0, r1) = roots(right, level + 1, empty, helpers)?;
    let before = node(&l0, &r0);
    Ok((
        before,
        if (l0, r0) == (l1, r1) {
            before
        } else {
            node(&l1, &r1)
        },
    ))
}
