#[path = "../../test-support/archive.rs"]
mod archive;
use alloy_primitives::{B256, Bytes, U256};
use alloy_rlp::{Header, PayloadView, decode_exact, encode};
use anyhow::{Result, ensure};
use archive::Fixture;
use metis_execution_stf::{Public, normal, replay};
use metis_protocol::normal::{Input, ReplayRecord};
use ssz::Decode;
use std::{path::Path, process::Command};

mod recorded_abi {
    use metis_da_blob::settlement::StateAnchor;
    alloy_sol_types::sol! {
    /// The public values layout of the recorded acceptRange calls in the test
    /// archives, which also committed to the KZG opening digest. Settlement now
    /// leaves the blob check to the proof; AcceptedIDs do not depend on it.
    struct RecordedPublicValues {
        bytes32 network;
        bytes32 instance;
        bytes32 profile;
        bytes32 batch;
        bytes32 replay;
        bytes32 openings;
        bytes32 historyCheckpointID;
        StateAnchor parent;
        StateAnchor post;
    }
    struct OpeningPosition {
        uint32 index;
        bytes32 versionedHash;
        bytes32 z;
        bytes32 y;
    }
    }
}
use recorded_abi::{OpeningPosition, RecordedPublicValues};

/// Decode recorded public values: the current fields and the recorded opening digest.
fn recorded(bytes: &[u8]) -> Result<(metis_da_blob::settlement::SettlementPublicValues, B256)> {
    use alloy_sol_types::SolType;
    let v = <RecordedPublicValues as SolType>::abi_decode_validate(bytes)?;
    Ok((
        metis_da_blob::settlement::SettlementPublicValues {
            network: v.network,
            instance: v.instance,
            profile: v.profile,
            batch: v.batch,
            replay: v.replay,
            historyCheckpointID: v.historyCheckpointID,
            parent: v.parent,
            post: v.post,
        },
        v.openings,
    ))
}

fn rlp_list(mut raw: &[u8]) -> Result<Vec<&[u8]>> {
    let PayloadView::List(items) = Header::decode_raw(&mut raw)? else {
        anyhow::bail!("expected RLP list");
    };
    ensure!(raw.is_empty(), "trailing RLP data");
    Ok(items)
}

fn encode_raw_list(items: &[&[u8]]) -> Vec<u8> {
    let mut encoded = Vec::new();
    Header {
        list: true,
        payload_length: items.iter().map(|item| item.len()).sum(),
    }
    .encode(&mut encoded);
    for item in items {
        encoded.extend_from_slice(item);
    }
    encoded
}

