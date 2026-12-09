package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

func newSlowQueryTestRepo(t *testing.T) (*SlowQueryRepo, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	repo := NewSlowQueryRepo(sqlx.NewDb(db, "sqlmock"))
	if repo == nil {
		t.Fatal("NewSlowQueryRepo returned nil for a configured pool")
	}
	return repo, mock
}

func slowQueryTestRange() SlowQueryRange {
	to := time.Date(2026, 11, 17, 2, 0, 0, 0, time.UTC)
	return SlowQueryRange{From: to.Add(-24 * time.Hour), To: to, Now: to}
}

// 未設定 SLOW_QUERY_DSN 時沒有 pool，repo 必須不存在，handler 才會把功能視為停用。
func TestNewSlowQueryRepoNilWithoutPool(t *testing.T) {
	if repo := NewSlowQueryRepo(nil); repo != nil {
		t.Fatal("NewSlowQueryRepo(nil) = non-nil, want nil")
	}
}

// 每個 builder 的 placeholder 數量必須和參數數量一致，否則 display_status
// 的 from/now 會錯位，分類（new / untriaged / mute_expired）就會悄悄算錯。
func TestSlowQueryPatternListSQLPlaceholdersMatchArgs(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()
	cases := []SlowQueryPatternFilter{
		{Limit: 50},
		{Cluster: "aws-tyo-v2-history-mysql-prod", Query: "44c48623", DisplayStatuses: []string{"new", "untriaged"}, Sort: "cnt", Limit: 10, Offset: 20},
		{Query: "select id_from", Sort: "last_seen", Limit: 50},
	}
	for _, f := range cases {
		countSQL, listSQL, args, pageArgs := repo.buildPatternListSQL(rng, f)
		if got := strings.Count(countSQL, "?"); got != len(args) {
			t.Fatalf("count SQL has %d placeholders, %d args (filter %+v)", got, len(args), f)
		}
		if got := strings.Count(listSQL, "?"); got != len(args)+len(pageArgs) {
			t.Fatalf("list SQL has %d placeholders, %d args (filter %+v)", got, len(args)+len(pageArgs), f)
		}
		if args[0] != rng.From || args[1] != rng.Now {
			t.Fatalf("display_status args = %v, want [from now] first", args[:2])
		}
	}
}

// optimizing / regressed 是 DBA 正在追的 pattern，即使範圍內沒出現也要列出；
// 但套用 cluster 篩選時無從判斷所屬 cluster，只列範圍內真的在該 cluster 出現的。
func TestSlowQueryPatternListKeepsGovernedPatternsWithoutStats(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()

	_, listSQL, _, _ := repo.buildPatternListSQL(rng, SlowQueryPatternFilter{Limit: 50})
	if !strings.Contains(listSQL, "s.pattern_hash IS NOT NULL OR p.status IN ('optimizing', 'regressed')") {
		t.Fatalf("list SQL must keep optimizing/regressed patterns without stats:\n%s", listSQL)
	}

	_, listSQL, args, _ := repo.buildPatternListSQL(rng, SlowQueryPatternFilter{Cluster: "c1", Limit: 50})
	if strings.Contains(listSQL, "p.status IN ('optimizing', 'regressed')") {
		t.Fatalf("cluster filtered SQL must only list patterns seen on the cluster:\n%s", listSQL)
	}
	if !containsArg(args, "c1") {
		t.Fatalf("cluster arg missing: %v", args)
	}
}

// q 是 4~32 碼小寫 hex 時是 hash 前綴，否則做 SQL 片段模糊搜尋；
// 使用者輸入的 % 與 _ 必須跳脫，不然搜尋 "user_id" 會變成萬用字元。
func TestSlowQueryPatternListSearchModes(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()

	_, listSQL, args, _ := repo.buildPatternListSQL(rng, SlowQueryPatternFilter{Query: "44c4", Limit: 50})
	if !strings.Contains(listSQL, "p.pattern_hash LIKE ?") || !containsArg(args, "44c4%") {
		t.Fatalf("hash prefix search not applied: %s %v", listSQL, args)
	}

	_, listSQL, args, _ = repo.buildPatternListSQL(rng, SlowQueryPatternFilter{Query: "user_id 100%", Limit: 50})
	if !strings.Contains(listSQL, "p.query_pattern LIKE ?") || !containsArg(args, `%user\_id 100\%%`) {
		t.Fatalf("text search not escaped: %s %v", listSQL, args)
	}
}

// 排序欄位只能來自白名單（直接拼進 ORDER BY），未知值退回 total_sec。
func TestSlowQueryPatternListSortWhitelist(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	_, listSQL, _, _ := repo.buildPatternListSQL(slowQueryTestRange(), SlowQueryPatternFilter{Sort: "x.note; DROP", Limit: 50})
	if !strings.Contains(listSQL, "ORDER BY x.total_sec DESC, x.pattern_hash") {
		t.Fatalf("unknown sort must fall back to total_sec:\n%s", listSQL)
	}
	_, listSQL, _, _ = repo.buildPatternListSQL(slowQueryTestRange(), SlowQueryPatternFilter{Sort: "avg_sec", Limit: 50})
	if !strings.Contains(listSQL, "ORDER BY x.avg_sec DESC") {
		t.Fatalf("avg_sec sort not applied:\n%s", listSQL)
	}
}

