package handler

import (
	"reflect"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// "status" on the ticket list takes one status or several separated by commas. Links built by hand or by
// another page may carry spaces, repeats or an empty value; none of those may turn into a filter that
// silently hides every ticket.
func TestParseTicketStatusFilter(t *testing.T) {
	for raw, want := range map[string][]model.TicketStatus{
		"":                           nil,
		"failed":                     {model.TicketStatusFailed},
		"failed,stopped,interrupted": {model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted},
		" failed , ,stopped,failed,": {model.TicketStatusFailed, model.TicketStatusStopped},
		",":                          nil,
	} {
		if got := parseTicketStatusFilter(raw); !reflect.DeepEqual(got, want) {
			t.Errorf("parseTicketStatusFilter(%q) = %v, want %v", raw, got, want)
		}
	}
}
