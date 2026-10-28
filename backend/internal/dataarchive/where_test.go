package dataarchive

import (
	"errors"
	"strings"
	"testing"
)

var spotOrderColumns = []string{"id", "account_id", "cum_fill_size", "status", "created_time"}

// The normalized condition is what pt-archiver runs; it must keep the same
// meaning as what the user wrote, including relative-time expressions that
// scheduled runs rely on.
func TestNormalizeWhereAcceptsArchiveConditions(t *testing.T) {
	cases := []struct {
		name string
		expr string
		want string
	}{
		{"spot_order script", "account_id IN (1, 2, 3) AND cum_fill_size = 0 AND status = 5 AND created_time <= 1790070480000",
			"`account_id` IN (1,2,3) AND `cum_fill_size`=0 AND `status`=5 AND `created_time`<=1790070480000"},
		{"relative time", "created_time < UNIX_TIMESTAMP(NOW() - INTERVAL 90 DAY) * 1000",
			"`created_time`<UNIX_TIMESTAMP(DATE_SUB(NOW(), INTERVAL 90 DAY))*1000"},
		{"table qualified column", "spot_order.status = 5", "`spot_order`.`status`=5"},
		{"case insensitive column", "STATUS = 5", "`STATUS`=5"},
		{"string literal with comment-like text", "status = 5 OR account_id = '--#/*'", "`status`=5 OR `account_id`=_UTF8MB4'--#/*'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeWhere(tc.expr, "spot_order", spotOrderColumns)
			if err != nil {
				t.Fatalf("NormalizeWhere(%q) error = %v", tc.expr, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeWhere(%q) = %q, want %q", tc.expr, got, tc.want)
			}
			// Re-validating the stored condition must accept it unchanged.
			again, err := NormalizeWhere(got, "spot_order", spotOrderColumns)
			if err != nil || again != got {
				t.Fatalf("normalized condition is not stable: %q -> %q (%v)", got, again, err)
			}
		})
	}
}

// Every rejection guards against archiving (deleting) rows the user did not
// mean to select, or against a filter that blocks or escapes the source table.
func TestNormalizeWhereRejectsUnsafeConditions(t *testing.T) {
	cases := []struct {
		name string
		expr string
		code string
	}{
		{"empty", "   ", WhereEmpty},
		{"too long", "status = 5 AND " + strings.Repeat("status = 5 AND ", 300) + "status = 5", WhereTooLong},
		{"always true", "1=1", WhereNoColumn},
		{"bare true", "TRUE", WhereNoColumn},
		{"line comment", "status = 5 -- AND created_time < 1", WhereComment},
		{"hash comment", "status = 5 # x", WhereComment},
		{"executable comment", "status = 5 /*!50000 OR 1=1 */", WhereComment},
		{"smuggled ORDER BY", "status = 5) ORDER BY (id", WhereExtraClause},
		{"smuggled GROUP BY", "status = 5) GROUP BY (id", WhereExtraClause},
		{"smuggled UNION", "status = 5) UNION SELECT 1 FROM dual WHERE (1", WhereExtraClause},
		{"second statement", "status = 5); DELETE FROM spot_order WHERE (1", WhereExtraClause},
		{"unbalanced", "status = 5)", WhereSyntax},
		{"subquery", "account_id IN (SELECT id FROM spot_account)", WhereSubquery},
		{"exists", "EXISTS (SELECT 1)", WhereSubquery},
		{"aggregate", "status = MAX(status)", WhereAggregate},
		{"user variable", "status = @target", WhereVariable},
		{"system variable", "status = @@max_connections", WhereVariable},
		{"sleep", "status = 5 AND SLEEP(1) = 0", WhereForbiddenFunction},
		{"get_lock", "GET_LOCK('x', 10) = 1 AND status = 5", WhereForbiddenFunction},
		{"unknown column", "deleted_at IS NULL", WhereUnknownColumn},
		{"other table", "spot_account.is_system_account = 1", WhereForeignTable},
		{"schema qualified", "other_db.spot_order.status = 5", WhereForeignTable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeWhere(tc.expr, "spot_order", spotOrderColumns)
			var vErr *ValidationError
			if !errors.As(err, &vErr) || vErr.Code != tc.code {
				t.Fatalf("NormalizeWhere(%q) = %q, %v; want code %s", tc.expr, got, err, tc.code)
			}
		})
	}
}