#[test]
fn signed_normals() -> Result<()> {
    for (sample, height, public) in [
        ("wallet-interval", 9, "normal-public.json"),
        ("full-block-interval", 4, "public.json"),
        ("state-block-interval", 4, "public.json"),
    ] {
        check(sample, height, public)?;
    }
    Ok(())
}
fn check(sample: &str, height: u64, public: &str) -> Result<()> {
    let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../spec/testvectors")
        .join(sample);
    let history = Fixture::open(dir.join("history.tar.gz"), None)?;
    let read = |name: &str| history.read(name);
    let r = ReplayRecord::from_ssz_bytes(&read(&format!("{height}.ssz"))?).unwrap();
    let parent = ReplayRecord::from_ssz_bytes(&read(&format!("{}.ssz", height - 1))?).unwrap();
    let input = Input::from_ssz_bytes(&r.original_input).unwrap();
    let txs: Vec<_> = input
        .transactions
        .iter()
        .map(|raw| Bytes::copy_from_slice(raw))
        .collect();
    let (header, withdrawals, requests) = if sample == "wallet-interval" {
        (
            Bytes::from(read(&format!("{height}.header.rlp"))?),
            vec![],
            vec![],
        )
    } else {
        let export: serde_json::Value =
            serde_json::from_slice(&std::fs::read(dir.join("normal.json"))?)?;
        (
            serde_json::from_value(export["Header"].clone())?,
            serde_json::from_value::<Vec<alloy_eips::eip4895::Withdrawal>>(
                export["Withdrawals"].clone(),
            )?,
            serde_json::from_value::<Vec<Bytes>>(export["Requests"].clone())?,
        )
    };
    let witness = read(&format!("{height}.witness.rlp"))?;
    let native = metis_protocol::native::NativeParent::open(
        metis_protocol::NetworkInstanceID(metis_protocol::Hash(r.header.instance)),
        metis_protocol::Hash(parent.header.consensus_root),
        &witness,
    )?;
    let price_penalty = native.penalty_gwei();
    let profile: serde_json::Value =
        serde_json::from_str(include_str!("../../../genesis/profile.json"))?;
    let hub: alloy_primitives::Address =
        serde_json::from_value(profile["SystemAddresses"]["L2RequestHub"].clone())?;
    let mut items = Vec::new();
    for prefix in &requests {
        ensure!(
            prefix.first() == Some(&metis_protocol::hub::REQUEST_TYPE),
            "unknown request"
        );
        items.extend(metis_protocol::hub::decode_prefix(&prefix[1..], 0)?);
    }
    let effects = native.apply(&r, &items, hub.0.0, None, None)?;
    assert_eq!(effects.root.0, r.header.consensus_root);
    assert_eq!(effects.withdrawals, withdrawals);
    let context = || normal::Context {
        outbox_domain: None,
        parent_hash: parent.header.execution_hash.into(),
        execution_hash: r.header.execution_hash.into(),
        chain_id: 761001,
        execution_genesis: 0,
        da_price: r.body.da_gas_price,
        penalty_gwei: price_penalty,
        upgrades: [0, 0],
        release_code: &[],
        projection: None,
        origin_storage_root: None,
        withdrawals: &withdrawals,
        deposit_outcomes: &effects.deposit_outcomes,
    };
    let joint = || replay::ReplayContext {
        outbox_domain: None,
        instance: r.header.instance.into(),
        chain_id: 761001,
        execution_genesis: 0,
        upgrades: [0, 0],
        release_code: &[],
        publication_plan: r.open.publication_plan.into(),
        updated_source: None,
        projection: None,
        origin_storage_root: None,
        da_price: r.body.da_gas_price,
    };
    let record = read(&format!("{height}.ssz"))?;
    let verify =
        |raw: &[u8]| replay::verify(&parent.head(), joint(), raw, &witness, &header, &requests);
    if sample == "wallet-interval" {
        use ssz::Encode;
        let mut stale = joint();
        stale.origin_storage_root = Some(B256::ZERO);
        assert_eq!(
            replay::verify(&parent.head(), stale, &record, &witness, &header, &requests)
                .unwrap_err()
                .to_string(),
            "L1Origin differs from authenticated parent mirror"
        );
        let mut wrong = ReplayRecord::from_ssz_bytes(&record).unwrap();
        wrong.open.open_time = u64::MAX - 7;
        wrong.open.bid_deadline = wrong.open.open_time + 2;
        wrong.open.selection_deadline = wrong.open.bid_deadline + 1;
        assert_eq!(
            verify(&wrong.as_ssz_bytes()).unwrap_err().to_string(),
            "invalid frozen Open context"
        );
        let mut wrong = ReplayRecord::from_ssz_bytes(&record).unwrap();
        wrong.signature[64] ^= 1;
        assert_eq!(
            verify(&wrong.as_ssz_bytes()).unwrap_err().to_string(),
            "wrong signer"
        );
    }
    let (_, result) = verify(&record)?;
    let result = result.expect("NORMAL result");
    let expected: Public = serde_json::from_slice(&std::fs::read(dir.join(public))?)?;
    assert_eq!(
        result.results,
        expected
            .results
            .into_iter()
            .map(|tx| tx.receipt)
            .collect::<Vec<_>>()
    );
    assert_eq!(result.environment, expected.environment.block);
    assert_eq!(
        (result.execution_gas, result.state_gas),
        (expected.execution_gas, expected.state_gas)
    );
    assert_eq!(result.post_root, B256::from(r.header.execution_root));
    assert_eq!(
        normal::execute(context(), &header, &txs[..1], &witness)
            .unwrap_err()
            .to_string(),
        "transaction root mismatch"
    );
    assert_eq!(
        normal::execute(
            context(),
            &header,
            &txs,
            &read(&format!("{}.witness.rlp", height - 1))?
        )
        .unwrap_err()
        .to_string(),
        "Witness parent mismatch"
    );
    Ok(())
}

