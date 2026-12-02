use alloy_primitives::hex;
use metis_da_blob::{BLOB_BYTES, SEGMENT_CONTEXT_BYTES, pair, segment_public_values};

#[test]
fn published_segment_and_pair_match_go_openings() -> anyhow::Result<()> {
    let blob = include_bytes!("../../../spec/testvectors/da/segment/blob.bin");
    let expected = include_bytes!("../../../spec/testvectors/da/segment/public.bin");
    assert_eq!(
        segment_public_values(&expected[..SEGMENT_CONTEXT_BYTES], blob)?,
        expected
    );

    let bytes = include_bytes!("../../../spec/testvectors/da/pair/blob.bin");
    let expected = include_bytes!("../../../spec/testvectors/da/pair/public.bin");
    let (chunks, _) = bytes.as_chunks::<BLOB_BYTES>();
    assert_eq!(
        pair::public_values(&expected[..pair::CONTEXT_BYTES], chunks.try_into()?)?,
        expected
    );
    Ok(())
}

#[test]
fn zstd_and_plain_record_share_replay_commitment() -> anyhow::Result<()> {
    use alloy_primitives::B256;
    use metis_da_blob::manifest::{BatchManifest, ReplayAccumulator};
    use metis_protocol::{BlockIDDomain, Hash};
    let v: serde_json::Value = serde_json::from_str(include_str!(
        "../../../spec/testvectors/da/segment/manifest.json"
    ))?;
    let m: BatchManifest = serde_json::from_value(v["Manifest"].clone())?;
    let hash = |name: &str| -> B256 { v[name].as_str().unwrap().parse().unwrap() };
    let domain = BlockIDDomain(Hash(hash("BlockDomain").0));
    let raw = include_bytes!("../../../spec/testvectors/normal.ssz");
    let mut reader = ReplayAccumulator::new(&m, domain)?;
    reader.push(raw)?;
    assert_eq!(reader.finish()?, m.replayCommitment);
    let blob = include_bytes!("../../../spec/testvectors/da/segment/blob.bin");
    let actual = m.bind_replay(
        hash("Batch"),
        hash("Settlement"),
        domain,
        std::slice::from_ref(blob),
        metis_da_blob::CAPACITY,
    )?;
    assert_eq!(actual, [(hash("Point"), hash("Claim"))]);
    Ok(())
}

