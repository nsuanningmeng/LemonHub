package model

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const MCPAdminMaxResponseBytes = 64 << 10

// SQL only substitutes this value for scalars that cannot fit on the wire.
// A legacy row containing the marker itself also fails closed.
const oversizedCatalogField = "[MCP catalog value exceeds the response limit]"

func catalogByteLength(column string, jsonColumn bool) string {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		// SQLite TEXT length and substr stop at embedded NUL; BLOB length does not.
		return "LENGTH(CAST(" + column + " AS BLOB))"
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		if jsonColumn {
			column = "CAST(" + column + " AS CHAR)"
		}
		return "LENGTH(" + column + ")"
	default:
		if jsonColumn {
			column = "CAST(" + column + " AS TEXT)"
		}
		return "OCTET_LENGTH(" + column + ")"
	}
}

// All column names originate in the compiled catalog, never in a request.
// Return the original value in full or refuse the field before driver transfer.
func boundedCatalogText(column string, limit int) string {
	_, alias, qualified := strings.Cut(column, ".")
	if !qualified {
		alias = column
	}
	return "CASE WHEN " + catalogByteLength(column, false) + " > " + strconv.Itoa(limit) +
		" THEN '" + oversizedCatalogField + "' ELSE " + column + " END AS " + alias
}

// JSON encoding replaces invalid UTF-8. Check the actual database values
// before encoding or computing a revision so two distinct rows cannot alias.
func ValidateMCPAdminCatalogRow(value any) error {
	var fields []string
	switch row := value.(type) {
	case *SubscriptionPlan:
		fields = []string{row.Title, row.Subtitle, row.Currency, row.DurationUnit, row.StripePriceId, row.CreemProductId,
			row.WaffoPancakeProductId, row.UpgradeGroup, row.DowngradeGroup, row.QuotaResetPeriod}
	case *UserSubscription:
		fields = []string{row.Status, row.Source, row.UpgradeGroup, row.PrevUserGroup, row.DowngradeGroup}
	case *Vendor:
		fields = []string{row.Name, row.Description, row.Icon}
	case *Model:
		fields = []string{row.ModelName, row.Description, row.Icon, row.Tags}
		// A hidden endpoint mapping is read-only, and its marker is never
		// a valid endpoint list. Its textual content still must be lossless.
		if !utf8.ValidString(row.Endpoints) || strings.IndexByte(row.Endpoints, 0) >= 0 {
			return errors.New("catalog endpoint mapping cannot be represented")
		}
	case *PrefillGroup:
		fields = []string{row.Name, row.Type, row.Description}
		if !utf8.Valid(row.Items) {
			return errors.New("catalog items cannot be represented")
		}
	}
	return validateMCPAdminCatalogText(fields...)
}

func validateMCPAdminCatalogText(fields ...string) error {
	for _, field := range fields {
		if field == oversizedCatalogField || !utf8.ValidString(field) || strings.IndexByte(field, 0) >= 0 {
			return errors.New("catalog field cannot be represented")
		}
	}
	return nil
}

// Scan the same bounded page the dashboard would return, stopping as soon as
// the rows cannot fit in an MCP response. The query must bound each variable-
// length column: even one legacy row may contain more text than the budget.
func readMCPAdminRows[T any](query *gorm.DB) ([]*T, error) {
	rows, err := query.Model(new(T)).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []*T{}
	remaining := MCPAdminMaxResponseBytes
	for rows.Next() {
		row := new(T)
		if err := query.ScanRows(rows, row); err != nil {
			return nil, err
		}
		if err := ValidateMCPAdminCatalogRow(row); err != nil {
			return nil, err
		}
		encoded, err := common.Marshal(row)
		if err != nil {
			return nil, err
		}
		remaining -= len(encoded) + 1
		if remaining < 0 {
			return nil, errors.New("dashboard catalog page exceeds response budget")
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