#[test]
fn request_histories() -> Result<()> {
    use anyhow::Context;
    let dir = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../spec/testvectors/requests");
    for entry in std::fs::read_dir(dir)? {
        let path = entry?.path();
        if path.extension().is_none_or(|ext| ext != "gz") {
            continue;
        }
        let output = Command::new("gzip").arg("-dc").arg(&path).output()?;
        ensure!(output.status.success(), "cannot read {}", path.display());
        let history: serde_json::Value = serde_json::from_slice(&output.stdout)?;
        let upgrades: [u64; 2] = serde_json::from_value(history["HubUpgrades"].clone())?;
        let authority: serde_json::Value =
            serde_json::from_str(include_str!("../../../spec/genesis/authority.json"))?;
        let evidence: serde_json::Value =
            serde_json::from_str(include_str!("../../../spec/genesis/evidence.json"))?;
        let manifest: serde_json::Value =
            serde_json::from_str(include_str!("../../../spec/genesis/manifest.json"))?;
        let mut identity: replay::GenesisIdentity = serde_json::from_value(manifest)?;
        identity.upgrades = upgrades;
        let start = metis_protocol::l1::authenticate(&authority, &evidence)?;
        let mut head = genesis_head(&history["Genesis"], start.time)?;
        let execution_genesis = history["ExecutionGenesis"].as_u64().unwrap_or(0);
        head.e = execution_genesis;
        let mut range = replay::RangeReplay::from_genesis(
            head,
            identity,
            None,
            authority,
            metis_protocol::l1::Finality::LightClient,
            &evidence,
        )?;
        for step in history["Steps"].as_array().context("missing steps")? {
            let raw =
                |key: &str| -> Result<Bytes> { Ok(serde_json::from_value(step[key].clone())?) };
            let record = raw("Record")?;
            let r = ReplayRecord::from_ssz_bytes(&record).unwrap();
            let witness = raw("Witness")?;
            let code = step
                .get("ReleaseCode")
                .map(|v| serde_json::from_value::<Vec<Bytes>>(v.clone()))
                .transpose()?
                .unwrap_or_default();
            let (header, requests) = if r.header.kind == 1 {
                (
                    raw("Header")?,
                    serde_json::from_value::<Option<Vec<Bytes>>>(step["Requests"].clone())?
                        .unwrap_or_default(),
                )
            } else {
                (Bytes::new(), vec![])
            };
            if path.file_name().unwrap() == "TestBlockHashWitness.json.gz" && r.header.height == 4 {
                let mut sections = rlp_list(&witness)?;
                let mut el = rlp_list(sections[3])?;
                let headers = rlp_list(el[0])?;
                let missing_keys = encode_raw_list(&el[..3]);
                sections[3] = &missing_keys;
                assert_eq!(
                    range
                        .advance(
                            &record,
                            &encode_raw_list(&sections),
                            &header,
                            &requests,
                            &code,
                            None
                        )
                        .unwrap_err()
                        .to_string(),
                    "invalid geth execution witness"
                );
                let parent_only = encode_raw_list(&[headers.last().context("missing parent")?]);
                el[0] = &parent_only;
                let incomplete = encode_raw_list(&el);
                sections[3] = &incomplete;
                let error = range
                    .advance(
                        &record,
                        &encode_raw_list(&sections),
                        &header,
                        &requests,
                        &code,
                        None,
                    )
                    .unwrap_err();
                ensure!(
                    format!("{error:#}").contains("missing BLOCKHASH ancestor"),
                    "unexpected missing ancestry failure: {error:#}"
                );
            }
            if let Some(required) = step.get("RequiredNode") {
                let required: B256 = serde_json::from_value(required.clone())?;
                let mut sections = rlp_list(&witness)?;
                let mut el = rlp_list(sections[3])?;
                let nodes: Vec<Bytes> = decode_exact(el[2])?;
                let kept: Vec<_> = nodes
                    .iter()
                    .filter(|node| alloy_primitives::keccak256(node) != required)
                    .collect();
                assert_eq!(kept.len() + 1, nodes.len());
                let kept = encode(kept);
                el[2] = &kept;
                let incomplete = encode_raw_list(&el);
                sections[3] = &incomplete;
                let error = range
                    .advance(
                        &record,
                        &encode_raw_list(&sections),
                        &header,
                        &requests,
                        &code,
                        None,
                    )
                    .unwrap_err();
                assert!(
                    matches!(
                        error.downcast_ref::<eth_trie::TrieError>(),
                        Some(eth_trie::TrieError::MissingTrieNode { node_hash, .. }) if *node_hash == required
                    ),
                    "expected missing trie node {required}: {error:#}"
                );
            }
            if let Some(interval) = step.get("Interval") {
                use metis_execution_stf::{Interval, IntervalAnchor, execute};
                let interval: Interval = serde_json::from_value(interval.clone())?;
                let anchor = || IntervalAnchor {
                    pre_root: interval.public.environment.pre_root,
                    genesis_number: execution_genesis,
                    parent_hash: r.open.parent.execution_hash.into(),
                    execution_profile: r.header.execution_profile.into(),
                };
                let environment = &interval.public.environment;
                assert_eq!(
                    execute(anchor(), environment.clone(), interval.witness.clone())?,
                    interval.public
                );
                if interval.witness.headers.len() > 1 {
                    let mut incomplete = interval.witness.clone();
                    incomplete.headers.truncate(1);
                    let error = execute(anchor(), environment.clone(), incomplete).unwrap_err();
                    ensure!(
                        format!("{error:#}").contains("missing BLOCKHASH ancestor"),
                        "expected missing ancestor: {error:#}"
                    );
                }
                let mut wrong = anchor();
                wrong.parent_hash = B256::ZERO;
                assert_eq!(
                    execute(wrong, environment.clone(), interval.witness)
                        .unwrap_err()
                        .to_string(),
                    "execution parent mismatch"
                );
            }
            range
                .advance(&record, &witness, &header, &requests, &code, None)
                .with_context(|| format!("{} H{}", path.display(), r.header.height))?;
        }
    }
    Ok(())
}

