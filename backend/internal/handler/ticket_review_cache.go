package handler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

// Submitting a ticket reviews its SQL again, so that the stored review belongs to the SQL that was really
// submitted. For DDL the review executes every statement on a shadow copy of the table, which takes seconds
// on a table with many partitions, and the submitter who just pressed "SQL review" waits for the same work
// twice. The result of a shadow validation is therefore kept for a few minutes and reused when nothing it
// depends on has changed: the connection, the database, the statements, the review rules, the table
// statistics from the metadata snapshot, and the definition of the tables in the target database.
const (
	ddlShadowReviewCacheTTL     = 5 * time.Minute
	ddlShadowReviewCacheEntries = 200
)

type ddlShadowReviewCacheEntry struct {
	storedAt time.Time
	items    []byte // JSON, so every hit gets its own copy
	// metadata is the per-statement table metadata as the validation left it. The validation fills in what
	// the snapshot lacks (the live row count and size), and the caller builds the review rows from it, so
	// a reused result has to hand the same values back.
	metadata map[int][]reviewTableMetadata
}

func copyReviewTableMetadata(source map[int][]reviewTableMetadata) map[int][]reviewTableMetadata {
	copied := make(map[int][]reviewTableMetadata, len(source))
	for seq, tables := range source {
		list := make([]reviewTableMetadata, len(tables))
		for i, table := range tables {
			list[i] = table
			if table.rowCount != nil {
				value := *table.rowCount
				list[i].rowCount = &value
			}
			if table.dataSizeBytes != nil {
				value := *table.dataSizeBytes
				list[i].dataSizeBytes = &value
			}
			if table.instantRowVersions != nil {
				value := *table.instantRowVersions
				list[i].instantRowVersions = &value
			}
		}
		copied[seq] = list
	}
	return copied
}

// restoreReviewTableMetadata writes the cached metadata into the caller's map, in place: the caller keeps
// reading the slices it passed in.
func restoreReviewTableMetadata(target, cached map[int][]reviewTableMetadata) {
	for seq, tables := range copyReviewTableMetadata(cached) {
		if len(target[seq]) == len(tables) {
			copy(target[seq], tables)
		}
	}
}

type ddlShadowReviewCache struct {
	mu      sync.Mutex
	entries map[string]ddlShadowReviewCacheEntry
	now     func() time.Time
}

func newDDLShadowReviewCache() *ddlShadowReviewCache {
	return &ddlShadowReviewCache{entries: map[string]ddlShadowReviewCacheEntry{}, now: time.Now}
}

func (c *ddlShadowReviewCache) get(key string, metadataBySeq map[int][]reviewTableMetadata) ([]ticketReviewItem, bool) {
	c.mu.Lock()
	entry, ok := c.entries[key]
	if ok && c.now().Sub(entry.storedAt) > ddlShadowReviewCacheTTL {
		delete(c.entries, key)
		ok = false
	}
	c.mu.Unlock()
	if !ok {
		return nil, false
	}
	var items []ticketReviewItem
	if err := json.Unmarshal(entry.items, &items); err != nil {
		return nil, false
	}
	restoreReviewTableMetadata(metadataBySeq, entry.metadata)
	return items, true
}

