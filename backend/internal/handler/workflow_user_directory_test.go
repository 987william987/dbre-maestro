package handler

import (
	"context"
	"reflect"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

type countingWorkflowUserDirectory struct {
	permissionCalls int
	groupCalls      int
}

func (d *countingWorkflowUserDirectory) ListActiveUserIDsByPermissionKeys(_ context.Context, keys []string) ([]uint64, error) {
	d.permissionCalls++
	return []uint64{uint64(len(keys))}, nil
}

func (d *countingWorkflowUserDirectory) ListUsersByAuthGroup(_ context.Context, group model.AuthGroup) ([]model.User, error) {
	d.groupCalls++
	return []model.User{{ID: 7, Username: string(group), IsActive: true}}, nil
}

// The settings page previews every workflow rule in one request, and the rules
// mostly name the same groups. Each distinct question must reach the database
// once, and different questions must not be answered from each other's result.
func TestRequestWorkflowUserDirectoryAsksEachQuestionOnce(t *testing.T) {
	source := &countingWorkflowUserDirectory{}
	directory := &requestWorkflowUserDirectory{source: source, byPermKeys: map[string][]uint64{}, byAuthGroup: map[model.AuthGroup][]model.User{}}
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		ids, err := directory.ListActiveUserIDsByPermissionKeys(ctx, []string{"tickets.review"})
		if err != nil || !reflect.DeepEqual(ids, []uint64{1}) {
			t.Fatalf("permission lookup = %v, %v", ids, err)
		}
		users, err := directory.ListUsersByAuthGroup(ctx, model.AuthGroupAdmin)
		if err != nil || len(users) != 1 || users[0].Username != string(model.AuthGroupAdmin) {
			t.Fatalf("group lookup = %v, %v", users, err)
		}
	}
	if source.permissionCalls != 1 || source.groupCalls != 1 {
		t.Fatalf("calls = %d/%d, want 1/1", source.permissionCalls, source.groupCalls)
	}

	ids, _ := directory.ListActiveUserIDsByPermissionKeys(ctx, []string{"tickets.review", "tickets.execute"})
	users, _ := directory.ListUsersByAuthGroup(ctx, model.AuthGroup("dba"))
	if !reflect.DeepEqual(ids, []uint64{2}) || users[0].Username != "dba" {
		t.Fatalf("a different question got another question's answer: %v, %v", ids, users)
	}
	if source.permissionCalls != 2 || source.groupCalls != 2 {
		t.Fatalf("calls = %d/%d, want 2/2", source.permissionCalls, source.groupCalls)
	}
}

func TestWorkflowRulePreviewUsersFromMatchesDirectLookupOrder(t *testing.T) {
	index := map[uint64]model.WorkflowRuleUser{
		1: {ID: 1, Username: "alice"},
		2: {ID: 2, Username: "bob"},
	}
	got := workflowRulePreviewUsersFrom(index, []uint64{2, 99, 1, 2})
	want := []model.WorkflowRuleUser{{ID: 1, Username: "alice"}, {ID: 2, Username: "bob"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if empty := workflowRulePreviewUsersFrom(index, nil); empty == nil || len(empty) != 0 {
		t.Fatalf("no ids must give an empty list, not null: %#v", empty)
	}
}