/// Check the exact signed history used by the two real L1 acceptRange calls.
#[test]
#[ignore = "requires the maximum recovery settlement archive"]
fn maximum_recovery_settlement() -> Result<()> {
    use alloy_sol_types::SolValue;
    let dir = std::path::PathBuf::from(std::env::var("METIS_RECOVERY_SETTLEMENT")?);
    let json = |path: &str| -> Result<serde_json::Value> {
        Ok(serde_json::from_slice(&std::fs::read(dir.join(path))?)?)
    };
    let history = json("maximum.json")?;
    let authority = json("source/authority.json")?;
    let evidence = json("source/evidence.json")?;
    let initial = metis_protocol::l1::authenticate(&authority, &evidence)?;
    let manifest = json("source/manifest.json")?;
    let mut range = replay::RangeReplay::from_genesis(
        genesis_head(&history["Genesis"], initial.time)?,
        serde_json::from_value(manifest)?,
        None,
        authority,
        metis_protocol::l1::Finality::LightClient,
        &evidence,
    )?;
    for name in ["parent", "maximum"] {
        let accepted = json(&format!("{name}.accepted.json"))?;
        let bytes: Bytes = serde_json::from_value(accepted["publicValues"].clone())?;
        let (public, _) = recorded(&bytes)?;
        assert_eq!(
            range_anchor(&range).abi_encode(),
            public.parent.abi_encode()
        );
        for h in range.head().h + 1..=public.post.consensusHeight {
            let step = &history["Steps"][usize::try_from(h - 1)?];
            let record: Bytes = serde_json::from_value(step["Record"].clone())?;
            let signed =
                ReplayRecord::from_ssz_bytes(&record).map_err(|e| anyhow::anyhow!("{e:?}"))?;
            let witness: Bytes = serde_json::from_value(step["Witness"].clone())?;
            let (header, requests): (Bytes, Vec<Bytes>) = if signed.header.kind == 1 {
                (
                    serde_json::from_value(step["Header"].clone())?,
                    serde_json::from_value::<Option<Vec<Bytes>>>(step["Requests"].clone())?
                        .unwrap_or_default(),
                )
            } else {
                (Bytes::new(), vec![])
            };
            if name == "maximum" {
                assert_eq!((h, signed.header.kind, record.len()), (6, 3, 1_053_625));
            }
            range.advance(&record, &witness, &header, &requests, &[], None)?;
        }
        assert_eq!(range_anchor(&range).abi_encode(), public.post.abi_encode());
    }
    Ok(())
}

/// Exercise the same external replay interface on every opening in the live Batch.
#[test]
fn capacity_batch() -> Result<()> {
    use alloy_sol_types::SolValue;
    use metis_da_blob::manifest::{BatchManifest, ReplayAccumulator};
    use metis_protocol::{BlockIDDomain, Hash};
    let work = std::env::var_os("METIS_CAPACITY_RUN").map(std::path::PathBuf::from);
    let archive = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../spec/testvectors/settlement-capacity/history.tar.gz");
    let history = Fixture::open(archive, work)?;
    let read = |path: &str| history.read(path);
    let json =
        |path: &str| -> Result<serde_json::Value> { Ok(serde_json::from_slice(&read(path)?)?) };
    let data = json("gloas.inputs.json")?;
    let m: BatchManifest = serde_json::from_value(data["Prepared"]["Manifest"].clone())?;
    let accepted = json("gloas.accepted.json")?;
    let bytes: Bytes = serde_json::from_value(accepted["publicValues"].clone())?;
    let (public, openings_digest) = recorded(&bytes)?;
    let manifest = json("source/manifest.json")?;
    let profile: serde_json::Value =
        serde_json::from_str(include_str!("../../../genesis/profile.json"))?;
    let domain: B256 = serde_json::from_value(profile["BlockIDDomain"].clone())?;
    let mut accum = ReplayAccumulator::new(&m, BlockIDDomain(Hash(domain.0)))?;
    let mut range = replay::RangeReplay::from_genesis(
        common_head(&data["Parent"])?,
        serde_json::from_value(manifest)?,
        None,
        json("source/authority.json")?,
        metis_protocol::l1::Finality::LightClient,
        &json("source/evidence.json")?,
    )?;
    assert_eq!(
        range_anchor(&range).abi_encode(),
        public.parent.abi_encode()
    );
    for h in m.startHeight..=m.endHeight {
        let raw = read(&format!("history/{h}.ssz"))?;
        accum.push(&raw)?;
        range.advance(
            &raw,
            &read(&format!("history/{h}.witness.rlp"))?,
            &read(&format!("history/{h}.header.rlp"))?,
            &[],
            &[],
            None,
        )?;
    }
    assert_eq!(range.head(), &common_head(&data["Post"])?);
    assert_eq!(range_anchor(&range).abi_encode(), public.post.abi_encode());
    assert_eq!(
        (public.batch, public.replay, public.network, public.profile),
        (
            m.id(),
            accum.finish()?,
            m.networkInstanceId,
            m.settlementProfileId
        )
    );
    let openings = data["Openings"].as_array().unwrap();
    assert_eq!(openings.len(), m.blobVersionedHashes.len());
    let positions = openings
        .iter()
        .zip(&m.blobVersionedHashes)
        .enumerate()
        .map(|(i, (o, hash))| -> Result<_> {
            Ok(OpeningPosition {
                index: i.try_into()?,
                versionedHash: *hash,
                z: serde_json::from_value(o["Z"].clone())?,
                y: serde_json::from_value(o["Y"].clone())?,
            })
        })
        .collect::<Result<Vec<_>>>()?;
    let carriers = read("gloas.blobs")?;
    let (blobs, tail) = carriers.as_chunks::<{ metis_da_blob::BLOB_BYTES }>();
    ensure!(tail.is_empty(), "incomplete blob");
    let recovered = m.bind_replay(
        public.batch,
        public.instance,
        BlockIDDomain(Hash(domain.0)),
        blobs,
        usize::try_from(m.encodedLength)?,
    )?;
    assert_eq!(
        recovered,
        positions.iter().map(|p| (p.z, p.y)).collect::<Vec<_>>()
    );
    assert_eq!(
        alloy_primitives::keccak256(
            (alloy_primitives::keccak256(b"METIS_OPENINGS_V1"), positions).abi_encode_params()
        ),
        openings_digest
    );
    assert_eq!(
        public.historyCheckpointID,
        serde_json::from_value::<B256>(accepted["checkpoint"].clone())?
    );
    assert_eq!(
        public.accepted_id(),
        serde_json::from_value::<B256>(accepted["acceptedID"].clone())?
    );
    Ok(())
}

