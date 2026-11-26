package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Daily / weekly slow query digest cards, ported line by line from
// aurora_monitor's slow_query_governance.py (format_digest, card v2.3) so the
// cards stay identical after the move; testdata/slow_query_digest_golden.json
// holds cards produced by the Python code for the same input.

const (
	slowQueryDashboardURL      = "https://grafana.example.com/d/aws-aurora-slow-query-cw"
	slowQueryGuideURL          = "https://gitlab.example.com/devops/dba_scripts_tool/-/blob/main/lambdas/aurora_monitor/DB_MONITOR_GOVERNANCE_DESIGN.md"
	slowQueryDigestFullSQLLen  = 1000
	slowQueryCardMaxElements   = 200
	slowQueryDigestTopN        = 10
	slowQueryCardMaxBytes      = 28_000
	slowQueryPersistentHours7d = 84
	slowQueryLinkSeparator     = "　"
)

type slowQueryDigestPeriod struct {
	window  time.Duration
	label   string // number prefix, e.g. 24h / 7d
	heading string // first line of the card
	title   string
}

var (
	slowQueryDailyDigest  = slowQueryDigestPeriod{24 * time.Hour, "24h", "近 24 小時", "📋 慢查詢每日摘要"}
	slowQueryWeeklyDigest = slowQueryDigestPeriod{7 * 24 * time.Hour, "7d", "近 7 天", "📅 慢查詢每週摘要"}
)

// slowQueryCardLinks carries what the Lambda read from MAESTRO_BASE_URL and
// GRAFANA_SLOW_QUERY_DATASOURCE.
type slowQueryCardLinks struct {
	maestroBase       string
	grafanaDatasource string
}

func (l slowQueryCardLinks) patternLink(hash string) string {
	if l.maestroBase != "" {
		return l.maestroBase + "/dba-tools/slow-queries?pattern=" + hash
	}
	return l.grafanaLink(hash)
}

func (l slowQueryCardLinks) grafanaLink(hash string) string {
	link := slowQueryDashboardURL + "?var-pattern=" + hash + "&from=now-7d&to=now"
	if l.grafanaDatasource != "" {
		link += "&var-datasource=" + l.grafanaDatasource
	}
	return link
}

// links renders the icon links (legend in the footer): 🛠 maestro, 📈 Grafana.
func (l slowQueryCardLinks) links(hash string) []string {
	var links []string
	if l.maestroBase != "" {
		links = append(links, "[🛠]("+l.patternLink(hash)+")")
	}
	return append(links, "[📈]("+l.grafanaLink(hash)+")")
}

type slowQueryDigestSections struct {
	regressed, newPatterns, untriaged, optimizing, muteExpired, known []model.SlowQueryDigestStat
}

// classifySlowQueryDigest puts each pattern in exactly one section; resolved
// patterns that did not show up again are left out.
func classifySlowQueryDigest(stats []model.SlowQueryDigestStat, now time.Time, window time.Duration) slowQueryDigestSections {
	start := now.Add(-window)
	var s slowQueryDigestSections
	for _, st := range stats {
		switch {
		case st.Status == model.SlowQueryStatusRegressed:
			s.regressed = append(s.regressed, st)
		case st.Status == model.SlowQueryStatusOptimizing:
			s.optimizing = append(s.optimizing, st)
		case st.Status == model.SlowQueryStatusKnown:
			expired := st.MuteUntil != nil && st.MuteUntil.Before(now)
			if expired && st.WindowCnt > 0 {
				s.muteExpired = append(s.muteExpired, st)
			} else {
				s.known = append(s.known, st)
			}
		case st.Status == model.SlowQueryStatusNew && st.WindowCnt > 0:
			if !st.FirstSeen.Before(start) {
				s.newPatterns = append(s.newPatterns, st)
			} else {
				s.untriaged = append(s.untriaged, st)
			}
		}
	}
	for _, section := range []*[]model.SlowQueryDigestStat{&s.regressed, &s.newPatterns, &s.untriaged, &s.optimizing, &s.muteExpired, &s.known} {
		sort.SliceStable(*section, func(i, j int) bool { return (*section)[i].WindowSumMs > (*section)[j].WindowSumMs })
	}
	return s
}

