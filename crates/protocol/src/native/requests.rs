//! Native consumption of the Hub prefix in enqueue order.
use super::{
    ledger::{RESERVED, Record},
    *,
};
use crate::hub::{HubRequest, kind};
use k256::ecdsa::{RecoveryId, Signature, VerifyingKey};
use std::collections::BTreeSet;

fn operator(network: NetworkInstanceID, hub: [u8; 20], r: &HubRequest) -> Option<[u8; 33]> {
    let key: [u8; 33] = r.operatorKey.as_ref().try_into().ok()?;
    let raw: &[u8; 65] = r.proofOfPossession.as_ref().try_into().ok()?;
    if raw[64] > 1 {
        return None;
    }
    let sig = Signature::from_slice(&raw[..64]).ok()?;
    if sig.normalize_s().is_some() {
        return None;
    }
    let digest = crate::keccak256(
        &[
            &crate::payload::domain(b"METIS_OPERATOR_POP")[..],
            &network.0.0,
            &hub,
            r.schema.as_slice(),
            &[r.kind],
            &r.entity.to_le_bytes(),
            r.applicant.as_slice(),
            r.recipient.as_slice(),
            r.beneficiary.as_slice(),
            &r.amount.to_le_bytes(),
            &key,
        ]
        .concat(),
    );
    let recovered =
        VerifyingKey::recover_from_prehash(&digest.0, &sig, RecoveryId::try_from(raw[64]).ok()?)
            .ok()?;
    (recovered.to_encoded_point(true).as_bytes() == key).then_some(key)
}