fn common_head(v: &serde_json::Value) -> Result<metis_protocol::normal::Head> {
    let hash =
        |key: &str| -> Result<[u8; 32]> { Ok(serde_json::from_value::<B256>(v[key].clone())?.0) };
    Ok(metis_protocol::normal::Head {
        h: v["H"].as_u64().unwrap(),
        e: v["E"].as_u64().unwrap(),
        time: v["Time"].as_u64().unwrap(),
        block_id: hash("BlockID")?,
        consensus_root: hash("ConsensusRoot")?,
        execution_hash: hash("ExecutionHash")?,
        execution_root: hash("ExecutionRoot")?,
    })
}

#[test]
fn source_normals() -> Result<()> {
    for sample in ["source-history.tar.gz", "gloas-history.tar.gz"] {
        let archive = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../spec/testvectors")
            .join(sample);
        let history = Fixture::open(archive, None)?;
        let read = |entry: &str| history.read(entry);
        let json = |entry: &str| -> Result<serde_json::Value> {
            Ok(serde_json::from_slice(&read(entry)?)?)
        };
        let manifest = json("manifest.json")?;
        let authority = json("authority.json")?;
        let evidence = json("evidence.json")?;
        let initial = metis_protocol::l1::authenticate(&authority, &evidence)?;
        let commitments = json("commitments.json")?;
        let mut wrong = genesis_head(&commitments, initial.time)?;
        wrong.block_id[0] ^= 1;
        let rejected = replay::RangeReplay::from_genesis(
            wrong,
            serde_json::from_value(manifest.clone())?,
            None,
            authority.clone(),
            metis_protocol::l1::Finality::LightClient,
            &evidence,
        );
        assert_eq!(
            rejected
                .err()
                .expect("wrong Genesis ID accepted")
                .to_string(),
            "invalid Genesis BlockID"
        );
        let mut range = replay::RangeReplay::from_genesis(
            genesis_head(&commitments, initial.time)?,
            serde_json::from_value(manifest)?,
            None,
            authority,
            metis_protocol::l1::Finality::LightClient,
            &evidence,
        )?;
        for h in 1..=5 {
            let raw = read(&format!("{h}.ssz"))?;
            let r = ReplayRecord::from_ssz_bytes(&raw).unwrap();
            let witness = read(&format!("{h}.witness.rlp"))?;
            let header = match (r.header.kind, r.body.predicate) {
                (1, _) => read(&format!("{h}.header.rlp"))?,
                (3, 2) => read(&format!("{h}.candidate-header.rlp"))?,
                _ => vec![],
            };
            let history = if h <= 2 {
                Some(json(&format!("{h}.history.json"))?)
            } else {
                None
            };
            range.advance(&raw, &witness, &header, &[], &[], history.as_ref())?;
        }
        assert_eq!(range.head(), &common_head(&json("head.json")?)?);
    }
    Ok(())
}

#[test]
#[ignore = "requires the two live devnet exports"]
fn isolated_networks() -> Result<()> {
    let work = std::path::PathBuf::from(std::env::var("METIS_ISOLATION_RUN")?);
    for (local, foreign) in [("a", "b"), ("b", "a")] {
        let path = work.join(local).join("export");
        let read = |name: &str| std::fs::read(path.join(name));
        let json =
            |name: &str| -> Result<serde_json::Value> { Ok(serde_json::from_slice(&read(name)?)?) };
        let authority = json("authority.json")?;
        let evidence = json("evidence.json")?;
        let initial = metis_protocol::l1::authenticate(&authority, &evidence)?;
        let mut range = replay::RangeReplay::from_genesis(
            genesis_head(&json("commitments.json")?, initial.time)?,
            serde_json::from_value(json("manifest.json")?)?,
            None,
            authority,
            metis_protocol::l1::Finality::LightClient,
            &evidence,
        )?;
        let other = work.join(foreign).join("export");
        let err = range
            .advance(
                &std::fs::read(other.join("1.ssz"))?,
                &std::fs::read(other.join("1.witness.rlp"))?,
                &[],
                &[],
                &[],
                None,
            )
            .expect_err("accepted another network's signed history");
        assert_eq!(err.to_string(), "Witness common head mismatch");
        let expected = common_head(&json("head.json")?)?;
        for h in 1..=expected.h {
            let raw = read(&format!("{h}.ssz"))?;
            let signed =
                ReplayRecord::from_ssz_bytes(&raw).map_err(|e| anyhow::anyhow!("{e:?}"))?;
            assert_eq!(signed.header.kind, 1);
            range.advance(
                &raw,
                &read(&format!("{h}.witness.rlp"))?,
                &read(&format!("{h}.header.rlp"))?,
                &[],
                &[],
                None,
            )?;
        }
        assert_eq!(range.head(), &expected);
    }
    Ok(())
}

