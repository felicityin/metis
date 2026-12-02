use alloy_primitives::hex;
use metis_protocol::payload::{ObjectDescriptor, payload_commitment};
use serde::Deserialize;

#[derive(Deserialize)]
struct Case {
    auction: String,
    candidate: String,
    sidecars: Vec<String>,
    commitment: String,
}

#[test]
fn payload_vectors() {
    let cases: Vec<Case> =
        serde_json::from_str(include_str!("../../../spec/testvectors/payload.json")).unwrap();
    for case in cases {
        let auction = metis_protocol::Hash(hex::decode(case.auction).unwrap().try_into().unwrap());
        let candidate = ObjectDescriptor::new(1, 1, &hex::decode(case.candidate).unwrap());
        let sidecars: Vec<_> = case
            .sidecars
            .iter()
            .map(|s| ObjectDescriptor::new(2, 1, &hex::decode(s).unwrap()))
            .collect();
        assert_eq!(
            hex::encode(payload_commitment(auction, candidate, &sidecars).0),
            case.commitment
        );
    }
}
