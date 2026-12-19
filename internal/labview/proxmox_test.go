package labview

import (
	"testing"
	"time"
)

func TestGuestRates(t *testing.T) {
	now := time.Now()
	prev := &Lab{Updated: now, Guests: []Guest{{ID: 1, Status: "running", Uptime: 300, counters: &[4]int64{1, 2, 3, 4}}}}
	next := &Lab{Updated: now.Add(time.Minute), Guests: []Guest{{ID: 1, Status: "running", Uptime: 360, counters: &[4]int64{61, 122, 183, 244}}}}
	guestRates(next, prev)
	if r := next.Guests[0].Rates; r == nil || *r != [4]float64{1, 2, 3, 4} {
		t.Fatal(r)
	}
	next.Guests[0].Rates = nil
	next.Guests[0].counters[0] = 0
	guestRates(next, prev)
	if next.Guests[0].Rates != nil || ioCounters(map[string]any{}) != nil {
		t.Fatal("counter reset or absent values treated as throughput")
	}
}
