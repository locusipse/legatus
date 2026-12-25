// Package sqlitecheck opens a SQLite database read-only and checks its
// integrity. It is the one place that uses a SQLite driver.
package sqlitecheck

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver" // the database/sql driver, pure Go
)

// wait bounds the check of one database.
const wait = 10 * time.Minute

// Check runs PRAGMA integrity_check on the database at path, an absolute
// path. A write-ahead log beside it is read with it. The database is opened
// read-only.
func Check(ctx context.Context, path string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("check %s: %w", path, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	if len(lines) != 1 || lines[0] != "ok" {
		return fmt.Errorf("%s is damaged: %v", path, lines)
	}
	return nil
}
