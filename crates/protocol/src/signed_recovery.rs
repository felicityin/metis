use crate::RecoveryNotice;
use ssz_derive::{Decode, Encode};
use ssz_types::{
    VariableList,
    typenum::{U96, Unsigned},
};
use tree_hash_derive::TreeHash;

pub const MAX_RECOVERY_SIGNATURE_BYTES: usize = U96::USIZE;

/// The §2.9.2 signed envelope. The schema bounds bytes independently of signer authorization.
#[derive(Debug, Default, PartialEq, Eq, Encode, Decode, TreeHash)]
pub struct SignedRecoveryNotice {
    notice: RecoveryNotice,
    signature: VariableList<u8, U96>,
}

impl SignedRecoveryNotice {
    pub fn new(notice: RecoveryNotice, signature: VariableList<u8, U96>) -> Self {
        Self { notice, signature }
    }

    pub fn notice(&self) -> &RecoveryNotice {
        &self.notice
    }

    pub fn original_height_validator_signature(&self) -> &[u8] {
        &self.signature
    }
}
