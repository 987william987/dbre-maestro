package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The first cleanup after this ships has months of rows to remove. It must
// work through them in batches rather than one statement, and stop as soon as
// a batch comes back short.
func TestPurgeInBatchesDeletesUntilABatchComesBackShort(t *testing.T) {
	batches := []int64{1000, 1000, 317}
	calls := 0
	cutoff := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)

	total, err := purgeInBatches(context.Background(), func(_ context.Context, gotCutoff time.Time, limit int) (int64, error) {
		if !gotCutoff.Equal(cutoff) || limit != 1000 {
			t.Fatalf("purge called with cutoff=%v limit=%d", gotCutoff, limit)
		}
		deleted := batches[calls]
		calls++
		return deleted, nil
	}, cutoff, 1000, 0)

	if err != nil {
		t.Fatalf("purgeInBatches: %v", err)
	}
	if calls != 3 || total != 2317 {
		t.Fatalf("calls = %d, total = %d; want 3 and 2317", calls, total)
	}
}

func TestPurgeInBatchesStopsOnErrorAndReportsProgress(t *testing.T) {
	calls := 0
	failure := errors.New("lock wait timeout")

	total, err := purgeInBatches(context.Background(), func(context.Context, time.Time, int) (int64, error) {
		calls++
		if calls == 2 {
			return 0, failure
		}
		return 1000, nil
	}, time.Now(), 1000, 0)

	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}
	if calls != 2 || total != 1000 {
		t.Fatalf("calls = %d, total = %d; want 2 and 1000", calls, total)
	}
}