fn genesis_head(v: &serde_json::Value, time: u64) -> Result<metis_protocol::normal::Head> {
    common_head(
        &serde_json::json!({"H":0,"E":0,"Time":time,"BlockID":v["GenesisBlockID"],"ConsensusRoot":v["ConsensusStateRoot"],
        "ExecutionHash":v["ExecutionBlockHash"],"ExecutionRoot":v["ExecutionStateRoot"]}),
    )
}

fn range_anchor(range: &replay::RangeReplay) -> metis_da_blob::settlement::StateAnchor {
    use metis_da_blob::settlement::{OutboxCheckpoint, StateAnchor};
    let h = range.head();
    let outbox = range.outbox();
    StateAnchor {
        consensusHeight: h.h,
        consensusBlockID: h.block_id.into(),
        consensusStateRoot: h.consensus_root.into(),
        executionHeight: h.e,
        executionBlockHash: h.execution_hash.into(),
        executionStateRoot: h.execution_root.into(),
        outbox: OutboxCheckpoint {
            present: outbox.is_some(),
            identity: outbox.map_or(B256::ZERO, |c| c.identity),
            root: outbox.map_or(B256::ZERO, |c| c.root),
            count: outbox.map_or(0, |c| c.count),
        },
    }
}

#[test]
#[ignore = "requires the controlled bridge archive with finalized settlement ranges"]
fn bridge_ranges() -> Result<()> {
    use alloy_primitives::{U256, keccak256};
    use alloy_sol_types::SolValue;
    use metis_protocol::bridge::SourceDomain;
    let dir = std::path::PathBuf::from(std::env::var("METIS_BRIDGE_RUN")?);
    let json = |p: &str| -> Result<serde_json::Value> {
        Ok(serde_json::from_slice(&std::fs::read(dir.join(p))?)?)
    };
    let auth = json("source/authority.json")?;
    let proof = json("source/evidence.json")?;
    let initial = metis_protocol::l1::authenticate(&auth, &proof)?;
    let m = json("source/manifest.json")?;
    let instance = serde_json::from_value(m["Instance"].clone())?;
    let chain = m["ChainID"].as_u64().unwrap();
    let b = &m["GenericBridge"];
    let source = SourceDomain {
        sourceChainId: U256::from(chain),
        sourceNetworkInstanceId: instance,
        targetChainId: U256::from(b["L1ChainID"].as_u64().unwrap()),
        targetNetworkInstanceId: serde_json::from_value(auth["genesis"].clone())?,
        outboxInstanceId: serde_json::from_value(b["L2OutboxInstance"].clone())?,
        messageVersion: 1,
        commitmentVersion: 1,
        direction: 1,
    };
    let domain =
        keccak256((keccak256(b"METIS_SOURCE_DOMAIN_V1"), source.clone()).abi_encode_params());
    let activation = b["L2Transition"]["ActivationBlock"].as_u64().unwrap_or(0);
    let successor = if activation == 0 {
        None
    } else {
        let mut next = source;
        next.outboxInstanceId =
            serde_json::from_value(b["L2Transition"]["SuccessorInstance"].clone())?;
        Some((
            activation,
            keccak256((keccak256(b"METIS_SOURCE_DOMAIN_V1"), next).abi_encode_params()),
        ))
    };
    let schedule = replay::OutboxSchedule {
        initial: domain,
        successor,
    };
    let mut range = replay::RangeReplay::from_genesis(
        genesis_head(&json("source/commitments.json")?, initial.time)?,
        serde_json::from_value(m)?,
        Some(schedule),
        auth,
        metis_protocol::l1::Finality::LightClient,
        &proof,
    )?;
    let mut generic = vec![("fulu", None), ("enabled", Some(1)), ("gloas", Some(1))];
    if dir.join("static-history.accepted.json").is_file() {
        generic.push(("static-history", Some(2)));
    }
    let asset = [
        ("asset-bootstrap", None),
        ("asset-enabled", Some(0)),
        ("asset-minted", Some(0)),
        ("asset-return", Some(1)),
    ];
    let native = [
        ("asset-bootstrap", None),
        ("asset-enabled", Some(0)),
        ("asset-minted", Some(0)),
        ("asset-return", Some(2)),
        ("asset-refunded", Some(2)),
    ];
    let batches = if dir.join("asset-refunded.accepted.json").is_file() {
        native.as_slice()
    } else if dir.join("asset-result.json").is_file() {
        asset.as_slice()
    } else {
        generic.as_slice()
    };
    for &(name, count) in batches {
        let accepted = json(&format!("{name}.accepted.json"))?;
        let pv: Bytes = serde_json::from_value(accepted["publicValues"].clone())?;
        let (public, _) = recorded(&pv)?;
        assert_eq!(
            range_anchor(&range).abi_encode(),
            public.parent.abi_encode()
        );
        for h in range.head().h + 1..=public.post.consensusHeight {
            let base = dir.join(format!("history/{h}"));
            let read = |ext: &str| std::fs::read(base.with_extension(ext));
            let history = if base.with_extension("history.json").is_file() {
                Some(serde_json::from_slice(&read("history.json")?)?)
            } else {
                None
            };
            let req: Vec<Bytes> = serde_json::from_slice(&read("requests.json")?)?;
            let raw = read("ssz")?;
            let signed = ReplayRecord::from_ssz_bytes(&raw).unwrap();
            let parent = range.outbox();
            let header = if signed.header.kind == 1 {
                read("header.rlp")?
            } else {
                ensure!(signed.header.kind == 2, "expected NO_REVEAL");
                Vec::new()
            };
            range.advance(
                &raw,
                &read("witness.rlp")?,
                &header,
                &req,
                &[],
                history.as_ref(),
            )?;
            if signed.header.kind == 2 {
                assert_eq!(range.outbox(), parent);
            }
        }
        assert_eq!(
            range.head(),
            &common_head(&json(&format!("{name}.inputs.json"))?["Post"])?
        );
        assert_eq!(range_anchor(&range).abi_encode(), public.post.abi_encode());
        assert_eq!(
            range.outbox().map(|c| (c.identity, c.count)),
            count.map(|n| (schedule.at(range.head().e), n))
        );
        assert_eq!(
            public.accepted_id(),
            serde_json::from_value::<B256>(accepted["acceptedID"].clone())?
        );
    }
    Ok(())
}

