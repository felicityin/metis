package genesis

import (
	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/l1source/checkpoint"
	"github.com/metisl2/metis/protocol/bridge"
)

// OutboxProfile returns the source identity and capacity deployed by this Genesis at E.
func (i *Image) OutboxProfile(e uint64) (bridge.SourceDomain, uint64, bool) {
	b := i.manifest.GenericBridge
	if b == nil {
		return bridge.SourceDomain{}, 0, false
	}
	d := b.domain(i.manifest, i.origin, bridge.MetisToEthereum)
	if transition := b.L2Transition; transition.ActivationBlock != 0 && e >= transition.ActivationBlock {
		d.OutboxInstanceId = transition.SuccessorInstance
		return d, transition.SuccessorCapacity, true
	}
	return d, b.EpochCapacity, true
}

// HubProfile returns the approved Ethereum source route at a historical L1 height.
func (i *Image) HubProfile(height uint64) (BridgeProxy, bridge.SourceDomain, uint64, bool) {
	b := i.manifest.GenericBridge
	if b == nil {
		return BridgeProxy{}, bridge.SourceDomain{}, 0, false
	}
	d := b.domain(i.manifest, i.origin, bridge.EthereumToMetis)
	if t := b.L1Transition; t.ActivationBlock != 0 && height >= t.ActivationBlock {
		d.OutboxInstanceId = t.SuccessorInstance
		return b.Hub, d, t.SuccessorCapacity, true
	}
	return b.Hub, d, b.EpochCapacity, true
}

// RefundDispatchers returns the approved destination of each direction's terminal receipt.
func (i *Image) RefundDispatchers() (BridgeProxy, common.Address) {
	return i.manifest.GenericBridge.Receiver, development.SystemAddresses.L2BridgeDispatcher
}

// AcceptedRoute derives the approved historical settlement and Outbox schedule from Genesis.
func (i *Image) AcceptedRoute() (checkpoint.AcceptedRoute, bool) {
	b := i.manifest.GenericBridge
	if b == nil {
		return checkpoint.AcceptedRoute{}, false
	}
	return checkpoint.AcceptedRoute{OutboxSchedule: i.FrozenExecution().OutboxSchedule, Address: b.Settlement.Proxy.Account, ProxyCodeHash: b.Settlement.Proxy.CodeHash, Implementation: b.Settlement.Implementation.Account, ImplementationCodeHash: b.Settlement.Implementation.CodeHash, Network: i.manifest.Instance, Instance: b.SettlementInstance, SettlementProfile: b.SettlementProfile}, true
}
