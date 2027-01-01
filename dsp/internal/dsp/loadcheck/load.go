//go:build loadpair

// Package loadcheck drives bounded local synthetic comparisons.
package loadcheck

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

type Samples struct {
	Service, Elapsed []time.Duration
	Wall             time.Duration
}

// Run schedules four requests every 40ms, never more than four in flight.
// Elapsed includes backlog from the original slot, even if enqueue blocks.
func Run(n int, one func(int)) Samples {
	s := Samples{Service: make([]time.Duration, n), Elapsed: make([]time.Duration, n)}
	jobs := make(chan int, 4)
	var wg sync.WaitGroup
	start := time.Now()
	due := func(i int) time.Time { return start.Add(time.Duration(i/4) * 40 * time.Millisecond) }
	for range 4 {
		wg.Go(func() {
			for i := range jobs {
				begin := time.Now()
				one(i)
				end := time.Now()
				s.Service[i] = end.Sub(begin)
				s.Elapsed[i] = end.Sub(due(i))
			}
		})
	}
	for i := range n {
		time.Sleep(time.Until(due(i)))
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	s.Wall = time.Since(start)
	return s
}

// Summary uses nearest ranks and prints P50/P95/P99 in microseconds.
func Summary(values []time.Duration) string {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	at := func(p int) int64 { return sorted[(len(sorted)*p-1)/100].Microseconds() }
	return fmt.Sprintf("%d/%d/%d", at(50), at(95), at(99))
}
