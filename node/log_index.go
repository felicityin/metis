package node

import (
	"github.com/ethereum/go-ethereum/core/filtermaps"
	"github.com/ethereum/go-ethereum/log"
)

// StartLogIndex enables background indexing for a node that serves execution RPC.
func (n *Node) StartLogIndex() { n.ConfigureLogIndex(0, false) }

func (n *Node) ConfigureLogIndex(history uint64, disabled bool) {
	n.Coordinator().Lock()
	defer n.Coordinator().Unlock()

	if n.runtime.logIndex.Load() != nil {
		return
	}
	view := n.InstalledView()
	target := view.LogIndexView()
	if target == nil {
		log.Warn("Log index unavailable at installed execution head", "block", view.Head().E)
		return
	}
	index, err := filtermaps.NewFilterMaps(n.el, target, view.LogIndexCutoff(), 0, filtermaps.DefaultParams, filtermaps.Config{
		History:  history,
		Disabled: disabled,
	})
	if err != nil {
		log.Warn("Log index initialization failed", "err", err)
		return
	}
	index.Start()
	n.runtime.logDisabled.Store(disabled)
	n.runtime.logIndex.Store(index)
}
