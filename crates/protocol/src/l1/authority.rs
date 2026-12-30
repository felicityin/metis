//! The L1 authority of a network: the Ethereum whose finalized history its L1
//! sources are. [`Authority::from_json`] reads it from `authority.json` and
//! keeps only the fields this crate uses, so two files that differ elsewhere
//! are the same authority. The file of a pinned network is compared whole
//! with its profile before that. The types here read and write the kept
//! fields only: they refuse a file that carries others.
use alloy_primitives::hex;
use serde::{Deserialize, Deserializer, Serialize, Serializer, de::Error};
use serde_json::Value;

/// Bytes of a fixed length, in JSON as hex after one `0x`: written in
/// lowercase, read in either case.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Hex<const N: usize>(pub [u8; N]);

impl<const N: usize> Serialize for Hex<N> {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        s.collect_str(&format_args!("0x{}", hex::encode(self.0)))
    }
}

impl<'de, const N: usize> Deserialize<'de> for Hex<N> {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let text = String::deserialize(d)?;
        let digits = text
            .strip_prefix("0x")
            .ok_or_else(|| D::Error::custom("hex prefix"))?;

        // The decoder would skip a prefix of its own, so a second `0x` is
        // refused here with any other length.
        if digits.len() != 2 * N {
            return Err(D::Error::custom("wrong field length"));
        }

        let mut bytes = [0; N];
        hex::decode_to_slice(digits, &mut bytes).map_err(D::Error::custom)?;

        Ok(Self(bytes))
    }
}

/// An integer the Beacon API writes as a decimal string.
mod decimal {
    use serde::{Deserialize, Deserializer, Serializer, de::Error};

    pub fn serialize<S: Serializer>(v: &u64, s: S) -> Result<S::Ok, S::Error> {
        s.collect_str(v)
    }

    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<u64, D::Error> {
        String::deserialize(d)?.parse().map_err(D::Error::custom)
    }
}

/// Beacon preset of the authority's L1. A file without one is mainnet.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum BeaconPreset {
    #[default]
    Mainnet,
    Minimal,
}

/// The fields of `authority.json` this crate reads. It has no activation
/// schedule: a file that carries one, or any other unknown field, is refused
/// as the node refuses it.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Authority {
    pub preset: BeaconPreset,
    pub chain: Chain,
    /// Hash of the execution Genesis block.
    pub genesis: Hex<32>,
    pub beacon_genesis: BeaconGenesis,
    pub slot_seconds: u64,
    pub light_client: LightClient,
}

/// Execution chain configuration: the chain ID and the fork times and blob
/// schedules that decide a header's fork and blob base fee.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Chain {
    pub chain_id: u64,
    pub cancun_time: Option<u64>,
    pub prague_time: Option<u64>,
    pub osaka_time: Option<u64>,
    pub bpo1_time: Option<u64>,
    pub bpo2_time: Option<u64>,
    pub bpo3_time: Option<u64>,
    pub bpo4_time: Option<u64>,
    pub bpo5_time: Option<u64>,
    pub amsterdam_time: Option<u64>,
    #[serde(default)]
    pub blob_schedule: BlobSchedules,
}

/// The blob schedule of each fork that has one, by the fork's name.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BlobSchedules {
    pub cancun: Option<BlobSchedule>,
    pub prague: Option<BlobSchedule>,
    pub bpo1: Option<BlobSchedule>,
    pub bpo2: Option<BlobSchedule>,
    pub bpo3: Option<BlobSchedule>,
    pub bpo4: Option<BlobSchedule>,
    pub bpo5: Option<BlobSchedule>,
}

/// Most blobs of a block and the blob base fee update fraction of one fork.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct BlobSchedule {
    pub max: u64,
    pub base_fee_update_fraction: u64,
}

/// Number of forks that can carry a blob schedule.
pub const BLOB_FORKS: usize = 7;

