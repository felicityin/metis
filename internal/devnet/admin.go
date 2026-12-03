package devnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/internal/telemetry"
	"github.com/metisl2/metis/l1source"
	metisnode "github.com/metisl2/metis/node"
	"github.com/metisl2/metis/protocol"
	metisrpc "github.com/metisl2/metis/rpc"
)

func (s *service) serveAdmin(ctx context.Context, port int) (func(), error) {
	n := s.node
	closeRPC := func() {}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(os.Getpid())
	})
	if s.role != "" {
		mux.HandleFunc("GET /status", s.nodeStatus)
	}
	mux.HandleFunc("GET /public", s.publicStatus)
	metrics := s.metrics
	metrics.Registry.MustRegister(nodeCollector{s, metrics})
	mux.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	mux.Handle("POST /source", http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var history l1source.History
		if err := json.NewDecoder(r.Body).Decode(&history); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.node.StageHistory(&history); err != nil {
			if s.node.Halted() {
				s.host.Update(s.node.RouteAuthority())
			}
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(s.node.Head())
	})))
	mux.Handle("POST /prune/{from}/{to}", http.NewCrossOriginProtection().Handler(http.HandlerFunc(s.prune)))
	mux.HandleFunc("GET /background", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(s.host.BackgroundUsage()) })
	mux.HandleFunc("GET /head", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(n.Head())
	})
	mux.HandleFunc("GET /committed/{height}", s.committed)
	mux.HandleFunc("GET /archive/{height}", func(w http.ResponseWriter, r *http.Request) {
		height, err := strconv.ParseUint(r.PathValue("height"), 10, 64)
		if err != nil {
			http.Error(w, "invalid height", 400)
			return
		}
		s.mu.Lock()
		archive, err := n.ExportArchive(height)
		s.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		_ = json.NewEncoder(w).Encode(archive)
	})
	if s.pool != nil {
		n.ConfigureLogIndex(ctx, s.retention.Logs, s.retention.DisableLogs)
		rpc, err := metisrpc.NewServer(s.node.InstalledView, s.pool, wallClock{})
		if err != nil {
			return nil, err
		}
		closeRPC = rpc.Stop
		mux.Handle("POST /", metrics.ObserveHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.historyReaders.RLock()
			defer s.historyReaders.RUnlock()
			rpc.ServeHTTP(w, r)
		})))
	}
	// Bind CLI requests to the directory's peer identity when a local port is reused.
	s.mu.Lock()
	s.refreshHistoryRanges()
	s.mu.Unlock()
	local := http.NewServeMux()
	prefix := "/node/" + s.host.ID().String()
	local.Handle(prefix+"/", http.StripPrefix(prefix, mux))
	local.Handle("/node/", http.NotFoundHandler())
	local.Handle("/", mux)
	httpd := http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, Handler: local, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		closeRPC()
		return nil, err
	}

	go func() {
		if err := httpd.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			telemetry.Log(ctx, slog.LevelError, "admin server stopped unexpectedly")
		}
	}()
	return func() {
		shutdown, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		_ = httpd.Shutdown(shutdown)
		_ = httpd.Close()
		closeRPC()
	}, nil
}
func (s *service) publicStatus(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peers := 0
	if s.mesh != nil {
		peers = len(s.mesh.Transactions.ListPeers())
	}
	_ = json.NewEncoder(w).Encode(struct {
		publicEvidence
		ID   string
		Mesh int
	}{s.evidence, s.host.ID().String(), peers})
}

func (s *service) nodeStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	progress := s.progress
	if progress.State != safetyHalt && s.node.Halted() {
		progress = syncProgress{State: safetyHalt, Reason: consensus.ErrSafetyHalt.Error()}
	}
	if progress.State == "" {
		progress.State = waitingSource
	}
	_ = json.NewEncoder(w).Encode(struct {
		Role        string
		PeerID      peer.ID
		Head        protocol.Head
		L1Source    metisnode.SourceStatus
		Slot        uint64
		StateScheme string
		Retention   historySettings
		History     historyProgress
		Ranges      metisnode.HistoryRanges
		syncProgress
	}{s.role, s.host.ID(), s.node.Head(), s.node.SourceStatus(), s.node.Head().H, s.node.StateScheme(), s.retention, s.historyStatus, s.node.HistoryRanges(), progress})
}

func (s *service) committed(w http.ResponseWriter, r *http.Request) {
	height, err := strconv.ParseUint(r.PathValue("height"), 10, 64)
	if err != nil {
		http.Error(w, "invalid height", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if height > s.node.Head().H {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	head, err := s.node.Records().InstalledHeadAt(height)
	var record []byte
	if err == nil && height != 0 {
		record, err = s.node.Records().InstalledRecord(height)
	}
	s.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		Head   protocol.Head
		Record []byte
	}{head, record})
}
