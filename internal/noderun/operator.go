package noderun

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/signing"
	"github.com/metisl2/metis/l1source"
	rolesigner "github.com/metisl2/metis/signer"
)

const OperatorConfigFile = "operator.json"

type OperatorConfig struct {
	L1References      string `json:",omitempty"`
	PublicKey         hexutil.Bytes
	KMSKeyARN         string `json:",omitempty"`
	KeystoreDirectory string `json:",omitempty"`
	PasswordFile      string `json:",omitempty"`
}

func signerFinalizedSource(paths []string, img *genesis.Image) (l1source.ArchivedFacts, error) {
	anchor := img.Anchor()
	source := l1source.ArchivedFacts{anchor.Finality: anchor}
	for _, path := range paths {
		hist, err := jsonfile.Read[l1source.History](path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		anchor, err = hist.Successor(img.SourceAuthority(), anchor)
		if err != nil {
			return nil, err
		}
		source[anchor.Finality] = anchor
	}
	return source, nil
}

func (s *service) openSigner(ctx context.Context, dir string, history []string, img *genesis.Image) (*rolesigner.Signer, error) {
	cfg, err := jsonfile.Read[OperatorConfig](filepath.Join(dir, OperatorConfigFile))
	if err != nil {
		return nil, err
	}
	resolve := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(dir, path)
	}
	var source rolesigner.FinalizedSource
	if cfg.L1References == "" {
		source, err = signerFinalizedSource(history, img)
	} else {
		var validator, sequencer l1source.Reference
		validator, sequencer, err = l1source.ReadReferences(resolve(cfg.L1References))
		source = sequencer
		if s.index == 0 {
			source = validator
		}
	}
	if err != nil {
		return nil, err
	}
	pub, err := crypto.DecompressPubkey(cfg.PublicKey)
	if err != nil {
		return nil, err
	}
	address := crypto.PubkeyToAddress(*pub)
	var backend signing.Backend
	if cfg.KMSKeyARN != "" {
		if cfg.KeystoreDirectory != "" || cfg.PasswordFile != "" {
			return nil, errors.New("operator configuration selects both KMS and Keystore")
		}
		backend, err = signing.OpenKMS(ctx, cfg.KMSKeyARN, address)
	} else {
		if cfg.KeystoreDirectory == "" || cfg.PasswordFile == "" {
			return nil, errors.New("operator Keystore requires directory and password file")
		}
		s.localKey, err = signing.OpenKeystore(resolve(cfg.KeystoreDirectory), resolve(cfg.PasswordFile), address)
		backend = s.localKey
	}
	if err != nil {
		return nil, err
	}
	return rolesigner.Open(filepath.Join(dir, "signer"), backend, pub, source)
}
