package valkey

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientReusesAuthenticatedConnectionAndDiscardsFailedConnection(t *testing.T) {
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, listener)

	received := make(chan any, 5)
	done := make(chan struct{})
	go serveReuse(t, listener, received, done)

	client := &Client{Address: listener.Addr().String(), Password: "synthetic", Timeout: time.Second}
	defer checkClose(t, client)
	stages := map[string]int{}
	client.ObserveStage = func(stage string, _ time.Duration, err error) {
		stages[stage]++
		if err != nil {
			stages[stage+"_err"]++
		}
	}
	for _, command := range []string{"PING", "EVAL", "PING"} {
		result, err := client.Do(t.Context(), command)
		if command == "EVAL" {
			if err == nil {
				t.Fatal("expected command with a lost reply to fail")
			}
		} else if err != nil || result != "OK" {
			t.Fatalf("Do(%s) = %v, %v", command, result, err)
		}
	}
	<-done
	for stage, want := range map[string]int{"wait": 2, "connect": 2, "write": 3, "read": 3, "read_err": 1} {
		if stages[stage] != want {
			t.Errorf("stage %s got %d want %d", stage, stages[stage], want)
		}
	}
	close(received)
	for _, want := range []string{"AUTH", "PING", "EVAL", "AUTH", "PING"} {
		value := <-received
		args, ok := value.([]any)
		if !ok || len(args) == 0 || args[0] != want {
			t.Fatalf("wire command = %v, want %s", value, want)
		}
	}
}

func TestColdConnectionBurstReusesAuthenticatedSockets(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, ln)
	c := &Client{Address: ln.Addr().String(), Password: "synthetic", Timeout: 2 * time.Second}
	defer checkClose(t, c)
	// Pause all in-flight AUTH replies to reproduce a cold pool after timeouts.
	ready := make(chan struct{}, maxColdConnections)
	release := make(chan struct{})
	var opened atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			opened.Add(1)
			go serveBurst(t, conn, ready, release)
		}
	}()
	const burst = 32
	done := sendPings(t.Context(), c, burst)
	for range maxColdConnections {
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Fatal("cold callers stalled")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Do(ctx, "PING"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("queued deadline: %v", err)
	}
	if got := opened.Load(); got != maxColdConnections {
		t.Errorf("concurrent handshakes=%d", got)
	}
	close(release)
	for range burst {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if len(c.dialing) != 0 {
		t.Fatalf("connections=%d pending=%d", opened.Load(), len(c.dialing))
	}
	if opened.Load() > maxIdleConnections {
		t.Fatalf("burst did not reuse sockets: %d", opened.Load())
	}
}

// A delayed handshake may replenish the pool, but the expired reservation
// must never be written, even if the server eventually accepts AUTH.
func TestExpiredBidLeavesOnlyAuthenticatedSocket(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, ln)
	client := &Client{Address: ln.Addr().String(), Password: "sample", Timeout: time.Second}
	defer checkClose(t, client)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := client.Do(ctx, "EVAL", "expired"); result <- err }()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, conn)
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Error(err)
		return
	}
	reader := bufio.NewReader(conn)
	auth, err := readValue(reader)
	if err != nil || auth.([]any)[0] != "AUTH" {
		t.Fatalf("auth=%v err=%v", auth, err)
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expired request succeeded")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("canceled caller blocked behind AUTH")
	}
	if _, err := io.WriteString(conn, "+OK\r\n"); err != nil {
		t.Fatal(err)
	}
	assertRecovered(t, client)
	go func() { _, err := client.Do(t.Context(), "PING"); result <- err }()
	next, err := readValue(reader)
	if err != nil || next.([]any)[0] != "PING" {
		t.Fatalf("next command=%v err=%v", next, err)
	}
	if _, err := io.WriteString(conn, "+PONG\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func checkClose(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

func serveReuse(t *testing.T, listener net.Listener, received chan<- any, done chan<- struct{}) {
	defer close(done)
	for _, commands := range []int{3, 2} {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		reader := bufio.NewReader(conn)
		for i := range commands {
			value, err := readValue(reader)
			if err != nil {
				break
			}
			received <- value
			if commands == 3 && i == 2 {
				// Close after reading this command, before sending a reply.
				break
			}
			if _, err := io.WriteString(conn, "+OK\r\n"); err != nil {
				break
			}
		}
		checkClose(t, conn)
	}
}

func serveBurst(t *testing.T, conn net.Conn, ready chan<- struct{}, release <-chan struct{}) {
	defer checkClose(t, conn)
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Error(err)
		return
	}
	reader := bufio.NewReader(conn)
	if _, err := readValue(reader); err != nil {
		return
	}
	select {
	case ready <- struct{}{}:
	default:
	}
	select {
	case <-release:
	case <-time.After(3 * time.Second):
		return
	}
	if _, err := io.WriteString(conn, "+OK\r\n"); err != nil {
		return
	}
	for {
		if _, err := readValue(reader); err != nil {
			return
		}
		if _, err := io.WriteString(conn, "+PONG\r\n"); err != nil {
			return
		}
	}
}

func assertRecovered(t *testing.T, client *Client) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for len(client.dialing) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	client.mu.Lock()
	idle := len(client.idle)
	client.mu.Unlock()
	if idle != 1 {
		t.Fatalf("recovered connections=%d, want one", idle)
	}
}

func sendPings(ctx context.Context, c *Client, burst int) <-chan error {
	done := make(chan error, burst)
	for range burst {
		go func() {
			reply, err := c.Do(ctx, "PING")
			if err == nil && reply != "PONG" {
				err = errors.New("unexpected reply")
			}
			done <- err
		}()
	}
	return done
}
