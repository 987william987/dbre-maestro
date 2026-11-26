package handler

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// The golden cards were produced by aurora_monitor's slow_query_governance.py
// (format_digest) from the same stats below. Matching them byte-for-byte keeps
// the daily / weekly cards unchanged for readers when the digest moves from
// the Lambda to maestro.

var digestGoldenNow = time.Date(2026, 11, 26, 2, 0, 0, 0, time.UTC)

func digestGoldenStat(h, status string, firstDaysAgo int, cnt int64, sumMs, maxMs float64, prev int64, hours7d int, opts ...func(*model.SlowQueryDigestStat)) model.SlowQueryDigestStat {
	s := model.SlowQueryDigestStat{
		PatternHash:   h + strings.Repeat("0", 32-len(h)),
		Engine:        "aurora-mysql",
		Status:        status,
		FirstSeen:     digestGoldenNow.Add(-time.Duration(firstDaysAgo)*24*time.Hour - 3*time.Hour - 7*time.Minute),
		LastSeen:      digestGoldenNow.Add(-time.Hour),
		QueryPattern:  "select * from t_" + h + " where id = ? order by id",
		Clusters:      "aws-tyo-a-prod",
		Users:         "app",
		WindowCnt:     cnt,
		WindowSumMs:   sumMs,
		WindowMaxMs:   maxMs,
		PrevWindowCnt: prev,
		ActiveHours7d: hours7d,
	}
	for _, opt := range opts {
		opt(&s)
	}
	return s
}

func digestGoldenLongSQL() string {
	cols := make([]string, 300)
	for i := range cols {
		cols[i] = fmt.Sprintf("col_%d", i)
	}
	return "select " + strings.Join(cols, ", ") + " from big left join t2 on big.id = t2.id join t3 on 1 where a = ? group by a"
}

func digestGoldenStats() []model.SlowQueryDigestStat {
	muteAt := func(t time.Time) func(*model.SlowQueryDigestStat) {
		return func(s *model.SlowQueryDigestStat) { s.MuteUntil = &t }
	}
	stats := []model.SlowQueryDigestStat{
		digestGoldenStat("aa01", "regressed", 30, 12, 34567, 9000, 3, 20, func(s *model.SlowQueryDigestStat) {
			s.Owner, s.TicketURL = "rex.niu", "https://gitlab.example/mr/1"
		}),
		digestGoldenStat("aa02", "new", 0, 5, 1200, 400, 0, 2),
		digestGoldenStat("aa03", "new", 3, 7, 8800, 3100, 7, 90, func(s *model.SlowQueryDigestStat) { s.QueryPattern = digestGoldenLongSQL() }),
		digestGoldenStat("aa04", "known", 10, 4, 500, 200, 4, 30, muteAt(digestGoldenNow.Add(-24*time.Hour)), func(s *model.SlowQueryDigestStat) { s.Note = "batch job" }),
		digestGoldenStat("aa05", "known", 10, 0, 0, 0, 2, 0, muteAt(digestGoldenNow.Add(-24*time.Hour))),
		digestGoldenStat("aa06", "known", 10, 9, 900, 300, 8, 40, muteAt(digestGoldenNow.Add(5*24*time.Hour))),
		digestGoldenStat("aa07", "optimizing", 20, 0, 0, 0, 6, 0, func(s *model.SlowQueryDigestStat) { s.Owner, s.TicketURL = "fly", "TICKET-9" }),
		digestGoldenStat("aa08", "optimizing", 20, 3, 600, 250, 0, 5),
		digestGoldenStat("aa09", "resolved", 40, 0, 0, 0, 0, 0),
	}
	for i := 0; i < 12; i++ {
		stats = append(stats, digestGoldenStat(fmt.Sprintf("bb%02d", i), "new", 2, int64(i+1), 100*float64(i+1), 50, 1, 3))
	}
	return stats
}

