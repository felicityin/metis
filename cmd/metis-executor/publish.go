package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/cockroachdb/pebble/v2"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/executor/indexer"
	"github.com/metisl2/metis/executor/publication"
)

type replicas struct {
	Region             string
	Endpoints, Buckets [2]string
}

func (r replicas) open(ctx context.Context, db string) ([2]publication.Store, *pebble.DB, error) {
	var stores [2]publication.Store
	if r.Buckets[0] == "" || r.Buckets[1] == "" || (r.Endpoints[0] == r.Endpoints[1] && r.Buckets[0] == r.Buckets[1]) {
		return stores, nil, errors.New("provide distinct origin and mirror buckets or endpoints")
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(r.Region))
	if err != nil {
		return stores, nil, err
	}
	for i := range stores {
		stores[i] = publication.Store{Bucket: r.Buckets[i], Client: s3.NewFromConfig(cfg, func(o *s3.Options) {
			o.UsePathStyle = true
			if r.Endpoints[i] != "" {
				o.BaseEndpoint = aws.String(r.Endpoints[i])
			}
		})}
	}
	ledger, err := pebble.Open(filepath.Clean(db)+".publication", &pebble.Options{})
	if err != nil {
		return stores, nil, err
	}
	targets, _ := json.Marshal([2][2]string{{r.Endpoints[0], r.Buckets[0]}, {r.Endpoints[1], r.Buckets[1]}})
	b, c, err := ledger.Get([]byte("stores"))
	if errors.Is(err, pebble.ErrNotFound) {
		err = ledger.Set([]byte("stores"), targets, pebble.Sync)
	} else if err == nil {
		match := bytes.Equal(b, targets)
		_ = c.Close()
		if !match {
			err = errors.New("publication ledger belongs to different stores")
		}
	}
	if err != nil {
		_ = ledger.Close()
		return stores, nil, err
	}
	return stores, ledger, nil
}

func publishCommand() *cobra.Command {
	var db, stage, manifest, region, work, network, contracts string
	var urls, buckets [2]string
	var height uint64
	var repair bool
	cmd := &cobra.Command{Use: "publish", Short: "Publish an indexed Outbox and verified finality bundle", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		m, err := jsonfile.Read[publication.Manifest](manifest)
		if err != nil {
			return err
		}
		idx, err := indexer.Open(db)
		if err != nil {
			return err
		}
		defer func() { _ = idx.Close() }()
		stores, ledger, err := (replicas{region, urls, buckets}).open(cmd.Context(), db)
		if err != nil {
			return err
		}
		defer func() { _ = ledger.Close() }()
		if work == "" {
			work = filepath.Dir(manifest)
		}
		image, err := genesis.BuildApproved(network, contracts)
		if err != nil {
			return err
		}
		t := publication.Task{Manifest: m, Stage: stage, Height: height}
		return publication.RunTask(cmd.Context(), ledger, t, func(ctx context.Context, t publication.Task) error {
			return publication.Publish(ctx, idx, t.Height, t.Stage, t.Manifest, ledger, stores, repair, frozenRoute(work, image))
		})

	}}
	f := cmd.Flags()
	f.StringVar(&work, "work", "", "Approved settlement deployment and Accepted evidence directory (defaults to manifest directory)")
	f.StringVar(&network, "network", "", "approved Genesis network directory")
	f.StringVar(&contracts, "contracts", "contracts/out", "Approved Genesis contract artifacts")
	f.BoolVar(&repair, "repair", false, "Reconcile every exact dependency of this historical root on both stores")
	f.StringVar(&db, "db", "", "Executor index directory")
	f.Uint64Var(&height, "height", 0, "Indexed Accepted height")
	f.StringVar(&region, "region", "us-east-1", "S3 region")
	f.StringVar(&stage, "stage", "", "Verified authentication object directory")
	f.StringVar(&manifest, "manifest", "", "Frozen RootRef manifest")
	for i, name := range []string{"origin", "mirror"} {
		f.StringVar(&urls[i], name, "", "S3 endpoint")
		f.StringVar(&buckets[i], name+"-bucket", "", "S3 bucket")
	}
	for _, name := range []string{"db", "height", "stage", "manifest", "network", "origin-bucket", "mirror-bucket"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
