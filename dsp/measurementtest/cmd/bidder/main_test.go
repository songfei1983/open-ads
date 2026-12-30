//go:build measurementlive

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestBidderPipe(t *testing.T) {
	in, send := io.Pipe()
	recv, out := io.Pipe()
	done := make(chan error, 1)
	var logs bytes.Buffer
	go func() { done <- run(in, out, &logs) }()
	t.Cleanup(func() {
		if err := recv.Close(); err != nil {
			t.Error(err)
		}
		if err := send.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := io.WriteString(send, "\"\"\n"); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(recv)
	var url string
	if err := dec.Decode(&url); err != nil || !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatal("loopback required")
	}
	sendUnsigned(t, url)
	for _, n := range []int{2, 0} {
		if _, err := io.WriteString(send, "read\n"); err != nil {
			t.Fatal(err)
		}
		var batch observation
		if err := dec.Decode(&batch); err != nil || len(batch.Status) != n || len(batch.Reports) != 0 {
			t.Fatal("incorrect observations")
		}
	}
	if send.Close() != nil || <-done != nil || strings.Count(logs.String(), "path=/openrtb2/bid") != 2 {
		t.Fatal("missing logs or shutdown")
	}
}

func TestInvalidPipe(t *testing.T) {
	for _, s := range []string{"", "bad\n", " \"\"\nwrite\n"} {
		if run(strings.NewReader(s), io.Discard, io.Discard) == nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func sendUnsigned(t *testing.T, url string) {
	t.Helper()
	client := http.Client{Timeout: time.Second}
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/openrtb2/bid", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Body.Close() != nil || res.StatusCode != 401 {
			t.Fatal("unsigned bid admitted")
		}
	}
}

type brokenPipe struct{ writes int }

func (p *brokenPipe) Write(data []byte) (int, error) {
	if p.writes == 0 {
		return 0, io.ErrClosedPipe
	}
	p.writes--
	return len(data), nil
}
func TestBrokenPipe(t *testing.T) {
	for n := range 2 {
		if !errors.Is(run(strings.NewReader("\"\"\nread\n"), &brokenPipe{n}, io.Discard), io.ErrClosedPipe) {
			t.Fatal("write failure lost")
		}
	}
}
