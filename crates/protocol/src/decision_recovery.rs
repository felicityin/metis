use crate::SignedRecoveryNotice;
use ssz::{Decode, DecodeError, SszDecoderBuilder};
use ssz_derive::Encode;
use tree_hash::{Hash256, PackedEncoding, TreeHash, TreeHashType};

/// Recovery fields of a final result body, with the round and notice bound at construction.
#[derive(Debug, Default, PartialEq, Eq, Encode)]
pub struct DecisionRecovery {
    decision_recovery_round: u64,
    actual_recovery_notice: Option<SignedRecoveryNotice>,
}

impl DecisionRecovery {
    pub fn new(round: u64, notice: Option<SignedRecoveryNotice>) -> Result<Self, DecodeError> {
        match (round, notice.as_ref()) {
            (0, None) => {}
            (0, Some(_)) => {
                return Err(DecodeError::BytesInvalid(
                    "round zero carries a recovery notice".into(),
                ));
            }
            (_, None) => {
                return Err(DecodeError::BytesInvalid(
                    "missing recovery notice for positive round".into(),
                ));
            }
            (_, Some(n)) if n.notice().recovery_round != round => {
                return Err(DecodeError::BytesInvalid(
                    "recovery notice round differs from decision round".into(),
                ));
            }
            _ => {}
        }
        Ok(Self {
            decision_recovery_round: round,
            actual_recovery_notice: notice,
        })
    }

    pub fn decision_recovery_round(&self) -> u64 {
        self.decision_recovery_round
    }

    pub fn actual_recovery_notice(&self) -> Option<&SignedRecoveryNotice> {
        self.actual_recovery_notice.as_ref()
    }
}

impl Decode for DecisionRecovery {
    fn is_ssz_fixed_len() -> bool {
        false
    }

    fn from_ssz_bytes(bytes: &[u8]) -> Result<Self, DecodeError> {
        let mut builder = SszDecoderBuilder::new(bytes);
        builder.register_type::<u64>()?;
        builder.register_type::<Option<SignedRecoveryNotice>>()?;
        let mut decoder = builder.build()?;
        Self::new(decoder.decode_next()?, decoder.decode_next()?)
    }
}

impl TreeHash for DecisionRecovery {
    fn tree_hash_type() -> TreeHashType {
        TreeHashType::Container
    }

    fn tree_hash_packed_encoding(&self) -> PackedEncoding {
        unreachable!("containers are not packed")
    }

    fn tree_hash_packing_factor() -> usize {
        unreachable!("containers are not packed")
    }

    fn tree_hash_root(&self) -> Hash256 {
        let (selector, value_root) = match &self.actual_recovery_notice {
            None => (0, Hash256::ZERO),
            Some(notice) => (1, notice.tree_hash_root()),
        };
        let union_root = tree_hash::mix_in_selector(&value_root, selector)
            .expect("valid recovery notice selector");
        let fields = [
            self.decision_recovery_round.tree_hash_root().0,
            union_root.0,
        ];
        tree_hash::merkle_root(fields.as_flattened(), fields.len())
    }
}
