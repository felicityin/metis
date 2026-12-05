package noderun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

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
	L1HistoryRetention string `json:",omitempty"`
	L1References       string `json:",omitempty"`
	PublicKey          hexutil.Bytes
	KMSKeyARN          string `json:",omitempty"`
	KeystoreDirectory  string `json:",omitempty"`
	PasswordFile       string `json:",omitempty"`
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
	source, err := s.configureL1Signer(cfg, resolve, history, img)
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
	operator, err := rolesigner.Open(filepath.Join(dir, "signer"), backend, pub, source)
	if err != nil {
		return nil, err
	}
	operator.SigningGuard = s.l1Archive.CheckActive
	return operator, nil
}

func (s *service) configureL1Signer(cfg OperatorConfig, resolve func(string) string, history []string, img *genesis.Image) (rolesigner.FinalizedSource, error) {
	s.l1Retention = l1source.DefaultRetention
	if cfg.L1HistoryRetention != "" {
		retention, err := time.ParseDuration(cfg.L1HistoryRetention)
		if err != nil || (retention != 0 && retention <= l1source.PublicationDelay) {
			return nil, errors.New("L1HistoryRetention must be 0 or a duration greater than 60s")
		}
		s.l1Retention = retention
	}
	s.l1Archive = s.node.OpenL1Archive()
	s.l1Wake = make(chan struct{}, 1)
	if cfg.L1References == "" {
		return signerFinalizedSource(history, img)
	}
	validator, sequencer, err := l1source.ReadReferences(resolve(cfg.L1References))
	if err != nil {
		return nil, err
	}
	primary, independent := validator, sequencer
	if s.index == 0 {
		primary, independent = sequencer, validator
	}
	s.collector = &l1source.Collector{
		Archive: s.l1Archive, Primary: primary, Independent: independent,
		Coverage: s.node.PublishedL1Coverage,
	}
	return independent, nil
}