/// Record, Witness, header and History of one height.
type Inputs = (Vec<u8>, Vec<u8>, Vec<u8>, Option<serde_json::Value>);

/// The RLP items of the list `raw`, each with its header.
fn rlp_items(raw: &[u8]) -> Result<Vec<&[u8]>> {
    let mut payload = raw;
    let mut list = Header::decode_bytes(&mut payload, true)?;
    let mut out = vec![];
    while !list.is_empty() {
        let item = list;
        let header = Header::decode(&mut list)?;
        list = &list[header.payload_length..];
        out.push(&item[..item.len() - list.len()]);
    }
    Ok(out)
}

/// Resuming at a non-Genesis parent and replaying the rest of the archive
/// reaches the same head as replaying it from Genesis. The parent's L1 source
/// is opened by the next height's CL frontier, and its L1Origin record by the
/// next height's execution witness.
#[test]
fn source_resume() -> Result<()> {
    use ssz::Encode;
    for (sample, last, parent) in [
        ("source-history.tar.gz", 5, 3),
        ("gloas-history.tar.gz", 5, 3),
        ("funds-history.tar.gz", 39, 2),
        ("distributed-history.tar.gz", 10, 2),
        ("wallet-interval/history.tar.gz", 10, 2),
    ] {
        let archive = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../spec/testvectors")
            .join(sample);
        let history = Fixture::open(archive, None)?;
        let read = |entry: &str| history.read(entry);
        let json = |entry: &str| -> Result<serde_json::Value> {
            Ok(serde_json::from_slice(&read(entry)?)?)
        };
        let manifest = json("manifest.json")?;
        let authority = json("authority.json")?;
        let evidence = json("evidence.json")?;
        let initial = metis_protocol::l1::authenticate(&authority, &evidence)?;
        let commitments = json("commitments.json")?;
        let identity: metis_execution_stf::replay::GenesisIdentity =
            serde_json::from_value(manifest.clone())?;
        let mut genesis = replay::RangeReplay::from_genesis(
            genesis_head(&commitments, initial.time)?,
            serde_json::from_value(manifest.clone())?,
            None,
            authority.clone(),
            metis_protocol::l1::Finality::LightClient,
            &evidence,
        )?;
        let inputs = |h: u64| -> Result<Inputs> {
            let raw = read(&format!("{h}.ssz"))?;
            let r = ReplayRecord::from_ssz_bytes(&raw).unwrap();
            let witness = read(&format!("{h}.witness.rlp"))?;
            let header = match (r.header.kind, r.body.predicate) {
                (1, _) => read(&format!("{h}.header.rlp"))?,
                (3, 2) => read(&format!("{h}.candidate-header.rlp"))?,
                _ => vec![],
            };
            let history = read(&format!("{h}.history.json"))
                .ok()
                .map(|b| serde_json::from_slice(&b))
                .transpose()?;
            Ok((raw, witness, header, history))
        };
        // The same replay with finality left to the caller: the evidence
        // holds no bootstrap, committee update or signature.
        let bare = |e: &serde_json::Value| {
            serde_json::json!({ "light": { "version": e["light"]["version"], "data": {
                "finalized_header": e["light"]["data"]["finalized_header"],
            } }, "header": e["header"] })
        };
        let bare_history = |h: &Option<serde_json::Value>| {
            h.as_ref()
                .map(|h| serde_json::json!({ "Evidence": bare(&h["Evidence"]) }))
        };
        let mut external = replay::RangeReplay::from_genesis(
            genesis_head(&commitments, initial.time)?,
            serde_json::from_value(manifest.clone())?,
            None,
            authority.clone(),
            metis_protocol::l1::Finality::External,
            &bare(&evidence),
        )?;
        assert_eq!(external.published(), &initial, "{sample}");
        let mut supplied = None;
        for h in 1..=parent {
            let (raw, witness, header, history) = inputs(h)?;
            genesis.advance(&raw, &witness, &header, &[], &[], history.as_ref())?;
            external.advance(
                &raw,
                &witness,
                &header,
                &[],
                &[],
                bare_history(&history).as_ref(),
            )?;
            assert_eq!(external.head(), genesis.head(), "{sample}: height {h}");
            assert_eq!(
                external.pending(),
                genesis.pending(),
                "{sample}: height {h}"
            );
            if history.is_some() {
                supplied = history;
            }
        }
        let parent_record = ReplayRecord::from_ssz_bytes(&read(&format!("{parent}.ssz"))?).unwrap();
        let next = read(&format!("{}.witness.rlp", parent + 1))?;
        let sections = metis_protocol::normal::WitnessSections::decode(&next)?;
        let execution = rlp_items(sections.execution)?;
        let nodes = rlp_items(execution[2])?
            .into_iter()
            .map(|node| {
                Ok(Bytes::from(
                    Header::decode_bytes(&mut &node[..], false)?.to_vec(),
                ))
            })
            .collect::<Result<Vec<_>>>()?;
        let resume_with = |finality, published: metis_protocol::l1::Anchor| {
            replay::RangeReplay::from_parent(
                identity.clone(),
                0,
                None,
                authority.clone(),
                finality,
                replay::ParentState {
                    header: &parent_record.header.as_ssz_bytes(),
                    outbox: genesis.outbox(),
                    published,
                    source_frontier: sections.native_frontier,
                    origin_nodes: nodes.clone(),
                },
            )
        };
        let resume = |published| resume_with(metis_protocol::l1::Finality::LightClient, published);
        // The parent has switched source but not yet projected it: its latest
        // L1Origin record is still the Genesis source.
        let origin = replay::latest_origin(
            genesis.head().execution_root.into(),
            nodes.clone(),
            serde_json::from_str::<serde_json::Value>(include_str!(
                "../../../genesis/profile.json"
            ))?["SystemAddresses"]["L1Origin"]
                .as_str()
                .unwrap()
                .parse()?,
        )?;
        assert_ne!(genesis.published(), &initial, "{sample}");
        assert_eq!(
            origin[..4],
            [
                U256::from(initial.number),
                U256::from(initial.time),
                U256::from_be_bytes(initial.execution),
                U256::from_be_bytes(initial.state),
            ],
            "{sample}"
        );
        // A source other than the one the parent publishes is rejected.
        let mut wrong = genesis.published().clone();
        wrong.number += 1;
        assert!(resume(wrong).is_err(), "{sample}: wrong source accepted");
        let mut resumed = resume(genesis.published().clone())?;
        assert_eq!(resumed.head(), genesis.head());
        let mut resumed_external = resume_with(
            metis_protocol::l1::Finality::External,
            genesis.published().clone(),
        )?;
        for h in parent + 1..=last {
            let (raw, witness, header, mut history) = inputs(h)?;
            genesis.advance(&raw, &witness, &header, &[], &[], history.as_ref())?;
            // The pending successor is not carried across a resume: its History is supplied again.
            if h == parent + 1 && history.is_none() && supplied.is_some() {
                history = supplied.take();
            }
            resumed.advance(&raw, &witness, &header, &[], &[], history.as_ref())?;
            for replay in [&mut external, &mut resumed_external] {
                replay.advance(
                    &raw,
                    &witness,
                    &header,
                    &[],
                    &[],
                    bare_history(&history).as_ref(),
                )?;
                assert_eq!(replay.head(), genesis.head(), "{sample}: height {h}");
                assert_eq!(replay.outbox(), genesis.outbox(), "{sample}: height {h}");
            }
            assert_eq!(resumed.head(), genesis.head(), "{sample}: height {h}");
            assert_eq!(resumed.outbox(), genesis.outbox(), "{sample}: height {h}");
        }
        assert_eq!(resumed.published(), genesis.published(), "{sample}");
        assert_eq!(external.published(), genesis.published(), "{sample}");
        assert_eq!(
            resumed_external.published(),
            genesis.published(),
            "{sample}"
        );
    }
    Ok(())
}