#[test]
fn maximum_signed_record_matches_nine_geth_openings() -> anyhow::Result<()> {
    use alloy_primitives::B256;
    use metis_da_blob::{CAPACITY, manifest::BatchManifest};
    use metis_protocol::{BlockIDDomain, Hash};
    use serde_json::Value;
    let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../spec/testvectors");
    let archive = std::process::Command::new("gzip")
        .arg("-dc")
        .arg(dir.join("requests/TestMaximumEvidenceRecord.json.gz"))
        .output()?;
    anyhow::ensure!(archive.status.success(), "could not read signed history");
    let history: Value = serde_json::from_slice(&archive.stdout)?;
    let vector: Value =
        serde_json::from_slice(&std::fs::read(dir.join("da/maximum-record-openings.json"))?)?;
    let hash = |v: &Value| -> B256 { v.as_str().unwrap().parse().unwrap() };
    let manifest: BatchManifest = serde_json::from_value(vector["Manifest"].clone())?;
    let mut stream = Vec::new();
    let mut raw_bytes = 0;
    let mut merged_body = Vec::new();
    for step in history["Steps"].as_array().unwrap() {
        let record = hex::decode(step["Record"].as_str().unwrap().strip_prefix("0x").unwrap())?;
        let length = (record.len() + 4) as u64;
        stream.extend_from_slice(&0u16.to_le_bytes());
        stream.extend_from_slice(&1u32.to_le_bytes());
        stream.extend_from_slice(&length.to_le_bytes());
        stream.extend_from_slice(&length.to_le_bytes());
        stream.extend_from_slice(&(record.len() as u32).to_le_bytes());
        stream.extend_from_slice(&record);
        merged_body.extend_from_slice(&stream[stream.len() - length as usize..]);
        raw_bytes += length as usize;
    }
    let pack = |stream: &[u8]| -> Vec<[u8; BLOB_BYTES]> {
        stream
            .chunks(CAPACITY)
            .map(|chunk| {
                let mut blob = [0; BLOB_BYTES];
                for (field, data) in blob
                    .as_chunks_mut::<32>()
                    .0
                    .iter_mut()
                    .zip(chunk.chunks(31))
                {
                    field[1..1 + data.len()].copy_from_slice(data);
                }
                blob
            })
            .collect()
    };
    let blobs = pack(&stream);
    let id = hash(&vector["Batch"]);
    let settlement = hash(&vector["Settlement"]);
    let domain = BlockIDDomain(Hash(hash(&vector["BlockDomain"]).0));
    let expected: Vec<_> = vector["Openings"]
        .as_array()
        .unwrap()
        .iter()
        .map(|v| (hash(&v[1]), hash(&v[2])))
        .collect();
    assert_eq!(
        manifest.bind_replay(id, settlement, domain, &blobs, raw_bytes)?,
        expected
    );
    assert!(
        manifest
            .bind_replay(id, settlement, domain, &blobs, raw_bytes - 1)
            .is_err()
    );
    let alternate: BatchManifest = serde_json::from_value(vector["ReframedManifest"].clone())?;
    let mut joined = Vec::new();
    joined.extend_from_slice(&0u16.to_le_bytes());
    joined.extend_from_slice(&3u32.to_le_bytes());
    joined.extend_from_slice(&(raw_bytes as u64).to_le_bytes());
    joined.extend_from_slice(&(raw_bytes as u64).to_le_bytes());
    joined.extend(merged_body);
    assert_ne!(alternate.id(), id);
    assert_eq!(alternate.replayCommitment, manifest.replayCommitment);
    alternate.bind_replay(
        alternate.id(),
        settlement,
        domain,
        &pack(&joined),
        raw_bytes,
    )?;
    let mut changed_bytes = stream.clone();
    changed_bytes[stream.len() / 2] ^= 1;
    let err = manifest
        .bind_replay(id, settlement, domain, &pack(&changed_bytes), raw_bytes)
        .unwrap_err();
    assert!(
        err.to_string()
            .contains("batch replay commitment or terminal identity"),
        "{err}"
    );
    for field in ["replay", "tail", "range", "profile", "parent", "position"] {
        let mut changed = manifest.clone();
        match field {
            "replay" => changed.replayCommitment = B256::ZERO,
            "tail" => changed.lastBlockId = B256::ZERO,
            "range" => changed.endHeight += 1,
            "profile" => changed.sourceProtocolProfileId = B256::ZERO,
            "parent" => changed.parentBlockId = B256::ZERO,
            _ => changed.blobVersionedHashes.swap(0, 1),
        }
        assert_ne!(changed.id(), id);
        assert!(
            changed
                .bind_replay(id, settlement, domain, &blobs, raw_bytes)
                .is_err()
        );
        let result = changed.bind_replay(changed.id(), settlement, domain, &blobs, raw_bytes);
        if field == "position" {
            assert_ne!(result?, expected);
        } else {
            assert!(result.is_err());
        }
    }
    Ok(())
}

#[test]
fn publication_position_vector() -> anyhow::Result<()> {
    use alloy_primitives::B256;
    use metis_da_blob::manifest::publication_id;
    #[derive(serde::Deserialize)]
    struct Vector {
        instance: B256,
        batch: B256,
        offset: u32,
        hashes: Vec<B256>,
        id: B256,
    }
    let v: Vector = serde_json::from_str(include_str!(
        "../../../spec/testvectors/da/publication.json"
    ))?;
    assert_eq!(
        publication_id(v.instance, v.batch, v.offset, &v.hashes),
        v.id
    );
    assert_ne!(publication_id(v.instance, v.batch, 0, &v.hashes), v.id);
    Ok(())
}