// resolved 才寫 resolved_at；其他狀態不能動 resolved_at（保留修復歷史）。
// 非 known 狀態清掉 mute_until，避免殘留的靜音期影響之後的通知。
func TestSlowQueryStatusUpdateSQL(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	now := time.Date(2026, 11, 17, 3, 0, 0, 0, time.UTC)

	query, args := repo.buildStatusUpdateSQL("44c48623c8fc2a41bf642668cf010878", SlowQueryStatusUpdate{Status: "resolved", UpdatedBy: "william", Now: now})
	if !strings.Contains(query, "resolved_at = ?") {
		t.Fatalf("resolved must set resolved_at: %s", query)
	}
	if strings.Count(query, "?") != len(args) {
		t.Fatalf("placeholders %d != args %d", strings.Count(query, "?"), len(args))
	}

	owner := "william"
	query, args = repo.buildStatusUpdateSQL("44c48623c8fc2a41bf642668cf010878", SlowQueryStatusUpdate{Status: "optimizing", Owner: &owner, UpdatedBy: "william", Now: now})
	if strings.Contains(query, "resolved_at") {
		t.Fatalf("optimizing must not touch resolved_at: %s", query)
	}
	if !strings.Contains(query, "owner = ?") || args[3] != nil {
		t.Fatalf("optimizing must set owner and clear mute_until: %s %v", query, args)
	}
	if !strings.HasPrefix(query, "UPDATE slow_query_patterns SET") {
		t.Fatalf("update must target slow_query_patterns on the SLOW_QUERY_DSN pool: %s", query)
	}
}

// 清單回傳需轉成 UTC、拆分 cluster/user 清單並計算 persistence_pct，
// 前端與 Lark 卡片直接顯示這些值。
func TestSlowQueryListPatternsMapsRows(t *testing.T) {
	repo, mock := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()
	tz := time.FixedZone("UTC+8", 8*3600)
	firstSeen := time.Date(2026, 11, 16, 14, 30, 0, 0, tz)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT p.pattern_hash`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	cols := []string{"pattern_hash", "engine", "status", "display_status", "owner", "ticket_url", "note", "mute_until", "resolved_at",
		"first_seen", "last_seen", "cnt", "total_sec", "avg_sec", "max_sec", "active_hours", "clusters", "users", "appeared", "query_preview"}
	mock.ExpectQuery(`SELECT \* FROM \(SELECT p.pattern_hash`).
		WillReturnRows(sqlmock.NewRows(cols).AddRow("44c48623c8fc2a41bf642668cf010878", "aurora-mysql", "new", "untriaged", "", "", "", nil, nil,
			firstSeen, firstSeen, 3, 19.3, 6.4333, 10.0, 2, "c1,c2", "u1", true, "select 1"))

	items, total, err := repo.ListPatterns(context.Background(), rng, SlowQueryPatternFilter{Limit: 50})
	if err != nil {
		t.Fatalf("ListPatterns: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("total=%d items=%d", total, len(items))
	}
	item := items[0]
	if item.FirstSeen.Location() != time.UTC || !item.FirstSeen.Equal(firstSeen) {
		t.Fatalf("first_seen = %v, want UTC equal to %v", item.FirstSeen, firstSeen)
	}
	if len(item.Clusters) != 2 || item.Users[0] != "u1" {
		t.Fatalf("clusters/users = %v %v", item.Clusters, item.Users)
	}
	if item.AvgSec != 6.43 || item.PersistencePct != 8 {
		t.Fatalf("avg_sec=%v persistence_pct=%v, want 6.43 / 8", item.AvgSec, item.PersistencePct)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSlowQueryPersistencePct(t *testing.T) {
	if got := SlowQueryPersistencePct(2, 24*time.Hour); got != 8 {
		t.Fatalf("2/24h = %d, want 8", got)
	}
	// 視窗小於 1 小時以 1 小時計，且不會超過 100%。
	if got := SlowQueryPersistencePct(2, 30*time.Minute); got != 100 {
		t.Fatalf("2/30m = %d, want 100", got)
	}
}

func containsArg(args []any, want any) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// 趨勢圖與每日新增直接用 sqlx 掃進 model；欄位對不上（缺 db tag）會讓整個 API 500。
func TestSlowQueryTrendAndDailyNewScanRows(t *testing.T) {
	repo, mock := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()
	bucket := time.Date(2026, 11, 17, 1, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT h.bucket_hour, CASE`).
		WithArgs(rng.From, rng.Now, rng.From, rng.To, "44c4%").
		WillReturnRows(sqlmock.NewRows([]string{"bucket_hour", "display_status", "cnt", "total_sec"}).AddRow(bucket, "untriaged", 30, 18.456))
	trend, err := repo.Trend(context.Background(), rng, "44c4")
	if err != nil || len(trend) != 1 || trend[0].DisplayStatus != "untriaged" || trend[0].TotalSec != 18.46 {
		t.Fatalf("Trend = %+v, %v", trend, err)
	}

	mock.ExpectQuery(`SELECT DATE_FORMAT\(p.first_seen \+ INTERVAL 8 HOUR`).
		WillReturnRows(sqlmock.NewRows([]string{"day", "count"}).AddRow("2026-11-16", 10))
	daily, err := repo.DailyNew(context.Background(), rng)
	if err != nil || len(daily) != 1 || daily[0].Day != "2026-11-16" || daily[0].Count != 10 {
		t.Fatalf("DailyNew = %+v, %v", daily, err)
	}

	mock.ExpectQuery(`SELECT h.bucket_hour, SUM\(h.cnt\)`).
		WithArgs(slowQueryTestHash, rng.From, rng.To).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_hour", "cnt", "total_sec", "max_sec"}).AddRow(bucket, 3, 19.3, 10.0))
	points, err := repo.PatternTrend(context.Background(), rng, slowQueryTestHash)
	if err != nil || len(points) != 1 || points[0].MaxSec != 10 {
		t.Fatalf("PatternTrend = %+v, %v", points, err)
	}
}

