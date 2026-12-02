package bridgeclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/executor/imt"
	"github.com/metisl2/metis/protocol/bridge"
)

// DiscoverRange checks the preferred reference, alternate evidence for the
// same root, and other published roots covering this interval. usable checks
// the target chain's cache or current certification route. The caller limits
// the number of pages and aggregate Envelope bytes across candidates.
func DiscoverRange(ctx context.Context, client *http.Client, origin *url.URL, d bridge.SourceDomain, tree common.Hash, epoch, nonce, width uint64, budget int64, pages int, usable func(context.Context, common.Hash, Proof) error) (common.Hash, Proof, error) {
	var zero common.Hash
	if pages <= 0 || usable == nil {
		return zero, Proof{}, errors.New("missing discovery budget or target route verifier")
	}
	seen := map[common.Hash]bool{}
	var last error
	for ref, expectedRoot := range discoveryCandidates(ctx, client, origin, tree, epoch, pages) {
		if ref == zero || seen[ref] {
			continue
		}
		if budget <= 0 {
			last = errEnvelopeBudget
			break
		}
		p, err := readRoot(ctx, client, origin, d, ref, expectedRoot, nonce, width)
		if errors.Is(err, errCatalogRoot) {
			// A misplaced entry can still appear in the correct epoch catalog.
			continue
		}
		if err != nil {
			last = err
			seen[ref] = true
			continue
		}
		seen[ref] = true
		if p.Identity.Epoch != epoch || imt.TreeID(p.Identity) != tree {
			last = errors.New("unexpected discovery tree")
			continue
		}
		p, err = openEnvelopes(ctx, client, origin, d, p, nonce, width, &budget)
		if err == nil {
			err = usable(ctx, ref, p)
		}
		if err == nil {
			return ref, p, nil
		}
		last = err
	}
	if err := ctx.Err(); err != nil {
		return zero, Proof{}, err
	}
	return zero, Proof{}, errors.Join(errors.New("no usable published root within discovery budget"), last)
}

func discoveryCandidates(ctx context.Context, client *http.Client, origin *url.URL, tree common.Hash, epoch uint64, pages int) iter.Seq2[common.Hash, common.Hash] {
	return func(yield func(common.Hash, common.Hash) bool) {
		var zero common.Hash
		dir := fmt.Sprintf("v1/trees/%s/epochs/%d", tree, epoch)
		type catalog struct {
			dir  string
			root common.Hash
		}
		var catalogs []catalog
		var preferred struct{ RootRef, RootIdentity common.Hash }
		raw, err := readObject(ctx, client, origin, dir+"/latest.json", catalogObjectLimit)
		if err == nil && json.Unmarshal(raw, &preferred) == nil {
			if !yield(preferred.RootRef, preferred.RootIdentity) {
				return
			}
			if preferred.RootIdentity != zero {
				catalogs = append(catalogs, catalog{"v1/root-evidence/" + preferred.RootIdentity.Hex(), preferred.RootIdentity})
			}
		}
		catalogs = append(catalogs, catalog{dir + "/roots", zero})
		for _, c := range catalogs {
			for ref := range catalogRefs(ctx, client, origin, c.dir, &pages) {
				if !yield(ref, c.root) {
					return
				}
			}
		}

	}
}

const catalogObjectLimit = 4096

// Read only digest-verified immutable pages. Failure in a catalog leaves the
// other discovery route available within the shared request budget.
func catalogRefs(ctx context.Context, client *http.Client, origin *url.URL, catalog string, pages *int) iter.Seq[common.Hash] {
	return func(yield func(common.Hash) bool) {
		if *pages == 0 {
			return
		}
		raw, err := readObject(ctx, client, origin, catalog+"/index.json", catalogObjectLimit)
		var head struct{ Page common.Hash }
		if err != nil || json.Unmarshal(raw, &head) != nil {
			return
		}
		for at := head.Page; at != (common.Hash{}) && *pages > 0; {
			*pages--
			raw, err = readObject(ctx, client, origin, catalog+"/pages/"+at.Hex()+".json", catalogObjectLimit)
			if err != nil || crypto.Keccak256Hash(raw) != at {
				return
			}
			var page struct{ RootRef, Previous common.Hash }
			if json.Unmarshal(raw, &page) != nil || !yield(page.RootRef) {
				return
			}
			at = page.Previous
		}
	}
}
