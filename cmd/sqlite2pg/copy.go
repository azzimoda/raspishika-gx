// Copy logic for the one-shot SQLite -> PostgreSQL data transfer behind
// cmd/sqlite2pg. Kept in its own file so it can be tested against SQLite
// targets without a live PostgreSQL server.
package main

import (
	"fmt"
	"strings"

	"github.com/azzimoda/raspishika-gx/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// copyTables lists the application tables in foreign-key safe order:
// broadcast_logs references broadcast_task_logs and recent_teachers
// references chats, so parents are copied before their children.
var copyTables = []string{
	"chats",
	"schedules",
	"broadcast_task_logs",
	"broadcast_logs",
	"update_logs",
	"recent_teachers",
	"broadcast_jobs",
}

type options struct {
	batch    int
	truncate bool
}

// copyDatabase copies every table from src into dst inside one transaction.
// Rows keep their ids; conflicting rows are skipped, so a re-run after a
// partial failure converges instead of duplicating. Identity sequences on
// PostgreSQL are advanced past the copied maxima afterwards, because explicit
// id inserts do not move them.
func copyDatabase(src, dst *gorm.DB, opts options) error {
	if opts.batch <= 0 {
		opts.batch = 500
	}
	return dst.Transaction(func(tx *gorm.DB) error {
		if opts.truncate {
			if err := truncateAll(tx); err != nil {
				return fmt.Errorf("truncate: %w", err)
			}
		}
		copiers := []struct {
			table string
			copy  func() (int, error)
		}{
			{"chats", func() (int, error) { return copyRows[model.Chat](src, tx, opts.batch) }},
			{"schedules", func() (int, error) { return copyRows[model.Schedule](src, tx, opts.batch) }},
			{"broadcast_task_logs", func() (int, error) { return copyRows[model.BroadcastTaskLog](src, tx, opts.batch) }},
			{"broadcast_logs", func() (int, error) { return copyRows[model.BroadcastLog](src, tx, opts.batch) }},
			{"update_logs", func() (int, error) { return copyRows[model.UpdateLog](src, tx, opts.batch) }},
			{"recent_teachers", func() (int, error) { return copyRows[model.RecentTeacher](src, tx, opts.batch) }},
			{"broadcast_jobs", func() (int, error) { return copyRows[model.BroadcastJob](src, tx, opts.batch) }},
		}
		for _, c := range copiers {
			if _, err := c.copy(); err != nil {
				return fmt.Errorf("copy %s: %w", c.table, err)
			}
		}
		if dst.Dialector.Name() == "postgres" {
			if err := resetSequences(tx); err != nil {
				return fmt.Errorf("reset sequences: %w", err)
			}
		}
		return nil
	})
}

// copyRows reads all rows of one model from src and inserts them into tx in
// batches, preserving ids and skipping rows that already exist.
func copyRows[T any](src, tx *gorm.DB, batch int) (int, error) {
	var rows []T
	if err := src.Find(&rows).Error; err != nil {
		return 0, err
	}
	for i := 0; i < len(rows); i += batch {
		end := min(i+batch, len(rows))
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
			CreateInBatches(rows[i:end], batch).Error; err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

func truncateAll(tx *gorm.DB) error {
	stmt := "TRUNCATE TABLE "
	for i, table := range copyTables {
		if i > 0 {
			stmt += ", "
		}
		stmt += table
	}
	stmt += " RESTART IDENTITY CASCADE"
	return tx.Exec(stmt).Error
}

func resetSequences(tx *gorm.DB) error {
	for _, table := range copyTables {
		stmt := fmt.Sprintf(
			"SELECT setval(pg_get_serial_sequence('%s', 'id'), COALESCE((SELECT MAX(id) FROM %s), 1))",
			table, table)
		if err := tx.Exec(stmt).Error; err != nil {
			return fmt.Errorf("setval %s: %w", table, err)
		}
	}
	return nil
}

type tableStats struct {
	Count int64
	MaxID int64
}

// tableStatsOf returns the row count and highest id of one table.
func tableStatsOf(db *gorm.DB, table string) (tableStats, error) {
	var row struct {
		Count int64
		MaxID *int64
	}
	if err := db.Table(table).Select("COUNT(*) AS count, MAX(id) AS max_id").Scan(&row).Error; err != nil {
		return tableStats{}, err
	}
	stats := tableStats{Count: row.Count}
	if row.MaxID != nil {
		stats.MaxID = *row.MaxID
	}
	return stats, nil
}

// verify compares row counts and max ids of every copied table between src
// and dst and returns an error listing all mismatches.
func verify(src, dst *gorm.DB) error {
	var mismatches []string
	for _, table := range copyTables {
		want, err := tableStatsOf(src, table)
		if err != nil {
			return fmt.Errorf("stats %s on source: %w", table, err)
		}
		got, err := tableStatsOf(dst, table)
		if err != nil {
			return fmt.Errorf("stats %s on target: %w", table, err)
		}
		if want != got {
			mismatches = append(mismatches,
				fmt.Sprintf("%s: source count=%d max_id=%d, target count=%d max_id=%d",
					table, want.Count, want.MaxID, got.Count, got.MaxID))
		}
	}
	if len(mismatches) > 0 {
		return fmt.Errorf("verification failed:\n%s", strings.Join(mismatches, "\n"))
	}
	return nil
}
