package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Recover from missing discovery metadata after the caller has replicated this
// root and all its dependencies. Mutable hint loss must not make a surviving
// private membership marker sufficient evidence of public discoverability.
func (s Store) repairCatalog(ctx context.Context, peer Store, dir string, ref common.Hash) error {
	return s.update(ctx, dir+"/index.json", func(raw []byte) ([]byte, error) {
		var head catalogHead
		edge := catalogPage{RootRef: ref}
		if raw != nil {
			if err := json.Unmarshal(raw, &head); err != nil {
				return nil, err
			}
			edge.Previous = &head.Page
		}
		for at := edge.Previous; at != nil; {
			page, err := s.recoverPage(ctx, peer, dir, *at)
			if err != nil {
				return nil, err
			}
			if page.RootRef == ref {
				return nil, nil
			}
			at = page.Previous
		}
		data, err := json.Marshal(edge)
		if err != nil {
			return nil, err
		}
		hash := crypto.Keccak256Hash(data)
		if err = s.Immutable(ctx, dir+"/pages/"+hash.Hex()+".json", data); err != nil {
			return nil, err
		}
		return json.Marshal(catalogHead{hash})
	})
}

func (s Store) recoverPage(ctx context.Context, peer Store, dir string, hash common.Hash) (catalogPage, error) {
	var page catalogPage
	key := dir + "/pages/" + hash.Hex() + ".json"
	data, _, err := s.read(ctx, key, metadataLimit)
	missing := code(err, "NoSuchKey", "NotFound")
	if missing {
		data, _, err = peer.read(ctx, key, metadataLimit)
	}
	if err != nil {
		return page, fmt.Errorf("recover catalog page %s: %w", hash, err)
	}
	if crypto.Keccak256Hash(data) != hash {
		return page, errors.New("catalog page digest mismatch")
	}
	if err = json.Unmarshal(data, &page); err != nil {
		return page, err
	}
	if missing {
		err = s.Immutable(ctx, key, data)
	}
	return page, err
}
