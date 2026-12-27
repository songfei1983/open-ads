// Package valkey contains the connection-reusing RESP client for the DSP.
package valkey

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client is a minimal, connection-reusing RESP client.
type Client struct {
	Address  string
	Username string
	Password string
	TLS      bool
	Timeout  time.Duration
	// ObserveStage receives concurrent measurements without command arguments.
	ObserveStage func(string, time.Duration, error)

	mu      sync.Mutex
	idle    []*pooledConnection
	closed  bool
	dialing chan struct{}
}

type pooledConnection struct {
	net.Conn
	reader *bufio.Reader
}

const maxIdleConnections = 16

// Bound DNS, TCP/TLS and AUTH work when a wave of timeouts drains the pool.
const maxColdConnections = 4

func (c *Client) observe(stage string, start time.Time, err error) {
	if c.ObserveStage != nil {
		c.ObserveStage(stage, time.Since(start), err)
	}
}

// Do sends one command and returns the decoded reply.
func (c *Client) Do(ctx context.Context, args ...string) (any, error) {
	if len(args) > 0 {
		var finish func()
		ctx, finish = telemetry.Valkey(ctx, args[0])
		defer finish()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(args) == 0 || c.Address == "" {
		return nil, errors.New("valkey address and command are required")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	conn, err := c.takeIdle()
	if err != nil {
		return nil, err
	}
	if conn == nil {
		waitCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		var cold bool
		conn, cold, err = c.acquire(waitCtx, timeout)
		if err != nil {
			return nil, err
		}
		if cold {
			defer func() { <-c.dialing }()
		}
	}
	return c.exchange(ctx, conn, deadline, args)
}

func (c *Client) exchange(ctx context.Context, conn *pooledConnection, deadline time.Time, args []string) (any, error) {
	reusable := true
	defer func() {
		if reusable {
			c.release(conn)
		} else {
			conn.discard()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if requestDeadline, ok := ctx.Deadline(); ok && requestDeadline.Before(deadline) {
		deadline = requestDeadline
	}
	reusable = false
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set valkey deadline: %w", err)
	}
	stopCancellation := context.AfterFunc(ctx, func() {
		if err := conn.SetDeadline(time.Now()); err != nil {
			slog.Debug("interrupt valkey command", "error", err)
		}
	})
	defer func() {
		// A cancellation callback that already started still owns the connection.
		if !stopCancellation() {
			reusable = false
		}
	}()
	reader := conn.reader
	start := time.Now()
	err := writeCommand(conn, args)
	c.observe("write", start, err)
	if err != nil {
		return nil, err
	}
	start = time.Now()
	value, err := readValue(reader)
	c.observe("read", start, err)
	if err != nil {
		return nil, err
	}
	reusable = true
	return value, nil
}

// connectFor decouples pool setup from short bid deadlines. Only connection
// setup and AUTH may outlive the caller. The unbuffered handoff transfers
// the dial permit to Do on success. No application command is ever retried.
func (c *Client) connectFor(wait context.Context, timeout time.Duration) (*pooledConnection, error) {
	type result struct {
		conn *pooledConnection
		err  error
	}
	ready := make(chan result)
	go func() {
		conn, err := c.connect(context.WithoutCancel(wait), timeout)
		select {
		case ready <- result{conn, err}:
			if err == nil {
				return
			}
		case <-wait.Done():
			if conn != nil {
				c.release(conn)
			}
		}
		<-c.dialing
	}()
	select {
	case r := <-ready:
		return r.conn, r.err
	case <-wait.Done():
		return nil, wait.Err()
	}
}

func (c *Client) connect(parent context.Context, timeout time.Duration) (*pooledConnection, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	conn, err := c.dial(ctx, timeout)
	if err != nil {
		return nil, err
	}
	if c.Password == "" && c.Username == "" {
		return conn, nil
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		conn.discard()
		return nil, err
	}
	auth := []string{"AUTH", c.Username, c.Password}
	if c.Username == "" {
		auth = []string{"AUTH", c.Password}
	}
	if err := writeCommand(conn, auth); err != nil {
		conn.discard()
		return nil, err
	}
	if reply, err := readValue(conn.reader); err != nil || reply != "OK" {
		if err == nil {
			err = errors.New("unexpected AUTH reply")
		}
		conn.discard()
		return nil, fmt.Errorf("authenticate to valkey: %w", err)
	}
	return conn, nil
}

func (c *Client) takeIdle() (*pooledConnection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("valkey client is closed")
	}
	if c.dialing == nil {
		c.dialing = make(chan struct{}, maxColdConnections)
	}
	if n := len(c.idle); n > 0 {
		conn := c.idle[n-1]
		c.idle[n-1] = nil
		c.idle = c.idle[:n-1]
		return conn, nil
	}
	return nil, nil
}

func (c *Client) dial(ctx context.Context, timeout time.Duration) (*pooledConnection, error) {
	dialer := net.Dialer{Timeout: timeout}
	var conn net.Conn
	var err error
	if c.TLS {
		host, _, splitErr := net.SplitHostPort(c.Address)
		if splitErr != nil {
			return nil, fmt.Errorf("split valkey address: %w", splitErr)
		}
		tlsDialer := tls.Dialer{NetDialer: &dialer, Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", c.Address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", c.Address)
	}
	if err != nil {
		return nil, fmt.Errorf("connect to valkey: %w", err)
	}
	return &pooledConnection{Conn: conn, reader: bufio.NewReader(conn)}, nil
}

func (c *Client) release(conn *pooledConnection) {
	c.mu.Lock()
	if c.closed || len(c.idle) >= maxIdleConnections {
		c.mu.Unlock()
		conn.discard()
		return
	}
	c.idle = append(c.idle, conn)
	c.mu.Unlock()
}

// Close drops every idle connection.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	idle := c.idle
	c.idle = nil
	c.mu.Unlock()
	for _, conn := range idle {
		conn.discard()
	}
	return nil
}

func writeCommand(w io.Writer, args []string) error {
	var b strings.Builder
	b.WriteByte('*')
	b.WriteString(strconv.Itoa(len(args)))
	b.WriteString("\r\n")
	for _, arg := range args {
		b.WriteByte('$')
		b.WriteString(strconv.Itoa(len(arg)))
		b.WriteString("\r\n")
		b.WriteString(arg)
		b.WriteString("\r\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write valkey command: %w", err)
	}
	return nil
}

func readValue(r *bufio.Reader) (any, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("read valkey response: %w", err)
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read valkey response line: %w", err)
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	switch prefix {
	case '+':
		return line, nil
	case '-':
		return nil, errors.New(line)
	case ':':
		return strconv.ParseInt(line, 10, 64)
	case '$':
		return readBulk(r, line)
	case '*':
		size, err := strconv.Atoi(line)
		if err != nil || size < 0 || size > 1<<16 {
			return nil, errors.New("invalid valkey array length")
		}
		values := make([]any, size)
		for i := range values {
			values[i], err = readValue(r)
			if err != nil {
				return nil, err
			}
		}
		return values, nil
	default:
		return nil, fmt.Errorf("unsupported valkey response prefix %q", prefix)
	}
}

// acquire returns whether the caller owns a cold-connection permit. Keep that
// permit through the first command so queued requests can reuse the socket.
func (c *Client) acquire(waitCtx context.Context, timeout time.Duration) (*pooledConnection, bool, error) {
	start := time.Now()
	select {
	case c.dialing <- struct{}{}:
		c.observe("wait", start, nil)
	case <-waitCtx.Done():
		c.observe("wait", start, waitCtx.Err())
		return nil, false, waitCtx.Err()
	}
	// Another caller may have returned a socket while we waited.
	conn, err := c.takeIdle()
	if err == nil && conn == nil {
		err = waitCtx.Err()
	}
	if err != nil {
		<-c.dialing
		return nil, false, err
	}

	if conn != nil {
		<-c.dialing
		return conn, false, nil
	}
	start = time.Now()
	conn, err = c.connectFor(waitCtx, timeout)
	c.observe("connect", start, err)
	return conn, err == nil, err
}

func (conn *pooledConnection) discard() {
	if err := conn.Close(); err != nil {
		slog.Debug("close valkey connection", "error", err)
	}
}

func readBulk(r *bufio.Reader, line string) (any, error) {
	size, err := strconv.Atoi(line)
	if err != nil {
		return nil, fmt.Errorf("invalid valkey bulk length: %w", err)
	}
	if size < 0 {
		return nil, nil
	}
	if size > 64<<20 {
		return nil, errors.New("valkey response exceeds size limit")
	}
	data := make([]byte, size+2)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, fmt.Errorf("read valkey bulk response: %w", err)
	}
	return string(data[:size]), nil
}
