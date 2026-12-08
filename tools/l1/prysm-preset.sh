# Select the Prysm v7.4.0 builds compiled for this genesis preset.
config="$work/network/consensus/config.yaml"
preset=$(sed -n 's/^PRESET_BASE: "\([^"]*\)"$/\1/p' "$config")
[[ "$preset" == "${L1_PRESET:-$preset}" ]] || { echo "L1_PRESET differs from the existing genesis" >&2; exit 1; }
case "$preset" in
  minimal)
    export PRYSM_ARCHIVE_SLOTS=8
    export PRYSM_BEACON_IMAGE=ethpandaops/prysm-beacon-chain:develop-minimal-6272efe
    export PRYSM_VALIDATOR_IMAGE=ethpandaops/prysm-validator:develop-minimal-6272efe
    export PRYSM_BEACON_ENTRY=/entrypoint.sh
    ;;
  mainnet) unset PRYSM_ARCHIVE_SLOTS PRYSM_BEACON_IMAGE PRYSM_VALIDATOR_IMAGE PRYSM_BEACON_ENTRY ;;
  *) echo "Unsupported Beacon preset: $preset" >&2; exit 1 ;;
esac
