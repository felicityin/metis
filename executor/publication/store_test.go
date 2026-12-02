package publication

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/cockroachdb/pebble/v2"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/executor/imt"
	"github.com/metisl2/metis/executor/indexer"
)

// The server processes the request but the client loses the successful response.
type dropCatalogAck struct {
	path    string
	dropped bool
}

func (f *dropCatalogAck) Do(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultClient.Do(r)
	if err == nil && !f.dropped && r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, f.path) && res.StatusCode == http.StatusOK {
		f.dropped = true
		_ = res.Body.Close()
		return nil, errors.New("injected lost acknowledgment")
	}
	return res, err
}

// Uses an isolated acceptance bucket. An empty endpoint skips the external fixture.
func TestS3ConditionalDiscovery(t *testing.T) {
	endpoint := os.Getenv("M7_ORIGIN")
	if endpoint == "" {
		t.Skip("requires S3 acceptance origin")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint = aws.String(endpoint); o.UsePathStyle = true }), os.Getenv("M7_BUCKET")}
	var tree common.Hash
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	tree = crypto.Keccak256Hash(crypto.FromECDSAPub(&key.PublicKey))
	obj := "test/" + tree.Hex()
	if err = s.Immutable(ctx, obj, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err = s.Immutable(ctx, obj, []byte("other")); err == nil {
		t.Fatal("immutable overwrite accepted")
	}
	b, etag, err := s.read(ctx, obj, 5)
	if err != nil || !bytes.Equal(b, []byte("first")) {
		t.Fatal("object changed", err)
	}
	if err = s.put(ctx, obj, []byte("second"), etag, false); err != nil {
		t.Fatal(err)
	}
	if err = s.put(ctx, obj, []byte("third"), etag, false); !code(err, "PreconditionFailed", "ConditionalRequestConflict") {
		t.Fatal("stale CAS accepted", err)
	}
	// Lose an acknowledged catalog CAS, then restart using the exact RootRef.
	fault := &dropCatalogAck{path: "/roots/index.json"}
	transient := s
	transient.Client = s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		o.HTTPClient = fault
		o.RetryMaxAttempts = 1
	})
	h := crypto.Keccak256Hash(tree[:])
	uncertain := Manifest{Tree: h, Count: 1, RootIdentity: h, RootRef: h}
	if err = transient.Discover(ctx, uncertain); err == nil || !fault.dropped {
		t.Fatal("expected lost catalog acknowledgment", err)
	}
	if err = s.Discover(ctx, uncertain); err != nil {
		t.Fatal(err)
	}
	uDir := "v1/trees/" + h.Hex() + "/epochs/0/roots"
	rawHead, _, err := s.read(ctx, uDir+"/index.json", metadataLimit)
	var recovered catalogHead
	if err != nil || json.Unmarshal(rawHead, &recovered) != nil {
		t.Fatal("missing recovered head", err)
	}
	rawPage, _, err := s.read(ctx, uDir+"/pages/"+recovered.Page.Hex()+".json", metadataLimit)
	var pageAfterRetry catalogPage
	if err != nil || crypto.Keccak256Hash(rawPage) != recovered.Page || json.Unmarshal(rawPage, &pageAfterRetry) != nil || pageAfterRetry.RootRef != h || pageAfterRetry.Previous != nil {
		t.Fatal("retry failed to recover the single public append", err)
	}
	const n = 5
	var wg sync.WaitGroup
	m := make([]Manifest, n)
	for i := range n {
		h := crypto.Keccak256Hash([]byte{byte(i)})
		m[i] = Manifest{Tree: tree, Count: uint64(i + 1), RootIdentity: h, RootRef: h}
		wg.Go(func() {
			if err := s.Discover(ctx, m[i]); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	if err = s.Discover(ctx, m[0]); err != nil {
		t.Fatal(err)
	}
	dir := "v1/trees/" + tree.Hex() + "/epochs/0"
	var latest Manifest
	raw, _, err := s.read(ctx, dir+"/latest.json", metadataLimit)
	if err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &latest) != nil || latest != m[n-1] {
		t.Fatal("latest regressed")
	}
	var head catalogHead
	raw, _, err = s.read(ctx, dir+"/roots/index.json", metadataLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &head); err != nil {
		t.Fatal(err)
	}
	seen := map[common.Hash]bool{}
	page := &head.Page
	for page != nil {
		raw, _, err = s.read(ctx, dir+"/roots/pages/"+page.Hex()+".json", metadataLimit)
		if err != nil {
			t.Fatal(err)
		}
		if crypto.Keccak256Hash(raw) != *page {
			t.Fatal("wrong catalog page")
		}
		var p catalogPage
		if err = json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if seen[p.RootRef] {
			t.Fatal("duplicate root reference")
		}
		seen[p.RootRef] = true
		page = p.Previous
	}
	for _, entry := range m {
		if !seen[entry.RootRef] {
			t.Fatal("lost catalog append")
		}
	}
}

// A synthetic authority exercises irreversible retirement, which the fresh
// deployment cannot issue. Object visibility comes from two actual S3 servers.
func TestS3FrozenRouteReconciliation(t *testing.T) {
	origin, mirror := os.Getenv("M7_ORIGIN"), os.Getenv("M7_MIRROR")
	if origin == "" || mirror == "" {
		t.Skip("requires both S3 origins")
	}
	ctx := t.Context()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stores [2]Store
	for i, ep := range []string{origin, mirror} {
		stores[i] = Store{Bucket: os.Getenv("M7_BUCKET"), Client: s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true; o.BaseEndpoint = aws.String(ep) })}
	}
	db, err := pebble.Open(t.TempDir(), &pebble.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	seed := crypto.Keccak256Hash(crypto.FromECDSAPub(&key.PublicKey))
	tasks := make([]Task, 5)
	raw := func(m Manifest) []byte {
		return bytes.Join([][]byte{m.RootIdentity[:], m.Profile[:], m.Evidence[:]}, nil)
	}
	now := time.Now()
	for i := range tasks {
		tree := crypto.Keccak256Hash(seed[:], []byte{byte(i)})
		m := Manifest{Tree: tree, RootIdentity: tree, Profile: seed, Evidence: tree, Count: 1}
		m.RootRef = tagged("ROOT_REF", raw(m))
		tasks[i] = Task{Manifest: m, Stage: "verified", FinalEpoch: true}
		if err = Observe(db, tasks[i], now, 0); err != nil {
			t.Fatal(err)
		}
	}
	// The second PUT lost its response after the mirror made the reference public.
	m := tasks[1].Manifest
	refKey := func(m Manifest) string { return "v1/rootrefs/" + m.RootRef.Hex() + ".bin" }
	if err = stores[1].Immutable(ctx, refKey(m), raw(m)); err != nil {
		t.Fatal(err)
	}
	// Loss of a formerly public object and an index cannot erase the original membership marker.
	orphan := tasks[4].Manifest
	if err = stores[0].Immutable(ctx, catalogDirs(orphan)[0]+"/members/"+orphan.RootRef.Hex(), orphan.RootRef[:]); err != nil {
		t.Fatal(err)
	}
	// An earlier unresolved write of the third reference might still commit.
	if err = db.Set(stageVisibilityKey(tasks[2].Manifest), []byte("attempt"), pebble.Sync); err != nil {
		t.Fatal(err)
	}
	if err = db.Set(StagedEpochsKey(seed), binary.BigEndian.AppendUint64(nil, 3), pebble.Sync); err != nil {
		t.Fatal(err)
	}
	usable := false
	pub := func(ctx context.Context, t Task) error {
		m := t.Manifest
		check := func(context.Context, FrozenEvidence) (*Retirement, error) {
			if t == tasks[3] {
				if !usable {
					return nil, errors.New("verifier temporary rejection")
				}
				return nil, nil
			}
			return &Retirement{RootRef: m.RootRef, Reason: "fixture irreversible revocation", FinalizedBlock: seed, Proof: []byte("authenticated test fixture")}, nil
		}
		return publishReference(ctx, FrozenEvidence{Manifest: m, Root: seed[:]}, raw(m), db, stores, false, check)
	}
	if err = Drain(ctx, db, now, pub); err == nil || !strings.Contains(err.Error(), "unresolved earlier") || !strings.Contains(err.Error(), "temporary rejection") {
		t.Fatal(err)
	}
	ended, ok, err := taskValue[retiredTask](db, supersededKey(tasks[0]))
	if err != nil || !ok || ended.Task != tasks[0] || len(ended.Retirement.Proof) == 0 {
		t.Fatal(ended, err)
	}
	for _, i := range []int{0, 2, 3} {
		if _, done, err := taskValue[Task](db, completedKey(tasks[i])); err != nil || done {
			t.Fatal("false completion", i, err)
		}
	}
	for _, s := range stores {
		data, _, err := s.read(ctx, refKey(m), 96)
		if err != nil || !bytes.Equal(data, raw(m)) {
			t.Fatal("missing historical replica", err)
		}
		dir := catalogDirs(m)[1]
		present, err := s.catalogContains(ctx, dir, m.RootRef)
		if err != nil || !present {
			t.Fatal("lost public history", err)
		}
		if _, _, err = s.read(ctx, strings.TrimSuffix(dir, "/roots")+"/latest.json", metadataLimit); !code(err, "NoSuchKey", "NotFound") {
			t.Fatal("ineligible RootRef promoted", err)
		}
	}
	for _, s := range stores {
		visible, err := s.catalogContains(ctx, catalogDirs(orphan)[0], orphan.RootRef)
		if err != nil || !visible {
			t.Fatal("orphaned historical catalog was not repaired", err)
		}
	}
	cursor, close, err := db.Get(StagedEpochsKey(seed))
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint64(cursor) != tasks[0].Manifest.Epoch {
		t.Fatal("missing final epoch was skipped")
	}
	_ = close.Close()
	usable = true
	if err = Drain(ctx, db, now, pub); err == nil || !strings.Contains(err.Error(), "unresolved earlier") {
		t.Fatal(err)
	}
	if _, done, err := taskValue[Task](db, completedKey(tasks[3])); err != nil || !done {
		t.Fatal("temporary denial became permanent", err)
	}
	if err = Observe(db, tasks[0], now, 0); err != nil {
		t.Fatal(err)
	}
	if _, active, err := taskValue[Task](db, jobKey(tasks[0])); err != nil || active {
		t.Fatal("revived retired job", err)
	}
}

