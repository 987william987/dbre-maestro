package model

import (
	"math"
	"testing"
)

func ptr[T any](v T) *T { return &v }

// The fragmentation ratio tells a DBA how much of a table is reclaimable. MySQL sizes exclude DATA_FREE,
// PostgreSQL sizes include the bloat, so the same formula for both would overstate MySQL.
func TestFillFragmentationRatios(t *testing.T) {
	near := func(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 0.0001 }

	mysql := DBObjectSnapshot{Engine: "mysql", DataSizeBytes: 60, IndexSizeBytes: 20, FragmentationBytes: ptr(int64(20))}
	mysql.FillFragmentationRatios()
	if !near(mysql.FragmentationRatio, 0.2) || mysql.TableFragmentationRatio != nil || mysql.IndexFragmentationRatio != nil {
		t.Errorf("mysql: ratio = %v (want 20 / (60+20+20)), table/index must stay empty: %v %v", mysql.FragmentationRatio, mysql.TableFragmentationRatio, mysql.IndexFragmentationRatio)
	}

	pg := DBObjectSnapshot{Engine: "postgres", DataSizeBytes: 100, IndexSizeBytes: 50, FragmentationBytes: ptr(int64(75)), IndexFragmentationBytes: ptr(int64(15))}
	pg.FillFragmentationRatios()
	if !near(pg.FragmentationRatio, 0.5) || !near(pg.TableFragmentationRatio, 0.6) || !near(pg.IndexFragmentationRatio, 0.3) {
		t.Errorf("postgres: total %v table %v index %v, want 0.5 / 0.6 / 0.3", pg.FragmentationRatio, pg.TableFragmentationRatio, pg.IndexFragmentationRatio)
	}

	// Not measured stays empty: the page must show "—", not 0%.
	unmeasured := DBObjectSnapshot{Engine: "postgres", DataSizeBytes: 100}
	unmeasured.FillFragmentationRatios()
	if unmeasured.FragmentationRatio != nil {
		t.Errorf("unmeasured table reports a ratio: %v", *unmeasured.FragmentationRatio)
	}

	empty := DBObjectSnapshot{Engine: "mysql", FragmentationBytes: ptr(int64(0))}
	empty.FillFragmentationRatios()
	if !near(empty.FragmentationRatio, 0) {
		t.Errorf("empty table: ratio = %v, want 0", empty.FragmentationRatio)
	}
}
