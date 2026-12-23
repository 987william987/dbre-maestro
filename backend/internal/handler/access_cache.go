package handler

import (
	"context"
	"sync"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// accessCache holds permission data read while answering one request. The ticket list checks visibility
// ticket by ticket and the ticket detail runs seven capability checks; without it each check re-read the
// same user, auth groups, bypass settings and workflow snapshot (a 20s list on a remote meta DB). It lives
// only for that request, so nothing goes stale; requests without one read the database as before.
type accessCache struct {
	mu             sync.Mutex
	allPermissions map[uint64]bool
	authGroups     map[uint64][]model.AuthGroup
	bypass         map[workflowBypassKind]accessCacheBypass
	snapshots      map[uint64]*model.TicketWorkflowSnapshot
}

type accessCacheBypass struct {
	userIDs []uint64
	groups  []model.AuthGroup
}

type accessCacheKey struct{}

func withAccessCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, accessCacheKey{}, &accessCache{
		allPermissions: map[uint64]bool{},
		authGroups:     map[uint64][]model.AuthGroup{},
		bypass:         map[workflowBypassKind]accessCacheBypass{},
		snapshots:      map[uint64]*model.TicketWorkflowSnapshot{},
	})
}

func accessCacheFrom(ctx context.Context) *accessCache {
	cache, _ := ctx.Value(accessCacheKey{}).(*accessCache)
	return cache
}

func cachedHasAllPermissions(ctx context.Context, users *repository.UserRepo, userID uint64) (bool, error) {
	cache := accessCacheFrom(ctx)
	if cache != nil {
		cache.mu.Lock()
		value, ok := cache.allPermissions[userID]
		cache.mu.Unlock()
		if ok {
			return value, nil
		}
	}
	// The request middleware already answered this for the requesting user.
	if value, ok := middleware.KnownHasAllPermissions(ctx, userID); ok {
		return value, nil
	}
	value, err := users.HasAllPermissions(ctx, userID)
	if err == nil && cache != nil {
		cache.mu.Lock()
		cache.allPermissions[userID] = value
		cache.mu.Unlock()
	}
	return value, err
}

func cachedAuthGroups(ctx context.Context, users *repository.UserRepo, userID uint64) ([]model.AuthGroup, error) {
	cache := accessCacheFrom(ctx)
	if cache != nil {
		cache.mu.Lock()
		groups, ok := cache.authGroups[userID]
		cache.mu.Unlock()
		if ok {
			return groups, nil
		}
	}
	groups, err := users.GetAuthGroups(ctx, userID)
	if err == nil && cache != nil {
		cache.mu.Lock()
		cache.authGroups[userID] = groups
		cache.mu.Unlock()
	}
	return groups, err
}

func cachedWorkflowBypass(ctx context.Context, settings *repository.SettingsRepo, kind workflowBypassKind) ([]uint64, []model.AuthGroup, error) {
	cache := accessCacheFrom(ctx)
	if cache != nil {
		cache.mu.Lock()
		value, ok := cache.bypass[kind]
		cache.mu.Unlock()
		if ok {
			return value.userIDs, value.groups, nil
		}
	}
	var userIDs []uint64
	var groups []model.AuthGroup
	var err error
	switch kind {
	case workflowBypassSelfReview:
		userIDs, groups, err = settings.GetWorkflowSelfReviewBypass(ctx)
	case workflowBypassSelfExecute:
		userIDs, groups, err = settings.GetWorkflowSelfExecuteBypass(ctx)
	default:
		userIDs, groups, err = settings.GetWorkflowMultiStepBypass(ctx)
	}
	if err == nil && cache != nil {
		cache.mu.Lock()
		cache.bypass[kind] = accessCacheBypass{userIDs: userIDs, groups: groups}
		cache.mu.Unlock()
	}
	return userIDs, groups, err
}

// cachedWorkflowSnapshot caches the stored snapshot row, which depends only on the ticket ID; resolutions are
// still computed from the ticket passed in, so probes with changed fields (canStopTicket) stay correct.
func cachedWorkflowSnapshot(ctx context.Context, tickets ticketWorkflowSnapshotReader, ticketID uint64) (*model.TicketWorkflowSnapshot, error) {
	cache := accessCacheFrom(ctx)
	if cache != nil {
		cache.mu.Lock()
		snapshot, ok := cache.snapshots[ticketID]
		cache.mu.Unlock()
		if ok {
			return snapshot, nil
		}
	}
	snapshot, err := tickets.GetWorkflowSnapshot(ctx, ticketID)
	if err == nil && cache != nil {
		cache.mu.Lock()
		cache.snapshots[ticketID] = snapshot
		cache.mu.Unlock()
	}
	return snapshot, err
}

type ticketWorkflowSnapshotReader interface {
	GetWorkflowSnapshot(ctx context.Context, ticketID uint64) (*model.TicketWorkflowSnapshot, error)
}

// prefetchWorkflowSnapshots loads the snapshots of many tickets in one query into the request cache, so the
// ticket list's per-ticket visibility checks no longer read them one by one. Tickets without a snapshot are
// cached as nil. Without a request cache it does nothing.
func prefetchWorkflowSnapshots(ctx context.Context, tickets *repository.TicketRepo, ticketIDs []uint64) error {
	cache := accessCacheFrom(ctx)
	if cache == nil || tickets == nil || len(ticketIDs) == 0 {
		return nil
	}
	missing := make([]uint64, 0, len(ticketIDs))
	cache.mu.Lock()
	for _, id := range ticketIDs {
		if _, ok := cache.snapshots[id]; !ok {
			missing = append(missing, id)
		}
	}
	cache.mu.Unlock()
	if len(missing) == 0 {
		return nil
	}
	snapshots, err := tickets.GetWorkflowSnapshots(ctx, missing)
	if err != nil {
		return err
	}
	cache.mu.Lock()
	for _, id := range missing {
		cache.snapshots[id] = snapshots[id]
	}
	cache.mu.Unlock()
	return nil
}
