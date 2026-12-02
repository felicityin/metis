use crate::{Hash, identity::hash_root_with_domain};

/// SSZ hash_tree_root of an unsigned native block header.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct HeaderRoot(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct BlockIDDomain(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct BlockSigningDomain(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct BlockID(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct SignDigest(pub Hash);

pub fn derive_block_id(root: HeaderRoot, domain: BlockIDDomain) -> BlockID {
    BlockID(hash_root_with_domain(root.0, domain.0))
}

pub fn derive_sign_digest(root: HeaderRoot, domain: BlockSigningDomain) -> SignDigest {
    SignDigest(hash_root_with_domain(root.0, domain.0))
}