const slowQueryTestHash = "44c48623c8fc2a41bf642668cf010878"

// Excluded accounts and clusters must be dropped from the hourly rows every page query reads, so their
// slow queries disappear from the list, the counts, the trends, the cluster filter and the new-pattern
// chart alike; with nothing configured the queries stay exactly as before.
func TestSlowQueryRangeExcludesConfiguredUsersAndClusters(t *testing.T) {
	repo, _ := newSlowQueryTestRepo(t)
	plain := slowQueryTestRange()
	excluded := plain
	excluded.ExcludedUsers = []string{"dbadmin", "db_readonly_prod"}
	excluded.ExcludedClusters = []string{"aws-tyo-middleware-mysql-prod"}

	where, args := repo.hourlyRangeWhere("h", excluded)
	if !strings.Contains(where, "h.db_user NOT IN (?, ?)") || !strings.Contains(where, "h.cluster_identifier NOT IN (?)") {
		t.Fatalf("where = %s", where)
	}
	if strings.Count(where, "?") != len(args) || len(args) != 5 || args[2] != "dbadmin" || args[4] != "aws-tyo-middleware-mysql-prod" {
		t.Fatalf("args = %v for %s", args, where)
	}
	if plainWhere, plainArgs := repo.hourlyRangeWhere("h", plain); strings.Contains(plainWhere, "NOT IN") || len(plainArgs) != 2 {
		t.Fatalf("without exclusions the range must stay unfiltered: %s %v", plainWhere, plainArgs)
	}

	// The list: placeholders still match, with and without the other filters.
	for _, f := range []SlowQueryPatternFilter{{Limit: 50}, {Cluster: "aws-tyo-v2-share-mysql-prod", Query: "44c48623", DisplayStatuses: []string{"new"}, Limit: 10}} {
		countSQL, listSQL, listArgs, pageArgs := repo.buildPatternListSQL(excluded, f)
		if !strings.Contains(listSQL, "h.db_user NOT IN (?, ?)") || !strings.Contains(listSQL, "h.cluster_identifier NOT IN (?)") {
			t.Fatalf("list SQL does not exclude: %s", listSQL)
		}
		if strings.Count(countSQL, "?") != len(listArgs) || strings.Count(listSQL, "?") != len(listArgs)+len(pageArgs) {
			t.Fatalf("placeholders do not match args (filter %+v)", f)
		}
	}
}

func TestSlowQueryDailyNewIgnoresPatternsOnlyExcludedSourcesProduced(t *testing.T) {
	repo, mock := newSlowQueryTestRepo(t)
	rng := slowQueryTestRange()
	rng.ExcludedUsers = []string{"dbadmin"}
	rng.ExcludedClusters = []string{"aws-tyo-middleware-mysql-prod"}
	mock.ExpectQuery(`AND EXISTS \(SELECT 1 FROM slow_query_hourly h WHERE h.pattern_hash = p.pattern_hash AND h.db_user NOT IN \(\?\) AND h.cluster_identifier NOT IN \(\?\)\)`).
		WithArgs(rng.From, rng.To, "dbadmin", "aws-tyo-middleware-mysql-prod").
		WillReturnRows(sqlmock.NewRows([]string{"day", "count"}).AddRow("2026-11-16", 3))
	daily, err := repo.DailyNew(context.Background(), rng)
	if err != nil || len(daily) != 1 || daily[0].Count != 3 {
		t.Fatalf("DailyNew = %+v, %v", daily, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