// trimSlowQueryText collapses whitespace and cuts to maxLen characters (aurora_monitor trim_text).
func trimSlowQueryText(text string, maxLen int) string {
	normalized := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(normalized) <= maxLen {
		return normalized
	}
	return string([]rune(normalized)[:maxLen-3]) + "..."
}

var (
	slowQueryClauseRe   = regexp.MustCompile(`\s+(from|where|(?:left|right|inner|outer|cross) join|group by|order by|having|limit|union|on duplicate key update|values)\b`)
	slowQueryBareJoinRe = regexp.MustCompile(`\s+join\b`)
)

// slowQuerySQLPreview breaks the SQL before each clause. Go's RE2 has no
// lookaround, so the Python lookbehind for bare JOIN is done by hand.
func slowQuerySQLPreview(queryPattern string, length int) string {
	text := slowQueryClauseRe.ReplaceAllString(trimSlowQueryText(queryPattern, length), "\n$1")
	var b strings.Builder
	last := 0
	for _, loc := range slowQueryBareJoinRe.FindAllStringIndex(text, -1) {
		prefix := text[:loc[0]]
		qualified := false
		for _, kind := range []string{"left", "right", "inner", "outer", "cross"} {
			if strings.HasSuffix(prefix, kind) {
				qualified = true
				break
			}
		}
		if qualified {
			continue
		}
		b.WriteString(text[last:loc[0]])
		b.WriteString("\njoin")
		last = loc[1]
	}
	b.WriteString(text[last:])
	// Keep SQL from ending the markdown code block early.
	return strings.ReplaceAll(b.String(), "```", "'''")
}

func cardMarkdown(content string) map[string]any {
	return map[string]any{"tag": "markdown", "content": content}
}
func cardHR() map[string]any { return map[string]any{"tag": "hr"} }