func loadDigestGolden(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("testdata/slow_query_digest_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]json.RawMessage
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	return golden
}

func assertSameJSON(t *testing.T, name string, want json.RawMessage, got any) {
	t.Helper()
	gotRaw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var wantValue, gotValue any
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(gotRaw, &gotValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wantValue, gotValue) {
		wantPretty, _ := json.MarshalIndent(wantValue, "", " ")
		gotPretty, _ := json.MarshalIndent(gotValue, "", " ")
		t.Fatalf("%s card differs from the Lambda golden\n--- want\n%s\n--- got\n%s", name, wantPretty, gotPretty)
	}
}

func TestSlowQueryDigestCardsMatchLambdaGolden(t *testing.T) {
	golden := loadDigestGolden(t)
	links := slowQueryCardLinks{maestroBase: "https://maestro.example", grafanaDatasource: "ds1"}
	stats := digestGoldenStats()

	for name, period := range map[string]slowQueryDigestPeriod{"daily": slowQueryDailyDigest, "weekly": slowQueryWeeklyDigest} {
		card := links.formatDigest(classifySlowQueryDigest(stats, digestGoldenNow, period.window), 4321, 98.765, period)
		assertSameJSON(t, name, golden[name], card)
	}

	empty := links.formatDigest(classifySlowQueryDigest(nil, digestGoldenNow, slowQueryDailyDigest.window), 0, 0, slowQueryDailyDigest)
	assertSameJSON(t, "empty", golden["empty"], empty)

	var many []model.SlowQueryDigestStat
	for i := 0; i < 40; i++ {
		many = append(many, digestGoldenStat(fmt.Sprintf("cc%02d", i), "regressed", 1, 1, 100, 50, 0, 1,
			func(s *model.SlowQueryDigestStat) { s.QueryPattern = digestGoldenLongSQL() }))
	}
	truncated := links.formatDigest(classifySlowQueryDigest(many, digestGoldenNow, slowQueryDailyDigest.window), 40, 4.0, slowQueryDailyDigest)
	assertSameJSON(t, "truncated", golden["truncated"], truncated)
}

// Go RE2 has no lookbehind; the hand-written bare JOIN split must still leave
// "left join" on one line and break before a plain "join".
func TestSlowQuerySQLPreviewMatchesLambda(t *testing.T) {
	golden := loadDigestGolden(t)
	var want string
	if err := json.Unmarshal(golden["sql_preview"], &want); err != nil {
		t.Fatal(err)
	}
	got := slowQuerySQLPreview("select a from t1 left join t2 on t1.id = t2.id join t3 on 1 where a = ? order by a", 300)
	if got != want {
		t.Fatalf("sql preview = %q, want %q", got, want)
	}
}

// Oversized cards must shrink under Lark's limits rather than fail to send.
func TestSlowQueryDigestCardStaysWithinLarkLimits(t *testing.T) {
	links := slowQueryCardLinks{maestroBase: "https://maestro.example"}
	var many []model.SlowQueryDigestStat
	for i := 0; i < 400; i++ {
		many = append(many, digestGoldenStat(fmt.Sprintf("dd%03d", i), "new", 0, 1, float64(i), 50, 0, 1,
			func(s *model.SlowQueryDigestStat) { s.QueryPattern = digestGoldenLongSQL() }))
	}
	card := links.formatDigest(classifySlowQueryDigest(many, digestGoldenNow, slowQueryDailyDigest.window), 400, 1, slowQueryDailyDigest)
	raw, _ := marshalSlowQueryCard(card)
	if len(raw) > slowQueryCardMaxBytes {
		t.Fatalf("card is %d bytes, over %d", len(raw), slowQueryCardMaxBytes)
	}
	if n := countCardComponents(card["body"].(map[string]any)["elements"].([]any)); n >= slowQueryCardMaxElements {
		t.Fatalf("card has %d components", n)
	}
}
