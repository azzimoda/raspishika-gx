package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/pkg/database"
	"github.com/azzimoda/raspishika-gx/pkg/testutil"

	"gorm.io/gorm"
)

func openMigratedSQLite(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := database.Open(database.Config{
		File:          path,
		MigrationsDir: "migrations",
		Driver:        "sqlite3",
		AutoMigrate:   true,
	})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	return db
}

// seedSource fills src with one row per table, an explicit large schedule id
// and both naive (pre-Aug-2026, UTC) and offset (post-Aug-2026) timestamps.
func seedSource(t *testing.T, src *gorm.DB) {
	t.Helper()
	// chats: naive timestamp, as written by the pre-2026-08 bot.
	if err := src.Exec(`INSERT INTO chats
		(id, tg_chat_id, platform, username, "group", pair_sending, access, created_at, updated_at)
		VALUES (11, 700001, 'telegram', 'alice', 'АиЭС', 1, 0,
		'2025-05-19 08:39:44.000', '2025-05-19 08:39:44.000')`).Error; err != nil {
		t.Fatalf("seed chat naive: %v", err)
	}
	// chats: offset timestamp, as written by the current bot.
	if err := src.Exec(`INSERT INTO chats
		(id, tg_chat_id, platform, "group", created_at, updated_at)
		VALUES (12, 700002, 'vk', 'НГО',
		'2026-08-19 00:23:59.86550474+05:00', '2026-08-19 00:23:59.86550474+05:00')`).Error; err != nil {
		t.Fatalf("seed chat offset: %v", err)
	}
	if err := src.Exec(`INSERT INTO schedules
		(id, cache_key, data, created_at, updated_at)
		VALUES (897802, 'k1', '{}', '2026-03-01 15:44:28', '2026-03-01 15:44:28')`).Error; err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	if err := src.Exec(`INSERT INTO broadcast_task_logs
		(id, kind, elapsed, "groups", created_at)
		VALUES (21, 'daily', 100, 3, '2026-08-19 00:23:59.86550474+05:00')`).Error; err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if err := src.Exec(`INSERT INTO broadcast_logs
		(id, broadcast_task_log_id, chat_id, "group", created_at)
		VALUES (31, 21, 11, 'АиЭС', '2026-08-19 00:23:59.86550474+05:00')`).Error; err != nil {
		t.Fatalf("seed broadcast log: %v", err)
	}
	if err := src.Exec(`INSERT INTO update_logs
		(id, chat_id, kind, message_id, data, elapsed, "group_or_teacher", cached, created_at)
		VALUES (41, 11, 'message', 42, 'hi', 7, 'АиЭС', 0, '2026-08-19 00:23:59.86550474+05:00')`).Error; err != nil {
		t.Fatalf("seed update log: %v", err)
	}
	if err := src.Exec(`INSERT INTO recent_teachers
		(id, chat_id, teacher_id, teacher_name, created_at)
		VALUES (51, 11, 't1', 'Teacher One', '2026-08-19 00:23:59.86550474+05:00')`).Error; err != nil {
		t.Fatalf("seed recent teacher: %v", err)
	}
}

