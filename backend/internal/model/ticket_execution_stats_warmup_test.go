package model

import (
	"encoding/json"
	"testing"
)

// Most executions have no warm-up (NULL); scanning that must not fail, or the whole ticket's execution
// rows cannot be loaded and execution aborts.
func TestExecutionStatsWarmupScan(t *testing.T) {
	var execution TicketExecution
	if err := execution.StatsWarmup.Scan(nil); err != nil || execution.StatsWarmup != nil {
		t.Fatalf("NULL scan = %v, %q", err, execution.StatsWarmup)
	}
	data, _ := json.Marshal(execution)
	if string(data) == "" || json.Valid(data) == false {
		t.Fatalf("invalid json %s", data)
	}
	var decoded map[string]any
	_ = json.Unmarshal(data, &decoded)
	if _, ok := decoded["stats_warmup"]; ok {
		t.Fatalf("stats_warmup should be omitted without warm-up: %s", data)
	}

	stored := []byte(`{"warmup_ms":1886,"tables":[{"rounds_ms":[952,933]}]}`)
	if err := execution.StatsWarmup.Scan(stored); err != nil {
		t.Fatal(err)
	}
	stored[2] = 'X' // the driver may reuse its buffer; the scanned value must be a copy
	data, _ = json.Marshal(execution)
	_ = json.Unmarshal(data, &decoded)
	if warmup, ok := decoded["stats_warmup"].(map[string]any); !ok || warmup["warmup_ms"] != float64(1886) {
		t.Fatalf("stats_warmup = %v", decoded["stats_warmup"])
	}
}
