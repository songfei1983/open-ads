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
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	received := make(chan any, 5)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, commands := range []int{3, 2} {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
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
			_ = conn.Close()
		}
	}()

	client := &Client{Address: listener.Addr().String(), Password: "synthetic", Timeout: time.Second}
	defer client.Close()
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
	close(received)
	for _, want := range []string{"AUTH", "PING", "EVAL", "AUTH", "PING"} {
		value, _ := <-received
		args, ok := value.([]any)
		if !ok || len(args) == 0 || args[0] != want {
			t.Fatalf("wire command = %v, want %s", value, want)
		}
	}
}

func TestColdConnectionBurstReusesAuthenticatedSockets(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c := &Client{Address: ln.Addr().String(), Password: "synthetic", Timeout: 2 * time.Second}
	defer c.Close()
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
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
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
			}()
		}
	}()
	const burst = 32
	done := make(chan error, burst)
	for range burst {
		go func() {
			reply, err := c.Do(t.Context(), "PING")
			if err == nil && reply != "PONG" {
				err = errors.New("unexpected reply")
			}
			done <- err
		}()
	}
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