// TestCopyDatabaseSQLiteToSQLite copies between two migrated SQLite databases
// and checks id preservation, timestamp interpretation and idempotence. The
// PostgreSQL path shares the same code; the PG-only sequence reset is covered
// by TestCopyDatabaseToPostgres.
func TestCopyDatabaseSQLiteToSQLite(t *testing.T) {
	testutil.MoveToProjectRoot()
	dir := t.TempDir()
	src := openMigratedSQLite(t, filepath.Join(dir, "src.db"))
	dst := openMigratedSQLite(t, filepath.Join(dir, "dst.db"))
	seedSource(t, src)

	if err := copyDatabase(src, dst, options{batch: 2}); err != nil {
		t.Fatalf("copyDatabase: %v", err)
	}
	if err := verify(src, dst); err != nil {
		t.Fatalf("verify after copy: %v", err)
	}

	// Explicit ids survive, including the far-out schedules id.
	var schedule model.Schedule
	if err := dst.Where("cache_key = ?", "k1").First(&schedule).Error; err != nil {
		t.Fatalf("read schedule: %v", err)
	}
	if schedule.ID != 897802 {
		t.Fatalf("schedule id = %d, want 897802", schedule.ID)
	}

	// Naive timestamps are interpreted as UTC.
	var naive model.Chat
	if err := dst.Where("tg_chat_id = ?", model.ChatID(700001)).First(&naive).Error; err != nil {
		t.Fatalf("read naive chat: %v", err)
	}
	wantNaive := time.Date(2025, 5, 19, 8, 39, 44, 0, time.UTC)
	if !naive.CreatedAt.Equal(wantNaive) {
		t.Fatalf("naive created_at = %v, want %v", naive.CreatedAt, wantNaive)
	}

	// Offset timestamps keep their instant.
	var offset model.Chat
	if err := dst.Where("tg_chat_id = ?", model.ChatID(700002)).First(&offset).Error; err != nil {
		t.Fatalf("read offset chat: %v", err)
	}
	wantOffset := time.Date(2026, 8, 18, 19, 23, 59, 865504740, time.UTC)
	if !offset.CreatedAt.Equal(wantOffset) {
		t.Fatalf("offset created_at = %v, want %v", offset.CreatedAt, wantOffset)
	}

	// A second run is a no-op (ON CONFLICT DO NOTHING keeps counts stable).
	if err := copyDatabase(src, dst, options{batch: 2}); err != nil {
		t.Fatalf("second copyDatabase: %v", err)
	}
	if err := verify(src, dst); err != nil {
		t.Fatalf("verify after second copy: %v", err)
	}
}

// TestCopyDatabaseToPostgres copies a seeded SQLite database into a live
// PostgreSQL server (TEST_POSTGRES_DSN) and checks that identity sequences
// were advanced past the copied ids.
func TestCopyDatabaseToPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping postgres copy test")
	}
	testutil.MoveToProjectRoot()
	cfg := database.Config{Driver: "postgres", MigrationsDir: "migrations", AutoMigrate: true}
	for _, kv := range strings.Fields(dsn) {
		key, value, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		switch key {
		case "host":
			cfg.Host = value
		case "port":
			cfg.Port = value
		case "user":
			cfg.User = value
		case "password":
			cfg.Password = value
		case "dbname":
			cfg.Name = value
		case "sslmode":
			cfg.SSLMode = value
		default:
			t.Fatalf("unknown DSN key %q", key)
		}
	}
	if cfg.Host == "" || cfg.Port == "" || cfg.User == "" || cfg.Name == "" {
		t.Skipf("incomplete DSN %q", dsn)
	}
	dst, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}

	dir := t.TempDir()
	src := openMigratedSQLite(t, filepath.Join(dir, "src.db"))
	seedSource(t, src)

	cleanup := func() {
		dst.Exec(`DELETE FROM recent_teachers WHERE chat_id IN (SELECT id FROM chats WHERE platform = 'telegram' AND tg_chat_id IN (700001, 700002))`)
		dst.Exec(`DELETE FROM broadcast_logs WHERE id = 31`)
		dst.Exec(`DELETE FROM broadcast_task_logs WHERE id = 21`)
		dst.Exec(`DELETE FROM update_logs WHERE id = 41`)
		dst.Exec(`DELETE FROM schedules WHERE id = 897802`)
		dst.Exec(`DELETE FROM chats WHERE tg_chat_id IN (700001, 700002)`)
		_ = resetSequences(dst)
	}
	cleanup()
	t.Cleanup(cleanup)

	if err := copyDatabase(src, dst, options{batch: 2}); err != nil {
		t.Fatalf("copyDatabase to postgres: %v", err)
	}
	if err := verify(src, dst); err != nil {
		t.Fatalf("verify postgres copy: %v", err)
	}

	// The schedules identity must continue past 897802.
	probe := &model.Schedule{CacheKey: "probe", Data: "{}"}
	if err := dst.Create(probe).Error; err != nil {
		t.Fatalf("insert after copy (sequence not advanced?): %v", err)
	}
	if probe.ID <= 897802 {
		t.Fatalf("new schedule id = %d, want > 897802", probe.ID)
	}
	dst.Exec(`DELETE FROM schedules WHERE id = ?`, probe.ID)
}
