use alloy_primitives::hex;
use metis_protocol::{
    BlockID, BlockIDDomain, BlockSigningDomain, Hash, HeaderRoot, SignDigest, derive_block_id,
    derive_sign_digest,
};
use serde::Deserialize;

#[derive(Deserialize)]
struct Vector {
    name: String,
    header_root: String,
    block_id_domain: String,
    block_signing_domain: String,
    block_id: String,
    sign_digest: String,
}

fn parse(s: &str) -> Hash {
    assert_eq!(s.len(), 64);
    Hash(std::array::from_fn(|i| {
        u8::from_str_radix(&s[2 * i..2 * i + 2], 16).unwrap()
    }))
}

#[test]
fn block_digests() {
    let vectors: Vec<Vector> =
        serde_json::from_str(include_str!("../../../spec/testvectors/block.json")).unwrap();
    for v in vectors {
        let root = HeaderRoot(parse(&v.header_root));
        assert_eq!(
            derive_block_id(root, BlockIDDomain(parse(&v.block_id_domain))),
            BlockID(parse(&v.block_id)),
            "{}",
            v.name
        );
        assert_eq!(
            derive_sign_digest(root, BlockSigningDomain(parse(&v.block_signing_domain))),
            SignDigest(parse(&v.sign_digest)),
            "{}",
            v.name
        );
    }
}

#[test]
fn keccak256_vectors() {
    #[derive(Deserialize)]
    struct HashVector {
        input_hex: String,
        digest: String,
    }
    let vectors: Vec<HashVector> =
        serde_json::from_str(include_str!("../../../spec/testvectors/keccak256.json")).unwrap();
    for v in vectors {
        let input = hex::decode(&v.input_hex).unwrap();
        assert_eq!(
            metis_protocol::keccak256(&input),
            parse(&v.digest),
            "{}",
            v.input_hex
        );
    }
}
