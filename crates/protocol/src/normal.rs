//! Canonical replay containers for the development consensus profile.
use crate::{DecisionRecovery, payload::ObjectDescriptor};
use ssz_derive::{Decode, Encode};
use ssz_types::{
    VariableList,
    typenum::{U15, U1024, U1048576},
};
use tree_hash_derive::TreeHash;

type Root = [u8; 32];
pub type Signature = [u8; 65];
pub type OriginalBytes = VariableList<u8, U1048576>;

#[derive(
    Debug, PartialEq, Eq, Decode, Encode, TreeHash, alloy_rlp::RlpEncodable, alloy_rlp::RlpDecodable,
)]
pub struct Head {
    pub h: u64,
    pub e: u64,
    pub time: u64,
    pub block_id: Root,
    pub consensus_root: Root,
    pub execution_hash: Root,
    pub execution_root: Root,
}

/// Raw RLP sections of the Go archive Witness.
#[derive(Clone, Copy, Debug)]
pub struct WitnessSections<'a> {
    pub head: &'a [u8],
    pub native_table: &'a [u8],
    pub native_frontier: &'a [u8],
    pub execution: &'a [u8],
}

impl<'a> WitnessSections<'a> {
    pub fn decode(mut raw: &'a [u8]) -> anyhow::Result<Self> {
        use alloy_rlp::Header;
        let mut payload = Header::decode_bytes(&mut raw, true)?;
        anyhow::ensure!(raw.is_empty(), "trailing Witness data");
        let mut sections = [&[][..]; 4];
        for section in &mut sections {
            anyhow::ensure!(!payload.is_empty(), "expected four Witness sections");
            let item = payload;
            let header = Header::decode(&mut payload)?;
            payload = &payload[header.payload_length..];
            *section = &item[..item.len() - payload.len()];
        }
        anyhow::ensure!(payload.is_empty(), "expected four Witness sections");
        let [head, native_table, native_frontier, execution] = sections;
        Ok(Self {
            head,
            native_table,
            native_frontier,
            execution,
        })
    }
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Open {
    pub instance: Root,
    pub protocol_profile: Root,
    pub execution_profile: Root,
    pub parent: Head,
    pub height: u64,
    pub attempt: u64,
    pub open_time: u64,
    pub execution_time: u64,
    pub bid_deadline: u64,
    pub selection_deadline: u64,
    pub reveal_window: u64,
    pub pacing: u64,
    pub publication_plan: Root,
    pub height_context: Root,
    pub max_candidate_bytes: u64,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Input {
    pub coinbase: [u8; 20],
    pub random: Root,
    pub bid_gwei: u64,
    pub transactions: VariableList<OriginalBytes, U1024>,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Bid {
    pub auction_id: Root,
    pub sequencer_index: u64,
    pub amount: u64,
    pub payload: Root,
    pub execution_hash: Root,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Selection {
    pub auction_id: Root,
    pub bid_set_root: Root,
    pub winning_bid: Root,
    pub signed_time: u64,
    pub reveal_deadline: u64,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Body {
    pub open_root: Root,
    pub bid_set_root: Root,
    pub selection_root: Root,
    pub payload: Root,
    pub execution_hash: Root,
    pub da_gas_price: u64,
    pub predicate: u8,
    pub recovery: DecisionRecovery,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct Header {
    pub instance: Root,
    pub protocol_profile: Root,
    pub execution_profile: Root,
    pub kind: u8,
    pub height: u64,
    pub slot: u64,
    pub execution_height: u64,
    pub time: u64,
    pub parent_id: Root,
    pub parent_root: Root,
    pub consensus_root: Root,
    pub execution_root: Root,
    pub execution_hash: Root,
    pub body_root: Root,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct SignedBid {
    pub bid: Bid,
    pub signature: Signature,
    pub descriptor: ObjectDescriptor,
}
#[derive(Debug, Decode, Encode, TreeHash)]
pub struct ReplayRecord {
    pub open: Open,
    pub open_signature: Signature,
    pub descriptor: ObjectDescriptor,
    pub bid: Bid,
    pub bid_signature: Signature,
    pub other_bids: VariableList<SignedBid, U15>,
    pub selection: Selection,
    pub selection_signature: Signature,
    pub original_input: OriginalBytes,
    pub body: Body,
    pub header: Header,
    pub signature: Signature,
}

impl Header {
    /// The common head this signed header commits to; its BlockID is derived from the header root.
    pub fn head(&self) -> Head {
        use crate::{BlockIDDomain, Hash, HeaderRoot, derive_block_id};
        use tree_hash::TreeHash;
        let h = self;
        Head {
            h: h.height,
            e: h.execution_height,
            time: h.time,
            block_id: derive_block_id(
                HeaderRoot(Hash(h.tree_hash_root().0)),
                BlockIDDomain(Hash(crate::payload::domain(b"METIS_BLOCK_ID"))),
            )
            .0
            .0,
            consensus_root: h.consensus_root,
            execution_hash: h.execution_hash,
            execution_root: h.execution_root,
        }
    }
}

impl ReplayRecord {
    pub fn head(&self) -> Head {
        self.header.head()
    }

    /// Authenticate the validator-signed result and the original input it commits.
    /// The caller supplies the common parent, role key and profiles selected at this height.
    /// Auction eligibility and the state transition are verified separately.
    pub fn authenticate_result(
        &self,
        parent: &Head,
        instance: Root,
        protocol: Root,
        execution: Root,
        validator: &[u8],
        bidder: impl Fn(&Bid) -> anyhow::Result<[u8; 33]>,
    ) -> anyhow::Result<()> {
        use crate::{BlockSigningDomain, Hash, HeaderRoot, derive_sign_digest};
        use anyhow::{Context, ensure};
        use k256::ecdsa::{RecoveryId, Signature, VerifyingKey};
        use tree_hash::TreeHash;
        let h = &self.header;
        let height = parent
            .h
            .checked_add(1)
            .context("consensus height overflow")?;
        ensure!(
            &self.open.parent == parent
                && h.parent_id == parent.block_id
                && h.parent_root == parent.consensus_root,
            "signed parent mismatch"
        );
        ensure!(
            h.height == height
                && self.open.height == height
                && h.slot == height
                && h.time > parent.time,
            "signed height or time mismatch"
        );
        ensure!(
            h.instance == instance
                && self.open.instance == instance
                && h.protocol_profile == protocol
                && self.open.protocol_profile == protocol
                && h.execution_profile == execution
                && self.open.execution_profile == execution,
            "signed instance or profile mismatch"
        );
        let o = &self.open;
        let context = crate::keccak256(
            &[
                &crate::payload::domain(b"METIS_HEIGHT_CONTEXT")[..],
                &ssz::Encode::as_ssz_bytes(parent),
                &protocol,
                &execution,
            ]
            .concat(),
        );
        ensure!(
            o.height_context == context.0
                && o.attempt > 0
                && o.open_time >= parent.time
                && o.open_time.checked_add(8).is_some()
                && o.open_time.checked_add(2) == Some(o.bid_deadline)
                && o.bid_deadline.checked_add(1) == Some(o.selection_deadline)
                && o.reveal_window == 2
                && o.pacing == 1
                && o.max_candidate_bytes == 1 << 20,
            "invalid frozen Open context"
        );
        if h.kind != 2 {
            use ssz::{Decode, Encode};
            let input = Input::from_ssz_bytes(&self.original_input)
                .ok()
                .filter(|input| input.as_ssz_bytes().as_slice() == &self.original_input[..]);
            match (h.kind, self.body.predicate, input) {
                (3, 1, None) => (),
                (1, 0, Some(input)) | (3, 2, Some(input)) if input.bid_gwei == self.bid.amount => {}
                _ => anyhow::bail!("candidate encoding or quote contradicts signed result"),
            }
        }
        let body = &self.body;
        ensure!(
            h.body_root == body.tree_hash_root().0 && h.execution_hash == body.execution_hash,
            "signed body mismatch"
        );
        let signed =
            |tag: &[u8], object: Root, raw: &[u8], expected: &[u8]| -> anyhow::Result<()> {
                let digest = derive_sign_digest(
                    HeaderRoot(Hash(object)),
                    BlockSigningDomain(Hash(crate::payload::domain(tag))),
                );
                let raw: &[u8; 65] = raw.try_into().context("invalid signature length")?;
                let sig = Signature::from_slice(&raw[..64])?;
                ensure!(
                    raw[64] <= 1 && sig.normalize_s().is_none(),
                    "noncanonical signature"
                );
                let key = VerifyingKey::recover_from_prehash(
                    &digest.0.0,
                    &sig,
                    RecoveryId::try_from(raw[64])?,
                )?;
                ensure!(
                    key.to_encoded_point(true).as_bytes() == expected,
                    "wrong signer"
                );
                Ok(())
            };
        signed(
            b"METIS_BLOCK_SIGN",
            h.tree_hash_root().0,
            &self.signature,
            validator,
        )?;
        match h.kind {
            1 => ensure!(
                Some(h.execution_height) == parent.e.checked_add(1)
                    && body.predicate == 0
                    && self.bid.execution_hash == h.execution_hash,
                "invalid NORMAL execution anchor"
            ),
            2 | 3 => ensure!(
                h.execution_height == parent.e
                    && h.execution_hash == parent.execution_hash
                    && h.execution_root == parent.execution_root,
                "CL-only execution anchor changed"
            ),
            _ => anyhow::bail!("unsupported result kind"),
        }
        let build_domain = crate::payload::domain(b"METIS_BUILD_CONTEXT");
        let build =
            crate::keccak256(&[&build_domain[..], &ssz::Encode::as_ssz_bytes(&self.open)].concat());
        let auction_domain = crate::payload::domain(b"METIS_AUCTION_ID");
        let auction = crate::keccak256(
            &[
                &auction_domain[..],
                &instance,
                &height.to_le_bytes(),
                &parent.block_id,
                &self.open.attempt.to_le_bytes(),
                &build.0,
            ]
            .concat(),
        );
        ensure!(
            self.bid.auction_id == auction.0
                && self.selection.auction_id == auction.0
                && self.bid.payload == body.payload
                && body.payload
                    == crate::payload::payload_commitment(auction, self.descriptor, &[]).0,
            "signed payload mismatch"
        );
        let container =
            |fields: &[Root]| tree_hash::merkle_root(fields.as_flattened(), fields.len()).0;
        let open_root = self.open.tree_hash_root().0;
        signed(
            b"METIS_OPEN_SIGN",
            open_root,
            &self.open_signature,
            validator,
        )?;
        ensure!(
            body.open_root == container(&[open_root, self.open_signature.tree_hash_root().0]),
            "signed Open commitment mismatch"
        );
        let packet = |b: &Bid, sig: &[u8; 65], d: ObjectDescriptor| -> anyhow::Result<Root> {
            ensure!(
                b.auction_id == auction.0
                    && d.object_type == 1
                    && d.codec_version == 1
                    && (1..=self.open.max_candidate_bytes).contains(&d.original_length)
                    && b.payload == crate::payload::payload_commitment(auction, d, &[]).0,
                "invalid bid descriptor"
            );
            signed(b"METIS_BID_SIGN", b.tree_hash_root().0, sig, &bidder(b)?)?;
            Ok(container(&[
                b.tree_hash_root().0,
                sig.tree_hash_root().0,
                d.tree_hash_root().0,
            ]))
        };
        let winner = packet(&self.bid, &self.bid_signature, self.descriptor)?;
        let mut packets = vec![winner];
        let mut bidders = std::collections::BTreeSet::from([self.bid.sequencer_index]);
        let mut prev = &self.bid;
        for other in &self.other_bids {
            let b = &other.bid;
            ensure!(
                bidders.insert(b.sequencer_index)
                    && (prev.amount > b.amount
                        || (prev.amount == b.amount && prev.sequencer_index < b.sequencer_index)),
                "invalid bid ordering"
            );
            packets.push(packet(b, &other.signature, other.descriptor)?);
            prev = b;
        }
        let set = tree_hash::mix_in_length(
            &tree_hash::merkle_root(packets.as_flattened(), 16),
            packets.len(),
        )
        .0;
        let selection = self.selection.tree_hash_root().0;
        signed(
            b"METIS_SELECTION_SIGN",
            selection,
            &self.selection_signature,
            validator,
        )?;
        let selection_id = container(&[selection, self.selection_signature.tree_hash_root().0]);
        ensure!(
            body.selection_root == selection_id
                && self.selection.winning_bid == winner
                && self.selection.bid_set_root == set
                && body.bid_set_root == set,
            "signed selection mismatch"
        );
        let mut start = self.selection.signed_time;
        let mut end = self.selection.reveal_deadline;
        ensure!(
            (self.open.bid_deadline..=self.open.selection_deadline).contains(&start)
                && start.checked_add(self.open.reveal_window) == Some(end),
            "invalid selection window"
        );
        if let Some(s) = body.recovery.actual_recovery_notice() {
            let n = s.notice();
            let params = crate::keccak256(
                &[
                    &crate::payload::domain(b"METIS_RECOVERY_PARAMETERS")[..],
                    &1u64.to_le_bytes(),
                    &self.open.reveal_window.to_le_bytes(),
                ]
                .concat(),
            );
            ensure!(
                n.network_instance_id == instance
                    && n.h == height
                    && n.parent_consensus_block_id == parent.block_id
                    && n.auction_id == auction.0
                    && n.selection_id == selection_id
                    && n.source_protocol_profile_id == protocol
                    && n.frozen_recovery_parameters_id == params.0
                    && n.reason_code == 1,
                "notice differs from selected context"
            );
            ensure!(
                n.notice_time >= start
                    && n.notice_time.checked_add(1) == Some(n.window_start)
                    && n.window_start.checked_add(self.open.reveal_window)
                        == Some(n.reveal_deadline),
                "invalid recovery window"
            );
            signed(
                b"METIS_RECOVERY_NOTICE_SIGN",
                n.tree_hash_root().0,
                s.original_height_validator_signature(),
                validator,
            )?;
            start = n.window_start;
            end = n.reveal_deadline;
        }
        ensure!(
            h.time >= start && (h.kind != 2 || h.time >= end),
            "result before authorized window"
        );
        if h.kind == 2 {
            ensure!(
                self.original_input.is_empty() && body.predicate == 0,
                "invalid NO_REVEAL input"
            );
        } else {
            ensure!(
                !self.original_input.is_empty()
                    && self.descriptor == ObjectDescriptor::new(1, 1, &self.original_input),
                "unattributable reveal bytes"
            );
        }
        Ok(())
    }
}
