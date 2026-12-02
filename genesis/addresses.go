package genesis

import (
	"bytes"
	"fmt"
	"reflect"

	"github.com/ethereum/go-ethereum/common"
)

// AddressSourcePath is the source unit name used by solc relative to Foundry's root.
const AddressSourcePath = "contracts/l2/system/SystemAddresses.sol"

// SolidityAddresses renders the exact source shared by Solidity and Genesis artifact validation.
func SolidityAddresses() []byte {
	var out bytes.Buffer
	out.WriteString("// SPDX-License-Identifier: MIT\npragma solidity 0.8.39;\n\n// After editing genesis/profile.json, regenerate with: go run ./cmd/metis-node genesis system-addresses\n")
	table := reflect.ValueOf(development.SystemAddresses)
	for field := range table.NumField() {
		name := table.Type().Field(field).Tag.Get("sol")
		addr := table.Field(field).Interface().(common.Address)
		fmt.Fprintf(&out, "address constant %s = %s;\n", name, addr.Hex())
	}
	return out.Bytes()
}

// FeeVaultAddresses identifies the two operating vaults and the DA authority.
func FeeVaultAddresses() (treasury, vault, registry common.Address) {
	a := development.SystemAddresses
	return a.L2Treasury, a.L2DAFeeVault, a.L2DARegistry
}

func ExecutorRegistryAddress() common.Address { return development.SystemAddresses.L2ExecutorRegistry }

func RequestHubAddress() common.Address { return development.SystemAddresses.L2RequestHub }

func OriginAddress() common.Address { return development.SystemAddresses.L1Origin }

// AssetReserveAddresses returns the pinned Metis mapping registry and native custody account.
func AssetReserveAddresses() (registry, reserve common.Address) {
	return development.SystemAddresses.L2AssetAdapterRegistry, development.SystemAddresses.L2NativeReserve
}
