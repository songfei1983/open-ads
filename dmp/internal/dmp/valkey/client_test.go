package valkey

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRESP(t *testing.T) {
	var b strings.Builder
	if err := writeCommand(&b, []string{"SET", "雪", "\x00\r\n", ""}); err != nil || b.String() != "*4\r\n$3\r\nSET\r\n$3\r\n雪\r\n$3\r\n\x00\r\n\r\n$0\r\n\r\n" {
		t.Fatalf("%q %v", b.String(), err)
	}
	r, w := io.Pipe()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writeCommand(w, []string{"GET"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	read := func(s string) (any, error) { return readValue(bufio.NewReader(strings.NewReader(s))) }
	v, err := read("*6\r\n+OK\r\n:-5\r\n$-1\r\n$0\r\n\r\n$3\r\n雪\r\n*0\r\n")
	if err != nil || !reflect.DeepEqual(v, []any{"OK", int64(-5), nil, "", "雪", []any{}}) {
		t.Fatalf("%#v %v", v, err)
	}
	for _, s := range []string{"", "+partial", "?x\r\n", ":bad\r\n", "*65537\r\n", "*-1\r\n", "*1\r\n-ERR child\r\n", "$x\r\n", "$67108865\r\n", "$4\r\nabc"} {
		if _, err := read(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestDoFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []*Client{{}, {Address: "invalid", TLS: true}, {Address: "127.0.0.1:1", TLS: true}, {Address: "127.0.0.1:1"}} {
		if _, err := c.Do(ctx, "PING"); err == nil || (strings.Contains(c.Address, ":") && !errors.Is(err, context.Canceled)) {
			t.Errorf("address %q: %v", c.Address, err)
		}
	}
}

// A silent peer exercises real socket deadlines without fabricating RESP replies.
func TestSilentPeer(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, password := range []string{"", "test"} {
		c := &Client{Address: ln.Addr().String(), Password: password, Timeout: 100 * time.Millisecond}
		limit := time.Second
		if password != "" {
			c.Timeout, limit = limit, c.Timeout
		}
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		_, err = c.Do(ctx, "PING")
		cancel()
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("expected timeout: %v", err)
		}
		if err := ln.SetDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(peer)
		if closeErr := peer.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || len(data) == 0 || strings.Contains(string(data), "AUTH") != (password != "") {
			t.Fatalf("peer read %q: %v", data, err)
		}
	}
}

func TestIdleLimitAndClose(t *testing.T) {
	c := new(Client)
	for i := range maxIdleConnections + 2 {
		a, b := net.Pipe()
		defer func() {
			if err := b.Close(); err != nil {
				t.Error(err)
			}
		}()
		if i == maxIdleConnections+1 {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}
		c.release(a)
		if i >= maxIdleConnections {
			if err := b.SetDeadline(time.Now()); err == nil {
				t.Fatal("peer still open")
			}
			if _, err := b.Write(nil); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if len(c.idle) != 0 {
		t.Fatal("retained connections")
	}
}
