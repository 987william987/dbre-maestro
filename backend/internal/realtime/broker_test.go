package realtime

import (
	"slices"
	"testing"
)

// Publishers filter this list by permission, so a closed stream must drop out
// of it; otherwise events keep being prepared for users who left.
func TestSubscribedUserIDsTracksOpenStreams(t *testing.T) {
	b := NewBroker()
	_, cancelA := b.Subscribe(1, 1)
	_, cancelB1 := b.Subscribe(2, 1)
	_, cancelB2 := b.Subscribe(2, 1)

	got := b.SubscribedUserIDs()
	slices.Sort(got)
	if !slices.Equal(got, []uint64{1, 2}) {
		t.Fatalf("subscribed=%v", got)
	}
	cancelA()
	cancelB1()
	if got := b.SubscribedUserIDs(); !slices.Equal(got, []uint64{2}) {
		t.Fatalf("after cancel subscribed=%v", got)
	}
	cancelB2()
	if got := b.SubscribedUserIDs(); len(got) != 0 {
		t.Fatalf("after all cancelled subscribed=%v", got)
	}
}
