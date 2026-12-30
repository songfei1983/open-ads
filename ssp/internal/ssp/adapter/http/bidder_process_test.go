//go:build measurementlive

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

type bidderBatch struct {
	Auction string
	Status  []int
	Reports []schain.Report
}

type bidderProcess struct {
	URL    string
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *json.Decoder
	logs   bytes.Buffer
}

func bidderBinary(t *testing.T) string {
	t.Helper()
	name := "bidder"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if os.Getenv("MEDIA_CHILD") == "yes" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(filepath.Dir(self), name)
	}
	if bin := os.Getenv("MEASUREMENT_BIDDER"); bin != "" {
		return bin
	}
	// Direct go test from the SSP package outside the synthetic runner.
	path := filepath.Join(t.TempDir(), name)
	build := exec.CommandContext(t.Context(), "go", "build", "-race", "-tags", "measurementlive", "-o", path, "./measurementtest/cmd/bidder")
	build.Dir = filepath.FromSlash("../../../../../dsp")
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
	if err := build.Run(); err != nil {
		t.Fatalf("build DSP bidder: %v", err)
	}
	return path
}

func startBidder(t *testing.T, allowed string) *bidderProcess {
	t.Helper()
	bin := bidderBinary(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0"}
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	d := &bidderProcess{cmd: cmd, input: in, output: json.NewDecoder(io.LimitReader(out, 128<<10))}
	cmd.Stderr = d
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.finish(t) })
	if err = json.NewEncoder(in).Encode(allowed); err != nil {
		t.Fatal(err)
	}
	if err = d.output.Decode(&d.URL); err != nil {
		t.Fatalf("DSP startup: %v", err)
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Scheme != "http" || u.Port() == "" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		t.Fatal("invalid bidder endpoint")
	}
	return d
}

func (d *bidderProcess) Write(p []byte) (int, error) {
	if d.logs.Len()+len(p) > 64<<10 {
		return 0, errors.New("DSP log overflow")
	}
	return d.logs.Write(p)
}

func (d *bidderProcess) read(t *testing.T) bidderBatch {
	t.Helper()
	if _, err := io.WriteString(d.input, "read\n"); err != nil {
		t.Fatal(err)
	}
	var batch bidderBatch
	if err := d.output.Decode(&batch); err != nil || batch.Status == nil && batch.Reports != nil {
		t.Fatal("invalid DSP observation")
	}
	return batch
}

func (d *bidderProcess) finish(t *testing.T) string {
	t.Helper()
	if d.cmd == nil {
		return ""
	}
	err := d.input.Close()
	wait := d.cmd.Wait()
	d.cmd = nil
	if err != nil || wait != nil {
		t.Errorf("DSP shutdown: %v / %v", err, wait)
	}
	return d.logs.String()
}