impl NativeParent<'_> {
    pub(super) fn consume(
        &mut self,
        parents: &[Member],
        record: &ReplayRecord,
        hub: [u8; 20],
        requests: &[HubRequest],
    ) -> Result<Vec<bool>> {
        let height = record.header.height;
        let time = record.open.execution_time;
        let e = record.header.execution_height;
        let minimum = self.config.minimum;
        let delay = self.config.delay;
        let mut transferred = BTreeSet::new();
        let mut outcomes = Vec::new();
        for r in requests {
            ensure!(
                self.config.consumed.checked_add(1) == Some(r.sequence)
                    && r.instance.0 == self.network.0.0
                    && r.enqueued > 0
                    && r.enqueued <= height,
                "invalid Hub request sequence or domain"
            );
            let id = crate::keccak256(
                &[
                    &crate::payload::domain(b"METIS_HUB_REQUEST")[..],
                    &r.instance.0,
                    &hub,
                    &r.sequence.to_le_bytes(),
                ]
                .concat(),
            )
            .0;
            let mut rec = Record {
                id,
                sequence: r.sequence,
                entity: r.entity,
                amount: r.amount,
                mature_at: 0,
                enqueue_e: 0,
                accepted_height: 0,
                accepted_time: 0,
                queue_position: 0,
                kind: r.kind,
                status: 1,
                applicant: r.applicant.into_array(),
                recipient: r.recipient.into_array(),
            };
            let k = r
                .entity
                .checked_sub(1)
                .and_then(|i| usize::try_from(i).ok());
            let parent = k.and_then(|i| parents.get(i));
            let m = k.and_then(|i| self.members.get(i));
            let owner = parent.zip(m).is_some_and(|(p, m)| {
                p.identity.owner == rec.applicant
                    && m.identity.owner == p.identity.owner
                    && !transferred.contains(&r.entity)
            });
            let accepted = match r.kind {
                kind::TOP_UP => {
                    if let Some(m) = k.and_then(|k| self.members.get_mut(k)).filter(|m| {
                        parent.is_some()
                            && !m.discipline.exiting
                            && m.identity.creation < r.enqueued
                            && r.amount > 0
                            && self.config.custody.bond.checked_add(r.amount).is_some()
                    }) {
                        m.bond.active += r.amount;
                        self.config.custody.bond += r.amount;
                        m.qualify(minimum);
                        true
                    } else {
                        false
                    }
                }
                kind::FUND_REWARDS => {
                    if r.entity == 0
                        && r.amount > 0
                        && let Some(pool) = self.config.custody.pool.checked_add(r.amount)
                    {
                        self.config.custody.pool = pool;
                        true
                    } else {
                        false
                    }
                }
                kind::WITHDRAW_PRINCIPAL => {
                    if owner
                        && r.amount > 0
                        && !r.recipient.is_zero()
                        && m.is_some_and(|m| m.bond.active >= r.amount)
                        && time.checked_add(delay).is_some()
                        && (delay == 0 || self.config.ledger.heap < i32::MAX as u64)
                    {
                        let m = &mut self.members[k.unwrap()];
                        m.bond.active -= r.amount;
                        m.bond.pending += r.amount;
                        m.qualify(minimum);
                        self.config.custody.unpaid += r.amount;
                        self.config.custody.bond -= r.amount;
                        rec.mature_at = time + delay;
                        if delay > 0 {
                            self.push_maturity(&rec)?;
                        } else {
                            self.enqueue(&mut rec, e)?;
                        }
                        true
                    } else {
                        false
                    }
                }
                kind::CLAIM_BID | kind::CLAIM_REWARD => {
                    if r.amount > 0
                        && !r.recipient.is_zero()
                        && ((r.kind == kind::CLAIM_BID) == (r.entity == 0))
                    {
                        let (ns, key) = rec.reward_key();
                        let (total, reserved) = self.reward(ns, &key)?;
                        let amount = U256::from(r.amount);
                        if total - reserved >= amount {
                            self.set_reward(ns, &key, total, reserved + amount)?;
                            self.enqueue(&mut rec, e)?;
                            true
                        } else {
                            false
                        }
                    } else {
                        false
                    }
                }
                kind::SET_PARAMETERS => self.parameters(r.entity, r.values),
                kind::APPOINT_VALIDATOR => {
                    if !r.recipient.is_zero()
                        && let Some(key) = operator(self.network, hub, r)
                    {
                        self.config.validator = key;
                        self.config.beneficiary = rec.recipient;
                        true
                    } else {
                        false
                    }
                }
                kind::CREATE_SEQUENCER => {
                    if self.members.len() < MAX_SEQUENCERS
                        && r.amount > 0
                        && !r.beneficiary.is_zero()
                        && self.config.custody.bond.checked_add(r.amount).is_some()
                        && let Some(key) = operator(self.network, hub, r)
                        && !self.members.iter().any(|m| m.identity.key == key)
                    {
                        let mut m = Member {
                            discipline: Discipline::default(),
                            bond: Bond {
                                active: r.amount,
                                pending: 0,
                                qualified: false,
                            },
                            identity: Identity {
                                key,
                                owner: rec.applicant,
                                beneficiary: r.beneficiary.into_array(),
                                permission: false,
                                creation: height,
                            },
                            nomination: Nomination::default(),
                        };
                        m.qualify(minimum);
                        self.members.push(m);
                        rec.entity = self.members.len() as u64;
                        self.config.custody.bond += r.amount;
                        true
                    } else {
                        false
                    }
                }
                _ => {
                    if let Some(k) = k.filter(|k| *k < self.members.len()) {
                        let new_key = if r.kind == kind::SET_SEQUENCER_KEY {
                            operator(self.network, hub, r).filter(|key| {
                                !self
                                    .members
                                    .iter()
                                    .enumerate()
                                    .any(|(i, m)| i != k && m.identity.key == *key)
                            })
                        } else {
                            None
                        };
                        let m = &mut self.members[k];
                        match r.kind {
                            kind::EXIT if owner && !m.discipline.exiting => {
                                m.discipline.exiting = true;
                                m.qualify(minimum);
                                true
                            }
                            kind::APPROVE_SEQUENCER | kind::REVOKE_SEQUENCER
                                if !m.discipline.exiting =>
                            {
                                m.identity.permission = r.kind == kind::APPROVE_SEQUENCER;
                                true
                            }
                            kind::CONFIGURE_PAYOUT
                                if owner && !m.discipline.exiting && !r.recipient.is_zero() =>
                            {
                                m.identity.beneficiary = rec.recipient;
                                true
                            }
                            kind::SET_SEQUENCER_KEY
                                if owner && !m.discipline.exiting && new_key.is_some() =>
                            {
                                m.identity.key = new_key.unwrap();
                                true
                            }
                            kind::NOMINATE_OWNER if owner && !m.discipline.exiting => {
                                m.nomination = if r.recipient.is_zero() {
                                    Nomination::default()
                                } else {
                                    Nomination {
                                        nominee: rec.recipient,
                                        sequence: r.sequence,
                                    }
                                };
                                true
                            }
                            kind::ACCEPT_OWNER
                                if !m.discipline.exiting
                                    && parent.is_some_and(|p| {
                                        p.nomination == m.nomination
                                            && p.nomination.nominee != [0; 20]
                                            && p.nomination.nominee == rec.applicant
                                            && p.nomination.sequence == r.values[0]
                                    }) =>
                            {
                                m.identity.owner = rec.applicant;
                                m.nomination = Nomination::default();
                                transferred.insert(r.entity);
                                true
                            }
                            kind::RESTORE_SEQUENCER
                                if !m.discipline.exiting && m.discipline.restricted =>
                            {
                                m.discipline.restricted = false;
                                true
                            }
                            _ => false,
                        }
                    } else {
                        false
                    }
                }
            };
            if kind::funded(r.kind) {
                outcomes.push(accepted);
            }
            if accepted {
                rec.status = if matches!(
                    r.kind,
                    kind::WITHDRAW_PRINCIPAL | kind::CLAIM_BID | kind::CLAIM_REWARD
                ) {
                    RESERVED
                } else {
                    2
                };
            }
            if rec.status == RESERVED {
                rec.accepted_height = height;
                rec.accepted_time = time;
            }
            self.config.consumed = r.sequence;
            self.save_request(&rec)?;
        }
        Ok(outcomes)
    }
    fn parameters(&mut self, family: u64, v: [u64; 5]) -> bool {
        match family {
            1 if v[2] > 0 && (v[0] | v[1]) != 0 && v[3] <= v[4] => {
                self.config.da = Fees {
                    blob: v[0],
                    execution: v[1],
                    rate: v[2],
                    minimum: v[3],
                    maximum: v[4],
                };
            }
            2 if v[0] > 0 && v[1] > 0 && v[2] <= v[0] && v[3] == 0 && v[4] == 0 => {
                self.config.minimum = v[0];
                self.config.max_bid = v[1];
                self.config.slash = v[2];
            }
            3 if v[1] <= i64::MAX as u64 && v[2] <= i64::MAX as u64 && v[3] == 0 && v[4] == 0 => {
                self.config.reward = v[0];
                self.config.jail = v[1];
                self.config.delay = v[2];
            }
            _ => return false,
        }
        true
    }
}
