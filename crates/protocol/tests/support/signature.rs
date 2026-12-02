use k256::ecdsa::{RecoveryId, Signature, VerifyingKey};
use metis_protocol::keccak256;

pub fn recover_signer(tag: &[u8], object: [u8; 32], raw: &[u8]) -> k256::EncodedPoint {
    assert_eq!(raw.len(), 65);
    assert!(raw[64] <= 1);
    let mut domain = [0; 32];
    domain[..tag.len()].copy_from_slice(tag);
    let msg = keccak256(&[object, domain].concat());
    let sig = Signature::from_slice(&raw[..64]).unwrap();
    assert!(sig.normalize_s().is_none());
    let recovered =
        VerifyingKey::recover_from_prehash(&msg.0, &sig, RecoveryId::try_from(raw[64]).unwrap())
            .unwrap();
    recovered.to_encoded_point(true)
}

pub fn signature(tag: &[u8], object: [u8; 32], raw: &[u8], expected: &[u8]) {
    assert_eq!(recover_signer(tag, object, raw).as_bytes(), expected);
}
