pub fn tagged(tag: &[u8], parts: &[&[u8]]) -> [u8; 32] {
    let mut data = tag.to_vec();
    data.resize(32, 0);
    for part in parts {
        data.extend_from_slice(part)
    }
    metis_protocol::keccak256(&data).0
}