// put keeps a result that can be submitted. A review with an error is never kept: it may come from a
// passing problem (the target was unreachable), and it blocks the submission anyway.
func (c *ddlShadowReviewCache) put(key string, items []ticketReviewItem, metadataBySeq map[int][]reviewTableMetadata) {
	for _, item := range items {
		if item.Status == "error" {
			return
		}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= ddlShadowReviewCacheEntries {
		for existing, entry := range c.entries {
			if now.Sub(entry.storedAt) > ddlShadowReviewCacheTTL {
				delete(c.entries, existing)
			}
		}
		if len(c.entries) >= ddlShadowReviewCacheEntries {
			c.entries = map[string]ddlShadowReviewCacheEntry{}
		}
	}
	c.entries[key] = ddlShadowReviewCacheEntry{storedAt: now, items: encoded, metadata: copyReviewTableMetadata(metadataBySeq)}
}

// ddlShadowReviewCacheKey covers everything the result depends on. tableFingerprint describes the tables of
// the target database as they are now, so a table altered since the review never matches.
func ddlShadowReviewCacheKey(dbConnID uint64, database string, statements []sqlparse.ParsedStatement, metadataBySeq map[int][]reviewTableMetadata, rules reviewRuleConfig, tableFingerprint string) string {
	h := sha256.New()
	fmt.Fprintf(h, "conn=%d\ndb=%s\n", dbConnID, database)
	for _, stmt := range statements {
		fmt.Fprintf(h, "stmt %d %s\n%s\n", stmt.Seq, stmt.Kind, stmt.RawSQL)
	}
	names := make([]string, 0, len(rules.enabled)+len(rules.severity)+len(rules.threshold))
	seen := map[string]bool{}
	for _, group := range []map[string]bool{rules.enabled} {
		for name := range group {
			seen[name] = true
		}
	}
	for name := range rules.severity {
		seen[name] = true
	}
	for name := range rules.threshold {
		seen[name] = true
	}
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(h, "rule %s %v %s %d\n", name, rules.enabled[name], rules.severity[name], rules.threshold[name])
	}
	// The row count, size and INSTANT version count of each table come from the platform's metadata snapshot
	// and are part of the result (shown per statement, compared with the rebuild threshold).
	seqs := make([]int, 0, len(metadataBySeq))
	for seq := range metadataBySeq {
		seqs = append(seqs, seq)
	}
	sort.Ints(seqs)
	number := func(value *int64) string {
		if value == nil {
			return "-"
		}
		return fmt.Sprint(*value)
	}
	for _, seq := range seqs {
		for _, table := range metadataBySeq[seq] {
			versions := "-"
			if table.instantRowVersions != nil {
				versions = fmt.Sprint(*table.instantRowVersions)
			}
			fmt.Fprintf(h, "meta %d %s.%s.%s rows=%s size=%s versions=%s\n", seq, table.databaseName, table.schemaName, table.tableName, number(table.rowCount), number(table.dataSizeBytes), versions)
		}
	}
	fmt.Fprintf(h, "tables\n%s", tableFingerprint)
	return hex.EncodeToString(h.Sum(nil))
}

// targetTableFingerprint lists every table of the database with the time its definition last changed
// (information_schema CREATE_TIME moves on CREATE and on ALTER). ok is false when it could not be read; the
// review then runs without the cache.
func targetTableFingerprint(ctx context.Context, db *sql.DB, database string) (string, bool) {
	if db == nil || strings.TrimSpace(database) == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT TABLE_NAME, COALESCE(CREATE_TIME, '') FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME`, database)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var name, created string
		if rows.Scan(&name, &created) != nil {
			return "", false
		}
		b.WriteString(name + "\t" + created + "\n")
	}
	if rows.Err() != nil {
		return "", false
	}
	return b.String(), true
}

// ddlShadowReviewCacheable: statements that name another database depend on tables the fingerprint does
// not cover, so they are always validated again.
func ddlShadowReviewCacheable(database string, metadataBySeq map[int][]reviewTableMetadata) bool {
	if strings.TrimSpace(database) == "" {
		return false
	}
	for _, tables := range metadataBySeq {
		for _, table := range tables {
			if table.databaseName != "" && !strings.EqualFold(table.databaseName, database) {
				return false
			}
		}
	}
	return true
}

// runMySQLDDLShadowValidation returns the shadow validation of the statements, reusing a recent result when
// nothing it depends on has changed.
func (h *TicketHandler) runMySQLDDLShadowValidation(
	ctx context.Context,
	dbConnID uint64,
	statements []sqlparse.ParsedStatement,
	databaseName *string,
	metadataBySeq map[int][]reviewTableMetadata,
	rules reviewRuleConfig,
) []ticketReviewItem {
	database := nullableStringValue(databaseName)
	key := ""
	if h.ddlShadowReviews != nil && ddlShadowReviewCacheable(database, metadataBySeq) {
		if readonlyDB, cleanup, _, err := h.openShadowValidationReadonlyDB(ctx, dbConnID); err == nil {
			fingerprint, ok := targetTableFingerprint(ctx, readonlyDB, database)
			cleanup()
			if ok {
				key = ddlShadowReviewCacheKey(dbConnID, database, statements, metadataBySeq, rules, fingerprint)
			}
		}
	}
	if key != "" {
		if items, hit := h.ddlShadowReviews.get(key, metadataBySeq); hit {
			slog.Info("mysql ddl shadow validation reused", "db_connection_id", dbConnID, "statement_count", len(statements))
			return items
		}
	}
	items := h.runMySQLDDLShadowValidationUncached(ctx, dbConnID, statements, databaseName, metadataBySeq, rules)
	if key != "" {
		h.ddlShadowReviews.put(key, items, metadataBySeq)
	}
	return items
}