func slowQueryTicket(url string) string {
	if url == "" {
		return "-"
	}
	if strings.HasPrefix(url, "http") {
		return "[單號](" + url + ")"
	}
	return url
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// cardCollapsible is a card JSON 2.0 collapsible panel, collapsed by default.
func cardCollapsible(title string, elements []any) map[string]any {
	return map[string]any{
		"tag":      "collapsible_panel",
		"expanded": false,
		"header": map[string]any{
			"title":               map[string]any{"tag": "markdown", "content": title},
			"vertical_align":      "center",
			"icon":                map[string]any{"tag": "standard_icon", "token": "down-small-ccm_outlined", "size": "16px 16px"},
			"icon_position":       "left",
			"icon_expanded_angle": -180,
		},
		"border":           map[string]any{"color": "grey", "corner_radius": "5px"},
		"vertical_spacing": "8px",
		"padding":          "2px 8px 2px 8px",
		"elements":         elements,
	}
}

func (l slowQueryCardLinks) sqlPanel(queryPattern, hash string, fullLen int) map[string]any {
	body := []string{"```sql\n" + slowQuerySQLPreview(queryPattern, fullLen) + "\n```"}
	if utf8.RuneCountInString(strings.Join(strings.Fields(queryPattern), " ")) > fullLen {
		body = append(body, fmt.Sprintf("<font color='grey'>SQL 超過 %d 字已截斷，全文請見</font>[大盤](%s)", fullLen, l.patternLink(hash)))
	}
	if hash != "" {
		body = append(body, "<font color='grey'>pattern_hash："+hash+"</font>")
	}
	return cardCollapsible("<font color='grey'>SQL</font>", []any{cardMarkdown(strings.Join(body, "\n"))})
}

// todoItem is a pattern that needs action: title, grey numbers, grey source
// and icon links, then the SQL in a collapsible panel. Digests carry no status menu.
func (l slowQueryCardLinks) todoItem(title, metrics, who, hash, queryPattern string, fullLen int) []any {
	info := title + "\n<font color='grey'>" + metrics + "</font>\n<font color='grey'>" + who + "</font>"
	if hash != "" {
		info += slowQueryLinkSeparator + strings.Join(l.links(hash), slowQueryLinkSeparator)
	}
	return []any{cardMarkdown(info), l.sqlPanel(queryPattern, hash, fullLen)}
}

// trackedLine renders an already-tracked pattern on a single line.
func (l slowQueryCardLinks) trackedLine(label string, parts []string, note, hash string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	line := label + slowQueryLinkSeparator + strings.Join(kept, " · ")
	if note != "" {
		line += slowQueryLinkSeparator + "<font color='grey'>" + note + "</font>"
	}
	if hash != "" {
		line += slowQueryLinkSeparator + l.links(hash)[0]
	}
	return line
}

func slowQueryStatMetrics(s model.SlowQueryDigestStat, period string) string {
	avg := 0.0
	if s.WindowCnt > 0 {
		avg = s.WindowSumMs / float64(s.WindowCnt) / 1000
	}
	persistent := ""
	if s.ActiveHours7d >= slowQueryPersistentHours7d {
		persistent = "（持續存在）"
	}
	return fmt.Sprintf("%s %d 次 · 平均 %.2fs · 最大 %.2fs · 7 天出現 %d/168 小時%s",
		period, s.WindowCnt, avg, s.WindowMaxMs/1000, s.ActiveHours7d, persistent)
}

func slowQueryTrend(s model.SlowQueryDigestStat, period string) string {
	if s.PrevWindowCnt == 0 {
		return fmt.Sprintf("%s %d 次（前 %s 0 次）", period, s.WindowCnt, period)
	}
	change := float64(s.WindowCnt-s.PrevWindowCnt) / float64(s.PrevWindowCnt) * 100
	return fmt.Sprintf("%s %d 次，較前 %s %+.0f%%", period, s.WindowCnt, period, change)
}

func (l slowQueryCardLinks) footer() map[string]any {
	legend := "📈 grafana"
	if l.maestroBase != "" {
		legend = "🛠 maestro · 📈 grafana"
	}
	return cardMarkdown("<font color='grey'>" + legend + "　|　</font>[狀態標記說明](" + slowQueryGuideURL + ") · [慢查詢大盤](" + slowQueryDashboardURL + ")")
}

// marshalSlowQueryCard is the JSON sent to Lark. HTML escaping is off so
// "<font>" is counted as sent, like Python's ensure_ascii=False; Go's compact
// separators make the size a little smaller than Python's measurement.
func marshalSlowQueryCard(card map[string]any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(card); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// countCardComponents counts nested components too (Lark's 200 limit does).
func countCardComponents(elements []any) int {
	total := 0
	for _, el := range elements {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := m["tag"]; !ok {
			continue
		}
		total++
		if children, ok := m["elements"].([]any); ok {
			total += countCardComponents(children)
		}
		if columns, ok := m["columns"].([]any); ok {
			total += countCardComponents(columns)
		}
	}
	return total
}

// buildSlowQueryCard assembles a JSON 2.0 card; when it exceeds the size or
// component limit, elements are dropped from the end and a hint is appended.
func (l slowQueryCardLinks) buildCard(title, template string, elements []any) map[string]any {
	footer := l.footer()
	card := func(els []any) map[string]any {
		body := append(append([]any{}, els...), cardHR(), footer)
		return map[string]any{
			"schema": "2.0",
			"config": map[string]any{"update_multi": true, "width_mode": "fill"},
			"header": map[string]any{"template": template, "title": map[string]any{"tag": "plain_text", "content": title}},
			"body":   map[string]any{"elements": body},
		}
	}
	tooBig := func(c map[string]any) bool {
		raw, _ := marshalSlowQueryCard(c)
		return len(raw) > slowQueryCardMaxBytes ||
			countCardComponents(c["body"].(map[string]any)["elements"].([]any)) > slowQueryCardMaxElements-1
	}
	els := append([]any{}, elements...)
	truncated := false
	for tooBig(card(els)) && len(els) > 1 {
		els = els[:len(els)-1]
		truncated = true
	}
	if truncated {
		els = append(els, cardMarkdown("<font color='grey'>內容過長已截斷，其餘請見</font>[慢查詢大盤]("+slowQueryDashboardURL+")"))
	}
	return card(els)
}

// formatSlowQueryDigest builds the daily / weekly digest card (no status menus:
// the 200-component limit; status is changed in maestro).
func (l slowQueryCardLinks) formatDigest(s slowQueryDigestSections, totalCnt int64, totalSec float64, period slowQueryDigestPeriod) map[string]any {
	p := period.label
	elements := []any{cardMarkdown(fmt.Sprintf("**%s**　**總筆數** %d　**總耗時** %.2fs", period.heading, totalCnt, totalSec))}

	todoBlock := func(title, label string, items []model.SlowQueryDigestStat, who func(model.SlowQueryDigestStat) string) {
		if len(items) == 0 {
			return
		}
		elements = append(elements, cardHR(), cardMarkdown(fmt.Sprintf("**%s（%d）**", title, len(items))))
		for i, st := range items {
			if i == slowQueryDigestTopN {
				break
			}
			elements = append(elements, l.todoItem(
				fmt.Sprintf("**%d. %s**　%s", i+1, label, orDash(st.Clusters)),
				slowQueryStatMetrics(st, p), who(st), st.PatternHash, st.QueryPattern, slowQueryDigestFullSQLLen)...)
		}
		if len(items) > slowQueryDigestTopN {
			elements = append(elements, cardMarkdown(fmt.Sprintf("<font color='grey'>其餘 %d 個請見</font>[慢查詢大盤](%s)", len(items)-slowQueryDigestTopN, slowQueryDashboardURL)))
		}
	}

	todoBlock("🔁 復發", "🔁 復發", s.regressed, func(st model.SlowQueryDigestStat) string {
		return orDash(st.Users) + " · 負責人 " + orDash(st.Owner) + " · " + slowQueryTicket(st.TicketURL)
	})
	todoBlock("🆕 新出現", "🆕 新出現", s.newPatterns, func(st model.SlowQueryDigestStat) string {
		return orDash(st.Users) + " · 首次出現 " + st.FirstSeen.Format("01-02 15:04")
	})
	todoBlock("🟡 待分類（依 "+p+" 總耗時）", "🟡 待分類", s.untriaged, func(st model.SlowQueryDigestStat) string {
		return orDash(st.Users) + " · 首次出現 " + st.FirstSeen.Format("01-02")
	})
	todoBlock("⏰ 靜音到期（已知但仍在出現，請重新確認）", "⏰ 靜音到期", s.muteExpired, func(st model.SlowQueryDigestStat) string {
		return orDash(st.Users) + " · 原因 " + orDash(st.Note)
	})

	var tracked []string
	for _, st := range s.optimizing {
		note := ""
		if st.ActiveHours7d == 0 {
			note = "7 天未出現，可考慮標 resolved"
		}
		tracked = append(tracked, l.trackedLine("🔧 **處理中**",
			[]string{orDash(st.Clusters), orDash(st.Owner), slowQueryTicket(st.TicketURL), slowQueryTrend(st, p)}, note, st.PatternHash))
	}
	if len(s.known) > 0 {
		var knownCnt int64
		for _, st := range s.known {
			knownCnt += st.WindowCnt
		}
		tracked = append(tracked, fmt.Sprintf("✅ **已知可忽略** %d 個，%s 共 %d 次（不列出）", len(s.known), p, knownCnt))
	}
	if len(tracked) > 0 {
		elements = append(elements, cardHR(), cardMarkdown("**已在追蹤**　<font color='grey'>不需處理</font>"), cardMarkdown(strings.Join(tracked, "\n")))
	}
	if len(elements) == 1 {
		elements = append(elements, cardMarkdown("沒有需要注意的慢查詢 pattern。"))
	}
	template := "blue"
	if len(s.regressed) > 0 {
		template = "red"
	} else if len(s.newPatterns) > 0 {
		template = "orange"
	}
	return l.buildCard(period.title, template, elements)
}
