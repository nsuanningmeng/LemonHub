package model

import (
	"database/sql"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// AutoMigrate would narrow custom wider columns. On SQLite even a harmless
// VARCHAR length change rebuilds the table, dropping triggers and indexes.
type channelWithExistingGroup struct {
	Channel
	Group string `gorm:"column:group;-:migration"`
}

func (channelWithExistingGroup) TableName(namer schema.Namer) string {
	return namer.TableName("Channel")
}

func migrateChannelTable(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&Channel{}) {
		return m.CreateTable(&Channel{})
	}
	if !m.HasColumn(&Channel{}, "group") {
		if err := m.AddColumn(&Channel{}, "Group"); err != nil {
			return err
		}
	} else if db.Dialector.Name() != "sqlite" {
		// Keep metadata reads and DDL on one connection. MySQL escaping
		// rules depend on the current session's SQL mode.
		if err := db.Connection(func(conn *gorm.DB) error {
			return ensureChannelGroupWidth(conn.Session(&gorm.Session{NewDB: true}), true)
		}); err != nil {
			return err
		}
	}
	return db.AutoMigrate(&channelWithExistingGroup{})
}

// PostgreSQL retains defaults and nullability on ALTER TYPE. MySQL MODIFY
// requires the full definition, including attributes that differ from table
// defaults. Only widen an existing short VARCHAR. Never reinterpret a custom
// TEXT column, count characters in every row, or shrink an already wide column.
func ensureChannelGroupWidth(db *gorm.DB, allowMigration bool) error {
	table := db.NamingStrategy.TableName("Channel")
	var col struct {
		Kind, Collation, CollationSchema  string
		Width                             sql.NullInt64
		Charset, Nullable, Comment, Extra string
		Initial                           sql.NullString
		NoBackslashEscapes                bool
	}
	var query string
	switch db.Dialector.Name() {
	case "postgres":
		query = `SELECT udt_name AS kind, character_maximum_length AS width,
			collation_name AS collation, collation_schema
			FROM information_schema.columns WHERE table_schema = current_schema()
			AND table_name = ? AND column_name = 'group'`
	case "mysql":
		query = `SELECT DATA_TYPE AS kind, CHARACTER_MAXIMUM_LENGTH AS width,
			CHARACTER_SET_NAME AS charset, COLLATION_NAME AS collation, IS_NULLABLE AS nullable,
			COLUMN_DEFAULT AS initial, COLUMN_COMMENT AS comment, EXTRA AS extra,
			FIND_IN_SET('NO_BACKSLASH_ESCAPES', @@SESSION.sql_mode) > 0 AS no_backslash_escapes
			FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE()
			AND TABLE_NAME = ? AND COLUMN_NAME = 'group'`
	default:
		return fmt.Errorf("unsupported channels.group dialect %q", db.Dialector.Name())
	}
	result := db.Raw(query, table).Scan(&col)
	if result.Error != nil {
		return fmt.Errorf("inspect channels.group: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("expected one channels.group column, found %d", result.RowsAffected)
	}
	switch strings.ToLower(col.Kind) {
	case "text", "mediumtext", "longtext":
		return nil
	case "varchar":
		if !col.Width.Valid && db.Dialector.Name() == "postgres" {
			return nil // Unbounded VARCHAR.
		}
		if col.Width.Int64 <= 0 {
			return fmt.Errorf("cannot verify channels.group VARCHAR length")
		}
		if col.Width.Int64 >= maxChannelGroupChars {
			return nil
		}
	default:
		return fmt.Errorf("unsupported channels.group column type %q", col.Kind)
	}
	if !allowMigration {
		return fmt.Errorf("channels.group capacity is %d characters; upgrade the primary node before this node", col.Width.Int64)
	}

	quotedTable := db.Statement.Quote(clause.Table{Name: table})
	quotedGroup := db.Statement.Quote(clause.Column{Name: "group"})
	if db.Dialector.Name() == "postgres" {
		ddl := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE VARCHAR(%d)", quotedTable, quotedGroup, maxChannelGroupChars)
		if col.Collation != "" {
			ddl += " COLLATE " + db.Statement.Quote(clause.Column{Table: col.CollationSchema, Name: col.Collation})
		}
		return db.Exec(ddl).Error
	}
	if col.Charset == "" || col.Collation == "" || col.Extra != "" || (col.Nullable != "YES" && col.Nullable != "NO") {
		return fmt.Errorf("cannot safely reproduce MySQL channels.group attributes; widen this column manually")
	}
	ddl := fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s VARCHAR(%d) CHARACTER SET %s COLLATE %s",
		quotedTable, quotedGroup, maxChannelGroupChars,
		db.Statement.Quote(clause.Column{Name: col.Charset}),
		db.Statement.Quote(clause.Column{Name: col.Collation}))
	if col.Nullable == "NO" {
		ddl += " NOT NULL"
	}
	if col.Initial.Valid {
		ddl += " DEFAULT " + mysqlColumnLiteral(col.Initial.String, col.NoBackslashEscapes)
	}
	if col.Comment != "" {
		ddl += " COMMENT " + mysqlColumnLiteral(col.Comment, col.NoBackslashEscapes)
	}
	return db.Exec(ddl).Error
}

// MySQL DDL does not accept bound parameters for DEFAULT and COMMENT.
func mysqlColumnLiteral(value string, noBackslashEscapes bool) string {
	if !noBackslashEscapes {
		value = strings.ReplaceAll(value, `\`, `\\`)
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
