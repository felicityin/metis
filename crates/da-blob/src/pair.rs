//! Two ordered blobs carrying a stream of independently framed segments.
use super::{BLOB_BYTES, CAPACITY, Position, decode_segment};
use alloy_primitives::Keccak256;
use anyhow::{Result, ensure};

// Three 32-byte identifiers, two versioned hashes, final blob length (big endian).
pub const CONTEXT_BYTES: usize = 164;

pub fn public_values(context: &[u8], blobs: &[[u8; BLOB_BYTES]; 2]) -> Result<Vec<u8>> {
    ensure!(context.len() == CONTEXT_BYTES, "invalid pair context");
    let last_len = u32::from_be_bytes(context[160..].try_into()?) as usize;
    ensure!(
        (1..=CAPACITY).contains(&last_len),
        "invalid final blob extent"
    );
    let mut stream = Vec::with_capacity(CAPACITY + last_len);
    let mut public = context.to_vec();
    for (index, blob) in blobs.iter().enumerate() {
        let pos = Position {
            network: context[..32].try_into()?,
            settlement: context[32..64].try_into()?,
            batch: context[64..96].try_into()?,
            index: index as u32,
        };
        let start = 96 + 32 * index;
        let bound = pos.bind(
            blob,
            context[start..start + 32].try_into()?,
            if index == 0 { CAPACITY } else { last_len },
        )?;
        public.extend_from_slice(&bound.point);
        public.extend_from_slice(&bound.claim);
        stream.extend_from_slice(&bound.payload);
    }
    let mut remaining = stream.as_slice();
    let mut records = Keccak256::new();
    while !remaining.is_empty() {
        let header = remaining
            .get(..22)
            .ok_or_else(|| anyhow::anyhow!("truncated segment header"))?;
        let size = usize::try_from(u64::from_le_bytes(header[14..22].try_into()?))?;
        let end = size
            .checked_add(header.len())
            .ok_or_else(|| anyhow::anyhow!("segment size overflow"))?;
        let (segment, tail) = remaining
            .split_at_checked(end)
            .ok_or_else(|| anyhow::anyhow!("truncated segment body"))?;
        records.update(decode_segment(segment, CAPACITY)?);
        remaining = tail;
    }
    public.extend_from_slice(records.finalize().as_slice());
    Ok(public)
}
