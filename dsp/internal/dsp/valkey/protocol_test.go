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

func TestProtocolFailureDiscardsSocket(t *testing.T) {
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, listener)
	client := &Client{Address: listener.Addr().String(), Timeout: 2 * time.Second}
	defer checkClose(t, client)
	for _, tc := range []struct{ name, reply, want string }{
		{"auth", "-DENIED\r\n", "authenticate"}, {"unexpected auth", "+NO\r\n", "unexpected AUTH"},
		{"short line", "+partial", "response line"}, {"prefix", "?bad\r\n", "unsupported"},
		{"array", "*65537\r\n", "array length"}, {"nested", "*1\r\n-ERR nested\r\n", "ERR nested"},
		{"length", "$bad\r\n", "bulk length"}, {"limit", "$67108865\r\n", "size limit"},
		{"partial", "$5\r\nab", "bulk response"}, {"cancel", "", ""}, {"deadline", "", ""},
		{"recovery", "*2\r\n$-1\r\n$2\r\nok\r\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "deadline" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 300*time.Millisecond)
				defer stop()
			}
			command := []any{"PING"}
			client.Username, client.Password = "", ""
			if strings.Contains(tc.name, "auth") {
				client.Username, client.Password = "test", "secret"
				command = []any{"AUTH", "test", "secret"}
			}
			done := make(chan error, 1)
			go func() {
				v, err := client.Do(ctx, "PING")
				if err == nil && tc.name == "recovery" && !reflect.DeepEqual(v, []any{nil, "ok"}) {
					err = errors.New("wrong array response")
				}
				done <- err
			}()
			conn, reader := acceptCommand(t, listener, command)
			defer checkClose(t, conn)
			if tc.name == "cancel" {
				cancel()
			}
			if tc.reply != "" {
				if _, err := io.WriteString(conn, tc.reply); err != nil {
					t.Fatal(err)
				}
				if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			err := <-done
			checkProtocolResult(t, tc.name, tc.reply, tc.want, err, reader)

		})
	}
}

func TestClientLocalFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := &Client{Address: "invalid", TLS: true}
	if _, err := client.Do(ctx, "PING"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := client.Do(t.Context()); err == nil {
		t.Fatal("accepted empty command")
	}
	if _, err := client.Do(t.Context(), "PING"); err == nil || !strings.Contains(err.Error(), "split valkey address") {
		t.Fatal(err)
	}
	checkClose(t, client)
	if _, err := client.Do(t.Context(), "PING"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatal(err)
	}
}

func acceptCommand(t *testing.T, listener net.Listener, command []any) (net.Conn, *bufio.Reader) {
	t.Helper()
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}

	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	got, err := readValue(reader)
	if err != nil || !reflect.DeepEqual(got, command) {
		t.Fatalf("command=%v err=%v", got, err)
	}
	return conn, reader
}
func checkProtocolResult(t *testing.T, name, reply, want string, err error, reader *bufio.Reader) {
	t.Helper()
	if name == "recovery" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("unexpected error %v", err)
	}
	if reply == "" {
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("expected interrupted read, got %v", err)
		}
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected close without retry: %v", err)
	}
}
