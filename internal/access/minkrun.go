package access

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/mink"
	_ "github.com/eomecon/mink/driver/clickhouse"
	_ "github.com/eomecon/mink/driver/mssql"
	_ "github.com/eomecon/mink/driver/mysql"
	_ "github.com/eomecon/mink/driver/pg"
	_ "github.com/eomecon/mink/driver/redis"
	_ "github.com/eomecon/mink/driver/sqlite"
	_ "github.com/eomecon/mink/driver/surrealdb"
	_ "github.com/eomecon/mink/driver/trino"
)

// minkDialFunc dials the real database through an access SSH gateway.
type minkDialFunc func(ctx context.Context, addr string) (net.Conn, func(), error)

// minkRun is one open mink connection for a DB target. When the target uses an
// access gateway, relay forwards local TCP connections through the gateway so
// mink's TLS verification still sees the real host name.
type minkRun struct {
	target Target
	conn   *mink.Conn
	relay  *minkRelay
}

// openMinkRun assembles the mink.Spec for a DB target and opens one
// connection. dial is non-nil only when the target has a gateway_key.
func openMinkRun(ctx context.Context, target Target, username, password string, dial minkDialFunc, timeout time.Duration) (*minkRun, error) {
	run := &minkRun{target: target}
	dialAddr := ""
	if dial != nil {
		relay, err := startMinkRelay(dial, targetAddress(target), timeout)
		if err != nil {
			return nil, err
		}
		run.relay = relay
		dialAddr = relay.Addr()
	}
	spec := minkSpec(target, username, password, dialAddr)
	conn, err := mink.Open(ctx, spec)
	if err != nil {
		run.closeRelay()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrConnectFailed) || errors.Is(err, ErrSecretUnavailable) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", ErrConnectFailed, sanitizeDBConnectError(err))
	}
	run.conn = conn
	return run, nil
}

// minkSpec maps an access DB target onto a mink connection spec.
func minkSpec(target Target, username, password, dialAddr string) mink.Spec {
	engine := normalizeDBEngine(target.Engine)
	spec := mink.Spec{
		Driver:   engine,
		Host:     strings.TrimSpace(target.Address),
		Port:     target.Port,
		Username: username,
		Password: password,
		Database: target.Database,
		TLS:      dbTLSMode(target),
		TLSName:  strings.TrimSpace(target.TLSName),
		DialAddr: dialAddr,
	}
	if engine == EngineSQLite {
		spec.Path = target.Database
		spec.Host = ""
		spec.Port = 0
		spec.Database = ""
		spec.TLS = "disable"
		spec.TLSName = ""
	}
	return spec
}

func (r *minkRun) Close() {
	if r == nil {
		return
	}
	if r.conn != nil {
		_ = r.conn.Close()
		r.conn = nil
	}
	r.closeRelay()
}

func (r *minkRun) closeRelay() {
	if r.relay != nil {
		r.relay.Close()
		r.relay = nil
	}
}

// query runs one statement and maps mink's batch onto DBResult. A context
// cancellation is returned as ctx.Err() so the service reports a timeout.
func (r *minkRun) query(ctx context.Context, query string, limits dbResultLimits) (DBResult, error) {
	engine := normalizeDBEngine(r.target.Engine)
	stop := context.AfterFunc(ctx, func() {
		if r.conn != nil {
			_ = r.conn.Close()
		}
	})
	defer stop()
	batch, err := r.conn.Exec(ctx, []mink.Stmt{{SQL: query}}, mink.Opts{Preview: limits.MaxRows})
	if err != nil {
		if ctx.Err() != nil {
			return DBResult{Engine: engine}, ctx.Err()
		}
		return DBResult{Engine: engine}, fmt.Errorf("%w: %s", ErrExecFailed, err.Error())
	}
	return minkBatchToDBResult(engine, batch, limits)
}