/// Drop the fields of a JSON object that `kept` does not have.
fn retain_fields(object: &mut Value, kept: &impl Serialize) -> serde_json::Result<()> {
    let kept = serde_json::to_value(kept)?;

    if let (Value::Object(fields), Value::Object(kept)) = (object, kept) {
        fields.retain(|name, _| kept.contains_key(name));
    }

    Ok(())
}

/// Refuse a blob schedule the node refuses: an unknown fork or field name,
/// a negative `max` or `target`, or a `baseFeeUpdateFraction` that is zero or
/// not an unsigned integer. Only the fields projected to the fee calculation are
/// kept; the others are checked before they are dropped.
fn check_blob_schedules(schedules: &Value) -> serde_json::Result<()> {
    let Some(forks) = schedules.as_object() else {
        return Ok(());
    };

    // The names `BlobSchedules` and `BlobSchedule` read are the names the
    // node accepts, so a fork added to either is accepted here too. `target`
    // is the node's own blob count, which this crate does not read.
    let forks_read = serde_json::to_value(BlobSchedules::default())?;
    let fields_read = serde_json::to_value(BlobSchedule::default())?;

    for (fork, schedule) in forks {
        if forks_read.get(fork).is_none() {
            return Err(<serde_json::Error as Error>::custom(format!(
                "unknown blobSchedule field `{fork}`"
            )));
        }

        let Some(fields) = schedule.as_object() else {
            continue;
        };

        for (name, value) in fields {
            if fields_read.get(name).is_none() && name.as_str() != "target" {
                return Err(<serde_json::Error as Error>::custom(format!(
                    "unknown blobSchedule field `{fork}.{name}`"
                )));
            }

            let valid = match name.as_str() {
                "max" | "target" => non_negative(value),
                "baseFeeUpdateFraction" => value.as_u64().is_some_and(|v| v != 0),
                _ => false,
            };

            if !valid {
                return Err(<serde_json::Error as Error>::custom(format!(
                    "invalid blobSchedule field `{fork}.{name}`"
                )));
            }
        }
    }

    Ok(())
}

fn non_negative(value: &Value) -> bool {
    value.as_u64().is_some() || value.as_i64().is_some_and(|v| v >= 0)
}

impl Chain {
    /// The kept fields of a complete execution chain configuration, which
    /// carries many this crate does not read.
    pub fn from_json(config: &Value) -> serde_json::Result<Self> {
        let mut config = config.clone();
        retain_fields(&mut config, &Self::default())?;

        if let Some(schedules) = config.get_mut("blobSchedule") {
            check_blob_schedules(schedules)?;
            retain_fields(schedules, &BlobSchedules::default())?;
            let forks = schedules.as_object_mut().into_iter().flatten();

            for (_, schedule) in forks {
                retain_fields(schedule, &BlobSchedule::default())?;
            }
        }

        serde_json::from_value(config)
    }

    /// The activation time and blob schedule of each fork that can carry
    /// one, in activation order: Cancun, Prague, BPO1 to BPO5.
    pub fn blob_forks(&self) -> [(Option<u64>, Option<BlobSchedule>); BLOB_FORKS] {
        let s = &self.blob_schedule;
        [
            (self.cancun_time, s.cancun),
            (self.prague_time, s.prague),
            (self.bpo1_time, s.bpo1),
            (self.bpo2_time, s.bpo2),
            (self.bpo3_time, s.bpo3),
            (self.bpo4_time, s.bpo4),
            (self.bpo5_time, s.bpo5),
        ]
    }
}

/// The Beacon Genesis the light client's signing domain is derived from.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BeaconGenesis {
    #[serde(with = "decimal")]
    pub genesis_time: u64,
    pub genesis_validators_root: Hex<32>,
}

/// The light client's trusted checkpoint and the fork version it signs under.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct LightClient {
    pub checkpoint: Hex<32>,
    pub fork_version: Hex<4>,
}
