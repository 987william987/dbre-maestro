package main

import (
	"strings"
	"testing"
)

func TestCollectGroupsDynamicRoutesAndCalculatesInputs(t *testing.T) {
	logs := strings.Join([]string{
		`{"msg":"request complete","method":"GET","path":"/api/tickets/12?x=1","page_route":"/tickets/TK-1","page_view":"view-1","status":200,"bytes":100,"duration_ms":10}`,
		`prefix {"msg":"request complete","method":"GET","path":"/api/tickets/99","page_route":"/tickets/TK-2","page_view":"view-1","status":500,"bytes":300,"duration_ms":90}`,
	}, "\n")
	metrics, pageViews, skipped, err := collect(strings.NewReader(logs))
	if err != nil || skipped != 0 {
		t.Fatalf("collect() err=%v skipped=%d", err, skipped)
	}
	item := metrics["/tickets/:id\tGET /api/tickets/:id"]
	if item == nil || item.count != 2 || item.errors != 1 || percentile(item.durations, 50) != 10 || percentile(item.durations, 95) != 90 || average(item.bytes) != 200 {
		t.Fatalf("metric = %#v", item)
	}
	if pageViews["/tickets/:id"]["view-1"] != 2 {
		t.Fatalf("pageViews = %#v", pageViews)
	}
}

func TestNormalizePathPreservesStableSegments(t *testing.T) {
	if got := normalizePath("/settings/query-execution?tab=x"); got != "/settings/query-execution" {
		t.Fatalf("normalizePath() = %q", got)
	}
}
