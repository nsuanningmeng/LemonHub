package model

// mysqlExactColumn returns the bytes compared by an in-memory Go key, even
// on older GBK or Big5 tables. Only pass trusted SQL column identifiers.
func mysqlExactColumn(column string) string {
	return "CAST(CONVERT(" + column + " USING utf8mb4) AS BINARY)"
}