// The frozen verifier can reject an internally consistent stage. Its record key
// must still be available for the genuine Accepted record on each replica.
func TestS3RejectedStageLeavesAcceptedKeyAvailable(t *testing.T) {
	work := os.Getenv("METIS_EXECUTOR_ARCHIVE")
	if work == "" || os.Getenv("M7_ORIGIN") == "" || os.Getenv("M7_MIRROR") == "" {
		t.Skip("requires an indexed bridge archive and two S3 stores")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(work, "executor-db"))); err != nil {
		t.Fatal(err)
	}
	idx, err := indexer.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	db, err := pebble.Open(t.TempDir(), &pebble.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cfg, err := config.LoadDefaultConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var stores [2]Store
	for i, env := range []string{"M7_ORIGIN", "M7_MIRROR"} {
		stores[i] = Store{Bucket: os.Getenv("M7_BUCKET"), Client: s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true; o.BaseEndpoint = aws.String(os.Getenv(env)) })}
	}
	var m Manifest
	raw, err := os.ReadFile(filepath.Join(work, "static-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(work, "static-stage")
	evidence, err := os.ReadFile(filepath.Join(stage, "v1/root-evidence", m.RootIdentity.Hex(), m.Evidence.Hex()+".bin"))
	if err != nil {
		t.Fatal(err)
	}
	recordKey := "v1/accepted/" + common.Hash(evidence[32:64]).Hex() + "/record.bin"
	deny := errors.New("frozen Accepted binding rejected")
	err = Publish(t.Context(), idx, binary.BigEndian.Uint64(evidence[24:32]), stage, m, db, stores, false, func(context.Context, FrozenEvidence) (*Retirement, error) { return nil, deny })
	if !errors.Is(err, deny) {
		t.Fatal(err)
	}
	messageKey := fmt.Sprintf("v1/trees/%s/epochs/%d/messages/0", m.Tree, m.Epoch)
	tileKey, err := (imt.Tile{Width: uint16(min(m.Count, imt.TileCapacity))}).Path(imt.TileSpace{Profile: m.Profile, Tree: m.Tree, Epoch: m.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	missing := func(keys ...string) {
		t.Helper()
		for _, store := range stores {
			for _, key := range keys {
				if _, _, err := store.read(t.Context(), key, metadataLimit); !code(err, "NoSuchKey", "NotFound") {
					t.Fatalf("unexpected object %s on denied publication: %v", key, err)
				}
			}
		}
	}
	missing(recordKey, messageKey, tileKey)
	it, err := db.NewIter(nil)
	if err != nil {
		t.Fatal(err)
	}
	if it.First() {
		t.Errorf("unverified stage changed publication ledger: %s", it.Key())
	}
	if err = errors.Join(it.Error(), it.Close()); err != nil {
		t.Fatal(err)
	}
	// Lose the route after both replicas receive the authenticated dependencies.
	refKey := fmt.Sprintf("v1/rootrefs/%s.bin", m.RootRef)
	checks := 0
	err = Publish(t.Context(), idx, binary.BigEndian.Uint64(evidence[24:32]), stage, m, db, stores, false, func(context.Context, FrozenEvidence) (*Retirement, error) {
		checks++
		if checks == 1 {
			return nil, nil
		}
		for _, store := range stores {
			for _, key := range []string{recordKey, messageKey, tileKey} {
				if _, _, err := store.read(t.Context(), key, 1<<20); err != nil {
					t.Fatalf("final recheck preceded dependency %s: %v", key, err)
				}
			}
		}
		return nil, deny
	})
	if !errors.Is(err, deny) || checks != 2 {
		t.Fatalf("final route recheck: calls=%d err=%v", checks, err)
	}
	missing(refKey, catalogDirs(m)[0]+"/index.json", catalogDirs(m)[1]+"/index.json")
}