// minkBatchToDBResult maps the first statement result of a batch onto the
// access DBResult contract (row count is the total rows produced, Truncated
// reports that fewer rows were returned, affected reports CommandTag "OK").
func minkBatchToDBResult(engine string, batch mink.Batch, limits dbResultLimits) (DBResult, error) {
	res := DBResult{Engine: engine}
	if len(batch.Results) == 0 {
		return res, nil
	}
	r := batch.Results[0]
	if r.Error != nil {
		msg := r.Error.Message
		if msg == "" {
			msg = "执行失败"
		}
		return DBResult{Engine: engine}, fmt.Errorf("%w: %s", ErrExecFailed, msg)
	}
	switch r.Outcome {
	case mink.OutcomeRows:
		res.Columns = make([]string, len(r.Cols))
		for i, col := range r.Cols {
			if len(col) > 0 {
				res.Columns[i] = col[0]
			}
		}
		res.RowCount = int(r.Count)
		total := 0
		for _, row := range r.Rows {
			rowBytes := 0
			for _, cell := range row {
				s, ok := cell.(string)
				if !ok {
					if cell != nil {
						rowBytes += 16
					}
					continue
				}
				if limits.MaxCellBytes > 0 && len(s) > limits.MaxCellBytes {
					return DBResult{Engine: engine}, fmt.Errorf("%w: 单字段超过上限", ErrExecFailed)
				}
				rowBytes += len(s)
			}
			if limits.MaxBytes > 0 && total+rowBytes > limits.MaxBytes {
				res.Truncated = true
				break
			}
			total += rowBytes
			out := make([]any, len(row))
			copy(out, row)
			res.Rows = append(res.Rows, out)
		}
		if int(r.Count) > len(res.Rows) {
			res.Truncated = true
		}
	case mink.OutcomeAffected:
		res.AffectedRows = r.Count
		res.CommandTag = "OK"
	default:
		return DBResult{Engine: engine}, fmt.Errorf("%w: 未知的执行结果 %s", ErrExecFailed, r.Outcome)
	}
	return res, nil
}

// minkRelay listens on a local loopback port and forwards every connection
// through the access SSH gateway to the real target address.
type minkRelay struct {
	ln        net.Listener
	target    string
	timeout   time.Duration
	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
	acceptWG  sync.WaitGroup
	forwardWG sync.WaitGroup
}

func startMinkRelay(dial minkDialFunc, targetAddr string, timeout time.Duration) (*minkRelay, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("%w: 无法建立本地转发端口", ErrConnectFailed)
	}
	r := &minkRelay{ln: ln, target: targetAddr, timeout: timeout, conns: map[net.Conn]struct{}{}}
	r.acceptWG.Add(1)
	go r.acceptLoop(dial)
	return r, nil
}

func (r *minkRelay) Addr() string {
	return r.ln.Addr().String()
}

func (r *minkRelay) acceptLoop(dial minkDialFunc) {
	defer r.acceptWG.Done()
	for {
		local, err := r.ln.Accept()
		if err != nil {
			return
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			_ = local.Close()
			return
		}
		r.conns[local] = struct{}{}
		r.mu.Unlock()
		r.forwardWG.Add(1)
		go func() {
			defer r.forwardWG.Done()
			r.forward(dial, local)
		}()
	}
}

func (r *minkRelay) forward(dial minkDialFunc, local net.Conn) {
	defer func() {
		r.mu.Lock()
		delete(r.conns, local)
		r.mu.Unlock()
		_ = local.Close()
	}()
	timeout := r.timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	remote, cleanup, err := dial(ctx, r.target)
	cancel()
	if err != nil {
		return
	}
	defer cleanup()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(remote, local)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(local, remote)
		done <- struct{}{}
	}()
	<-done
}

// Close stops accepting connections and closes active ones. Connections
// already dialing finish on their own timeout.
func (r *minkRelay) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	conns := make([]net.Conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	_ = r.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
	r.acceptWG.Wait()
	done := make(chan struct{})
	go func() {
		r.forwardWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}
