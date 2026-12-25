package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// The table of geller_fetch.py, as on an Android phone.
const sqliteSchema = `CREATE TABLE semantic_segment_table(
_id INTEGER PRIMARY KEY, timestamp_millis INTEGER NOT NULL DEFAULT 0,
database_id INTEGER NOT NULL DEFAULT 0, origin_id INTEGER, segment_id TEXT NOT NULL UNIQUE,
semantic_segment BLOB NOT NULL, obfuscated_gaia_id TEXT NOT NULL DEFAULT '',
shown_in_timeline INTEGER, is_finalized INTEGER,
start_timestamp_seconds INTEGER NOT NULL DEFAULT 0, end_timestamp_seconds INTEGER NOT NULL DEFAULT 0,
segment_type INTEGER NOT NULL DEFAULT 0, hierarchy_level INTEGER, fprint INTEGER)`

var sqliteColumns = []string{"_id", "timestamp_millis", "database_id", "origin_id", "segment_id", "semantic_segment",
	"obfuscated_gaia_id", "shown_in_timeline", "is_finalized", "start_timestamp_seconds", "end_timestamp_seconds",
	"segment_type", "hierarchy_level", "fprint"}

func quoteName(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// writeSQLite writes all columns that Google sends. A column that the table of
// the phone does not have is added.
func writeSQLite(path string, rows []segmentRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("cannot create sqlite output directory")
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(path), ".sqlite-")
	if err != nil {
		return fmt.Errorf("cannot create sqlite temporary directory")
	}
	defer os.RemoveAll(tmpDir)
	name := filepath.Join(tmpDir, "database")
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return fmt.Errorf("cannot create sqlite database")
	}
	defer db.Close()
	transaction, err := db.Begin()
	if err != nil {
		return fmt.Errorf("cannot create sqlite database")
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(sqliteSchema); err != nil {
		return fmt.Errorf("cannot create sqlite table")
	}
	known := map[string]bool{}
	for _, name := range sqliteColumns {
		known[name] = true
	}
	// Row numbers of two devices can be equal. The second one gets a new one.
	usedIDs := map[any]bool{}
	for _, row := range rows {
		values := map[string]any{}
		for _, item := range row.Columns {
			if item.Value == nil || item.Name == "" {
				continue
			}
			lower := strings.ToLower(item.Name)
			if !known[lower] {
				if _, err := transaction.Exec("ALTER TABLE semantic_segment_table ADD COLUMN " + quoteName(lower)); err != nil {
					return fmt.Errorf("cannot add sqlite column")
				}
				known[lower] = true
			}
			values[lower] = item.Value
		}
		if _, ok := values["database_id"]; !ok {
			values["database_id"] = int64(row.DatabaseID)
		}
		if id, ok := values["_id"]; ok {
			if usedIDs[id] {
				delete(values, "_id")
			}
			usedIDs[id] = true
		}
		names := make([]string, 0, len(values))
		marks := make([]string, 0, len(values))
		arguments := make([]any, 0, len(values))
		for name, value := range values {
			names = append(names, quoteName(name))
			marks = append(marks, "?")
			arguments = append(arguments, value)
		}
		insert := "INSERT OR REPLACE INTO semantic_segment_table(" + strings.Join(names, ",") + ") VALUES (" + strings.Join(marks, ",") + ")"
		if _, err := transaction.Exec(insert, arguments...); err != nil {
			return fmt.Errorf("cannot insert sqlite row")
		}
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("cannot write sqlite database")
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("cannot close sqlite database")
	}
	if err := os.Chmod(name, 0600); err != nil {
		return fmt.Errorf("cannot set sqlite mode")
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("cannot install sqlite database")
	}
	return nil
}