#[test]
fn accepted_fulu_range_matches_native_blob_and_solidity_record() -> anyhow::Result<()> {
    use alloy_primitives::B256;
    use alloy_sol_types::SolValue;
    use metis_da_blob::{
        manifest::BatchManifest,
        settlement::{OpeningPosition, SettlementPublicValues, opening_digest},
    };
    use metis_protocol::{BlockIDDomain, Hash};
    let vector: serde_json::Value = serde_json::from_str(include_str!(
        "../../../spec/testvectors/da/accepted-range.json"
    ))?;
    let bytes = |key: &str| hex::decode(vector[key].as_str().unwrap().trim_start_matches("0x"));
    let hash = |key: &str| vector[key].as_str().unwrap().parse::<B256>();
    let (manifest,) = <(BatchManifest,)>::abi_decode_params_validate(&bytes("manifest")?)?;
    let raw = bytes("publicValues")?;
    let values = SettlementPublicValues::abi_decode_validate(&raw)?;
    assert_eq!(values.abi_encode(), raw);
    assert_eq!(values.batch, manifest.id());
    assert_eq!(values.replay, manifest.replayCommitment);
    let mut blob = [0u8; BLOB_BYTES];
    for (src, word) in bytes("stream")?
        .chunks(31)
        .zip(blob.as_chunks_mut::<32>().0)
    {
        word[1..1 + src.len()].copy_from_slice(src);
    }
    let results = manifest.bind_replay(
        values.batch,
        values.instance,
        BlockIDDomain(Hash(hash("blockDomain")?.0)),
        &[blob],
        16 << 20,
    )?;
    let (z, y) = results[0];
    let digest = opening_digest(&[OpeningPosition {
        index: 0,
        versionedHash: manifest.blobVersionedHashes[0],
        z,
        y,
    }]);
    assert_eq!(digest, hash("openingDigest")?);
    assert_eq!(digest, values.openings);
    assert_eq!(values.accepted_id(), hash("acceptedID")?);
    Ok(())
}

#[test]
fn deferred_profiles_bind_five_signed_records() -> anyhow::Result<()> {
    use alloy_primitives::B256;
    use alloy_sol_types::SolValue;
    use metis_da_blob::manifest::{BatchManifest, ReplayAccumulator};
    use metis_protocol::{BlockIDDomain, Hash};
    use serde_json::Value;

    let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../spec/testvectors");
    let archive = std::process::Command::new("gzip")
        .arg("-dc")
        .arg(dir.join("requests/TestDeferredHubUpgrades.json.gz"))
        .output()?;
    anyhow::ensure!(
        archive.status.success(),
        "could not read signed upgrade history"
    );
    let history: Value = serde_json::from_slice(&archive.stdout)?;
    let fixture: Value =
        serde_json::from_slice(&std::fs::read(dir.join("da/deferred-profiles.json"))?)?;
    let profile: Value = serde_json::from_str(include_str!("../../../genesis/profile.json"))?;
    let domain = BlockIDDomain(Hash(
        profile["BlockIDDomain"]
            .as_str()
            .unwrap()
            .parse::<B256>()?
            .0,
    ));
    let mut parent: B256 = history["Genesis"]["GenesisBlockID"]
        .as_str()
        .unwrap()
        .parse()?;
    let ranges = fixture["Ranges"].as_array().unwrap();
    assert_eq!(ranges.len(), 3);
    for (range, (first, last)) in ranges.iter().zip([(1, 1), (2, 2), (3, 5)]) {
        let manifest =
            BatchManifest::abi_decode_validate(&hex::decode(range["Manifest"].as_str().unwrap())?)?;
        assert_eq!(
            (
                manifest.startHeight,
                manifest.endHeight,
                manifest.parentBlockId
            ),
            (first, last, parent)
        );
        let mut replay = ReplayAccumulator::new(&manifest, domain)?;
        for h in first..=last {
            let record = hex::decode(
                history["Steps"][(h - 1) as usize]["Record"]
                    .as_str()
                    .unwrap(),
            )?;
            replay.push(&record)?;
        }
        assert_eq!(replay.finish()?, manifest.replayCommitment);
        parent = manifest.lastBlockId;
    }
    Ok(())
}
