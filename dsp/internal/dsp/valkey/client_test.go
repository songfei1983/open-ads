package valkey

import (
	"bufio"
	"io"
	"net"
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
