package breakpoints

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPlaces(t *testing.T) {
	l := NewList()
	if l.Enter(false) == nil {
		t.Error("a closed list has a place")
	}
	l.Open()
	for range maxOfAgents {
		if err := l.Enter(true); err != nil {
			t.Fatal(err)
		}
	}
	if l.Enter(true) == nil {
		t.Error("agents have more places than their limit")
	}
	for range MaxWaiting - maxOfAgents {
		if err := l.Enter(false); err != nil {
			t.Fatal(err)
		}
	}
	if l.Enter(false) == nil {
		t.Error("there are more places than the limit")
	}
	l.Leave(true)
	if err := l.Enter(true); err != nil {
		t.Errorf("after one left: %v", err)
	}
	l.Close()
	l.Close() // must not panic
	l.Leave(false)
	if l.Enter(false) == nil {
		t.Error("a list has a place after Close")
	}
	select {
	case <-l.Closed():
	default:
		t.Error("nobody hears about Close")
	}
}

// Many decide at the same time, and one of them counts.
func TestOneDecisionCounts(t *testing.T) {
	l := NewList()
	for id := uint64(1); id <= 200; id++ {
		decided := l.Wait(Waiting{ID: id, Part: Request})
		var accepted atomic.Int64
		var all sync.WaitGroup
		for range 4 {
			all.Go(func() {
				if l.Decide(id, Request, Decision{Action: Drop}) == nil {
					accepted.Add(1)
				}
			})
		}
		all.Go(func() { accepted.Add(int64(l.ContinueAll())) })
		all.Wait()
		<-decided
		select {
		case <-decided:
			t.Fatal("two decisions")
		default:
		}
		if accepted.Load() != 1 {
			t.Fatalf("%d were told that their decision counts", accepted.Load())
		}
	}
}

func TestPartsOfOneExchange(t *testing.T) {
	l := NewList()
	_, changed := l.All()
	l.Wait(Waiting{ID: 7, Part: Request})
	<-changed
	if err := l.Decide(7, Response, Decision{}); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("the response does not wait: %v", err)
	}
	if err := l.Decide(7, Request, Decision{}); err != nil {
		t.Error(err)
	}
	if err := l.Decide(7, "", Decision{}); !errors.Is(err, ErrNotWaiting) {
		t.Errorf("nothing waits: %v", err)
	}
	if _, found := l.Get(7); found {
		t.Error("it still waits")
	}
	if all, _ := l.All(); len(all) != 1 || all[0].Part != "" {
		t.Errorf("not finished: %+v", all)
	}
	decided := l.Wait(Waiting{ID: 7, Part: Response})
	if l.Decide(7, Request, Decision{}) == nil {
		t.Error("a late decision about the request counts for the response")
	}
	if l.ContinueAll() != 1 {
		t.Error("not one continued")
	}
	<-decided
	l.Finish(7)
	if all, _ := l.All(); len(all) != 0 {
		t.Errorf("finished: %+v", all)
	}
}
