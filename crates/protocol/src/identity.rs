pub use metis_native_state::{Hash, NetworkInstanceID, keccak256};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub struct ProtocolProfileID(pub Hash);

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub struct ExecutionProfileID(pub Hash);

/// References to native and execution rules supplied by the authenticated context.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub struct Profile {
    pub protocol: ProtocolProfileID,
    pub execution: ExecutionProfileID,
}

pub(crate) fn hash_root_with_domain(Hash(root): Hash, Hash(domain): Hash) -> Hash {
    let mut preimage = [0; 64];
    preimage[..32].copy_from_slice(&root);
    preimage[32..].copy_from_slice(&domain);
    keccak256(&preimage)
}
