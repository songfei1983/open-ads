//go:build consentlive && reportlive

package consent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Only a pinned receiver and client credentials cross the process boundary.
// Neither child selects its assignment from the queue.
type consumerConfig struct {
	Server, Client, Seed []byte
	Port                 int
}

func TestIsolatedConsumer(t *testing.T) {
	if os.Getenv("ERASE_CONSUMER") != "yes" {
		return
	}
	var cfg consumerConfig
	must(t, json.NewDecoder(os.Stdin).Decode(&cfg))
	server, err := x509.ParseCertificate(cfg.Server)
	must(t, err)
	cert := tls.Certificate{Certificate: [][]byte{cfg.Client}, PrivateKey: ed25519.NewKeyFromSeed(cfg.Seed)}
	k := fixtureTask()
	s, _, key := fixture(t)
	s.Tenant = k.Tenant
	a := replica(t, s, key)
	o := a.bind("local-analytics", cfg.Port, server, cert)
	o.client.Timeout = 10 * time.Second
	send := func(ctx context.Context, target, id string, post bool) ([]byte, error) {
		if post {
			fmt.Println("dispatch")
		} else {
			fmt.Println("lookup")
		}
		return o.eraseExchange(ctx, target, id, post)
	}
	q := eraseQueue{a, k.SubjectRef, k.Scope, server.PublicKey.(ed25519.PublicKey), send, false}
	if !errors.Is(q.step(t.Context()), ErrPending) {
		t.Fatal("unexpected completion before receipt")
	}
}

func raceConsumers(t *testing.T, a *Synthetic, k TaskKey, server, client tls.Certificate) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var commands [2]*exec.Cmd
	var logs [2]bytes.Buffer
	for i := range commands {
		o := startEraser(t, a, k, server, client, true)
		if _, err := o.eraseExchange(ctx, strings.Repeat("0", 64), rand.Text(), true); err == nil {
			t.Fatal("foreign target")
		}
		u, err := url.Parse(o.base)
		must(t, err)
		port, err := strconv.Atoi(u.Port())
		must(t, err)
		payload, err := json.Marshal(consumerConfig{server.Leaf.Raw, client.Leaf.Raw, client.PrivateKey.(ed25519.PrivateKey).Seed(), port})
		must(t, err)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIsolatedConsumer$")
		cmd.Env = []string{"ERASE_CONSUMER=yes"}
		for _, n := range []string{"CONSENT_SQL", "CONSENT_PASSWORD", "CONSENT_CACHE"} {
			cmd.Env = append(cmd.Env, n+"="+os.Getenv(n))
		}
		cmd.Stdin = bytes.NewReader(payload)
		cmd.Stdout = &logs[i]
		cmd.Stderr = os.Stderr
		commands[i] = cmd
	}
	for _, cmd := range commands {
		must(t, cmd.Start())
	}
	for _, cmd := range commands {
		must(t, cmd.Wait())
	}
	all := logs[0].String() + logs[1].String()
	if strings.Count(all, "dispatch\n") != 1 || strings.Count(all, "lookup\n") != 1 {
		t.Fatal("expected one dispatch and one query")
	}
	t.Log("two consumers, one dispatch and one lookup")
}
