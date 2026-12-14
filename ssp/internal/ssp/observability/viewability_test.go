package observability

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestViewsBoundAndExpiry(t *testing.T) {
	var v Views
	for i := range maxViews {
		v.Begin(strconv.Itoa(i))
	}
	v.Begin("overflow")
	if len(v.queue) != maxViews || v.overflow != 1 || v.Finish("overflow", true) {
		t.Fatal("capacity")
	}
	if !v.Finish("0", false) {
		t.Fatal("missing observation")
	}
	v.expire(time.Now().Add(viewTTL))
	if v.missing != maxViews-1 || v.below != 1 || len(v.pending) != 0 || v.Finish("1", true) {
		t.Fatal("expiry")
	}
	v.Begin("late")
	if !v.Finish("late", true) {
		t.Fatal("capacity not recovered")
	}
}

func TestViewsConcurrentReplay(t *testing.T) {
	var v Views
	v.Begin("secret")
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { v.Finish("secret", true) })
	}
	wg.Wait()
	w := httptest.NewRecorder()
	v.write(w)
	if v.visible != 1 || v.unmatched != 31 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Body.String())
	}
}
