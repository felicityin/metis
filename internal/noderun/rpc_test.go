package noderun

import (
	"net"
	"syscall"
	"testing"
	"testing/synctest"

	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

// Model a descriptor shortage followed by one successful accept and shutdown.
type recoveringIPCListener struct {
	net.Listener
	conn     net.Conn
	attempts int
}

func (l *recoveringIPCListener) Accept() (net.Conn, error) {
	l.attempts++
	switch l.attempts {
	case 1:
		return nil, &net.OpError{Op: "accept", Net: "unix", Err: syscall.EMFILE}
	case 2:
		return l.conn, nil
	default:
		return nil, net.ErrClosed
	}
}

func TestIPCAcceptRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, remote := net.Pipe()
		defer func() { _ = conn.Close(); _ = remote.Close() }()
		ln := &recoveringIPCListener{conn: conn}
		srv := gethrpc.NewServer()
		defer srv.Stop()
		var endpoints rpcEndpoints
		endpoints.serveIPC(t.Context(), ln, srv)
		if ln.attempts != 3 {
			t.Fatalf("listener stopped after %d accepts", ln.attempts)
		}
		_ = remote.Close()
		endpoints.clients.Wait()
	})
}
