#[path = "support/invalid_ssz.rs"]
mod invalid_ssz;

use alloy_primitives::hex;
use std::collections::BTreeMap;

use metis_protocol::{MAX_RECOVERY_SIGNATURE_BYTES, RecoveryNotice, SignedRecoveryNotice};
use serde::Deserialize;
use ssz::{Decode, Encode};
use tree_hash::TreeHash;

#[derive(Deserialize)]
struct Vectors {
    valid: Vec<Case>,
    invalid: BTreeMap<String, invalid_ssz::InvalidWire>,
}

#[derive(Deserialize)]
struct Case {
    name: String,
    notice_ssz: String,
    signature: String,
    ssz: String,
    root: String,
}

#[test]
fn shared_signed_recovery_vectors() {
    let vectors: Vectors = serde_json::from_str(include_str!(
        "../../../spec/testvectors/signed_recovery_notice.json"
    ))
    .unwrap();
    for case in vectors.valid {
        let notice =
            RecoveryNotice::from_ssz_bytes(&hex::decode(case.notice_ssz).unwrap()).unwrap();
        let signature = hex::decode(case.signature).unwrap().try_into().unwrap();
        let value = SignedRecoveryNotice::new(notice, signature);
        let raw = hex::decode(case.ssz).unwrap();
        assert_eq!(value.as_ssz_bytes(), raw, "{}", case.name);
        assert_eq!(
            SignedRecoveryNotice::from_ssz_bytes(&raw).unwrap(),
            value,
            "{}",
            case.name
        );
        assert_eq!(
            hex::encode(value.tree_hash_root()),
            case.root,
            "{}",
            case.name
        );
    }
    for (name, input) in vectors.invalid {
        input.check::<SignedRecoveryNotice>(&name);
    }
    let len = MAX_RECOVERY_SIGNATURE_BYTES + 1;
    let oversized = vec![0; len]
        .try_into()
        .map(|signature| SignedRecoveryNotice::new(RecoveryNotice::default(), signature));
    assert_eq!(
        oversized.unwrap_err(),
        ssz_types::Error::OutOfBounds {
            i: len,
            len: MAX_RECOVERY_SIGNATURE_BYTES
        }
    );
}
