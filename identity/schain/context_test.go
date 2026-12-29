//go:build measurementlive

package schain

import (
	"strings"
	"testing"
)

func TestMinimalBanner(t *testing.T) {
	r, err := Read([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	b, err := r.Banner(id, 728, 90, "")
	if err != nil || string(b) != `{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","imp":[{"banner":{"h":90,"w":728},"id":"1"}]}` {
		t.Fatal("context drift")
	}
	if _, err := r.Banner("secret", 728, 90, ""); err == nil {
		t.Fatal("identifier accepted")
	}
	if _, err := r.Banner(id, 0, 90, ""); err == nil {
		t.Fatal("zero width")
	}
}
