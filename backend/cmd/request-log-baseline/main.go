package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

type requestLog struct {
	Message    string `json:"msg"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	PageRoute  string `json:"page_route"`
	PageView   string `json:"page_view"`
	Status     int    `json:"status"`
	Bytes      int64  `json:"bytes"`
	DurationMS int64  `json:"duration_ms"`
}

type metric struct {
	count, errors int
	durations     []int64
	bytes         []int64
}

func main() {
	inputPath := flag.String("input", "-", "JSON request log file, or - for stdin")
	flag.Parse()
	var input io.Reader = os.Stdin
	if *inputPath != "-" {
		file, err := os.Open(*inputPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer file.Close()
		input = file
	}
	metrics, pageViews, skipped, err := collect(input)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("| Page route | API | Requests | Errors | p50 ms | p95 ms | Avg bytes | p95 bytes |")
	fmt.Println("|---|---|---:|---:|---:|---:|---:|---:|")
	keys := make([]string, 0, len(metrics))
	for key := range metrics {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.SplitN(key, "\t", 2)
		item := metrics[key]
		fmt.Printf("| %s | %s | %d | %d | %d | %d | %d | %d |\n", parts[0], parts[1], item.count, item.errors, percentile(item.durations, 50), percentile(item.durations, 95), average(item.bytes), percentile(item.bytes, 95))
	}
	fmt.Println("\n| Page route | Page views | Requests/view p50 | Requests/view p95 |")
	fmt.Println("|---|---:|---:|---:|")
	pages := make([]string, 0, len(pageViews))
	for page := range pageViews {
		pages = append(pages, page)
	}
	sort.Strings(pages)
	for _, page := range pages {
		counts := make([]int64, 0, len(pageViews[page]))
		for _, count := range pageViews[page] {
			counts = append(counts, int64(count))
		}
		fmt.Printf("| %s | %d | %d | %d |\n", page, len(counts), percentile(counts, 50), percentile(counts, 95))
	}
	if skipped > 0 {
		fmt.Fprintf(os.Stderr, "skipped_lines=%d\n", skipped)
	}
}

func collect(reader io.Reader) (map[string]*metric, map[string]map[string]int, int, error) {
	result := map[string]*metric{}
	pageViews := map[string]map[string]int{}
	skipped := 0
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		start := strings.IndexByte(line, '{')
		if start < 0 {
			skipped++
			continue
		}
		var entry requestLog
		if err := json.Unmarshal([]byte(line[start:]), &entry); err != nil || entry.Message != "request complete" {
			skipped++
			continue
		}
		page := normalizePath(entry.PageRoute)
		if page == "" {
			page = "(unknown)"
		}
		if entry.PageView != "" {
			if pageViews[page] == nil {
				pageViews[page] = map[string]int{}
			}
			pageViews[page][entry.PageView]++
		}
		api := strings.TrimSpace(entry.Method) + " " + normalizePath(entry.Path)
		key := page + "\t" + api
		item := result[key]
		if item == nil {
			item = &metric{}
			result[key] = item
		}
		item.count++
		if entry.Status >= 400 {
			item.errors++
		}
		item.durations = append(item.durations, entry.DurationMS)
		item.bytes = append(item.bytes, entry.Bytes)
	}
	return result, pageViews, skipped, scanner.Err()
}

func normalizePath(value string) string {
	value = strings.SplitN(strings.TrimSpace(value), "?", 2)[0]
	if value == "" {
		return ""
	}
	parts := strings.Split(value, "/")
	for i, part := range parts {
		upper := strings.ToUpper(part)
		if _, err := strconv.ParseUint(part, 10, 64); err == nil || strings.HasPrefix(upper, "TK-") || strings.HasPrefix(upper, "CP-") || part == "[redacted]" {
			parts[i] = ":id"
		}
	}
	return strings.Join(parts, "/")
}

func percentile(values []int64, percent int) int64 {
	if len(values) == 0 {
		return 0
	}
	ordered := append([]int64(nil), values...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := (percent*len(ordered)+99)/100 - 1
	return ordered[index]
}

func average(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var total int64
	for _, value := range values {
		total += value
	}
	return total / int64(len(values))
}
