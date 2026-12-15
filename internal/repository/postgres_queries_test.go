package repository

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/pkg/database"
	"github.com/azzimoda/raspishika-gx/pkg/testutil"

	"gorm.io/gorm"
)

// openPostgresTestDB opens a migrated PostgreSQL database for the dialect
// tests in this package. It skips the test when TEST_POSTGRES_DSN is unset or
// incomplete, mirroring the older per-test parsing.
func openPostgresTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping postgres repository test")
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
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("failed to open/migrate database: %v", err)
	}
	return db
}

// TestPostgresQueries exercises the raw SQL behind the dashboard/stats queries
// against a live PostgreSQL server. The queries use `"group"` quoting, IS TRUE
// on booleans, string concatenation-free aggregations and to_char hour
// extraction — all dialect-sensitive and previously only reachable on SQLite.
//
// Rows are seeded inside a fixed 2026-06-01 window (UTC) so hour grouping is
// deterministic regardless of the server timezone. Cleanup removes every row
// by the seeded chat/task ids, so the test is re-runnable.
func TestPostgresQueries(t *testing.T) {
	db := openPostgresTestDB(t)
	ctx := context.Background()

	const platform = "vt" // test scope, never collides with real chats

	dayStart := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)
	at := func(hour int) time.Time { return dayStart.Add(time.Duration(hour) * time.Hour) }

	chats := []model.Chat{
		{PeerID: model.ChatID(2_000_001), Platform: platform, GroupName: strPtr("АиЭС"),
			DepartmentName: strPtrPG("Политехническое"), DailySendingTime: strPtrPG("08:00"),
			PairSending: true, ChangeAlert: true, DarkMode: true, Access: model.ChatAccessConfigAdmin},
		{PeerID: model.ChatID(2_000_002), Platform: platform, GroupName: strPtr("АиЭС"),
			DepartmentName: strPtrPG("Политехническое"), DailySendingTime: strPtrPG("08:00"),
			ChangeAlert: true, Access: model.ChatAccessAdminOnly},
		{PeerID: model.ChatID(2_000_003), Platform: platform, GroupName: strPtr("НГО"),
			DepartmentName: strPtrPG("НГО"), PairSending: true},
		{PeerID: model.ChatID(2_000_004), Platform: platform},
	}
	if err := db.Create(&chats).Error; err != nil {
		t.Fatalf("seed chats: %v", err)
	}
	c1, c2, c3, c4 := chats[0], chats[1], chats[2], chats[3]
	_ = c4

	tasks := []model.BroadcastTaskLog{
		{Kind: model.BDaily, Groups: 2, Elapsed: 1000, CreatedAt: at(5)},
		{Kind: model.BPair, Groups: 1, Elapsed: 2000, CreatedAt: at(6)},
	}
	if err := db.Create(&tasks).Error; err != nil {
		t.Fatalf("seed broadcast tasks: %v", err)
	}

	logs := []model.UpdateLog{
		{ChatID: c1.ID, Kind: "message", GroupOrTeacher: "АиЭС", Elapsed: 100, CreatedAt: at(5)},
		{ChatID: c1.ID, Kind: "callback_query", GroupOrTeacher: "АиЭС", IsCached: true, Elapsed: 300, Error: strPtrPG("boom"), CreatedAt: at(6)},
		{ChatID: c2.ID, Kind: "message", GroupOrTeacher: "НГО", Elapsed: 200, CreatedAt: at(7)},
		{ChatID: c3.ID, Kind: "keyboard", Elapsed: 50, Error: strPtrPG("boom"), CreatedAt: at(8)},
	}
	if err := db.Create(&logs).Error; err != nil {
		t.Fatalf("seed update logs: %v", err)
	}

	blogs := []model.BroadcastLog{
		{TaskID: tasks[0].ID, ChatID: c1.ID, Group: model.GroupName("АиЭС"), CreatedAt: at(5)},
		{TaskID: tasks[0].ID, ChatID: c2.ID, Group: model.GroupName("АиЭС"), Error: strPtrPG("fail"), CreatedAt: at(5)},
		{TaskID: tasks[1].ID, ChatID: c3.ID, Group: model.GroupName("НГО"), CreatedAt: at(6)},
	}
	if err := db.Create(&blogs).Error; err != nil {
		t.Fatalf("seed broadcast logs: %v", err)
	}

	t.Cleanup(func() {
		db.Exec(`DELETE FROM broadcast_logs WHERE broadcast_task_log_id IN ?`, []int64{tasks[0].ID, tasks[1].ID})
		db.Exec(`DELETE FROM broadcast_task_logs WHERE id IN ?`, []int64{tasks[0].ID, tasks[1].ID})
		db.Exec(`DELETE FROM update_logs WHERE chat_id IN ?`, []int64{c1.ID, c2.ID, c3.ID, c4.ID})
		db.Exec(`DELETE FROM chats WHERE platform = ?`, platform)
	})

	chatRepo := NewChatRepository(db, model.Platform(platform))
	logRepo := NewLogRepository(db)

	// GetChatsByGroup / GetChatsByWatchedGroup: the "group" column is a
	// reserved word in Postgres; unquoted it is a syntax error.
	byGroup, err := chatRepo.GetChatsByGroup(ctx, model.GroupName("АиЭС"))
	if err != nil {
		t.Fatalf("GetChatsByGroup: %v", err)
	}
	if len(byGroup) != 2 {
		t.Fatalf("GetChatsByGroup(АиЭС) = %d chats, want 2", len(byGroup))
	}
	watched, err := chatRepo.GetChatsByWatchedGroup(ctx, model.GroupName("АиЭС"))
	if err != nil {
		t.Fatalf("GetChatsByWatchedGroup: %v", err)
	}
	if len(watched) != 2 {
		t.Fatalf("GetChatsByWatchedGroup(АиЭС) = %d chats, want 2", len(watched))
	}
	byDept, err := chatRepo.GetChatsByDepartment(ctx, "Политехническое")
	if err != nil {
		t.Fatalf("GetChatsByDepartment: %v", err)
	}
	if len(byDept) != 2 {
		t.Fatalf("GetChatsByDepartment = %d chats, want 2", len(byDept))
	}

	counts := []struct {
		name string
		got  func() (int, error)
		want int
	}{
		{"CountAllChats", func() (int, error) { return chatRepo.CountAllChats(ctx) }, 4},
		{"CountChatsWithConfiguredGroup", func() (int, error) { return chatRepo.CountChatsWithConfiguredGroup(ctx) }, 3},
		{"CountUniqueConfiguredGroups", func() (int, error) { return chatRepo.CountUniqueConfiguredGroups(ctx) }, 2},
		{"CountAllConfiguredGroups", func() (int, error) { return chatRepo.CountAllConfiguredGroups(ctx) }, 2},
		{"CountPairEnabled", func() (int, error) { return chatRepo.CountPairEnabled(ctx) }, 2},
		{"CountChangeEnabled", func() (int, error) { return chatRepo.CountChangeEnabled(ctx) }, 2},
		{"CountDarkEnabled", func() (int, error) { return chatRepo.CountDarkEnabled(ctx) }, 1},
		{"CountDailyEnabled", func() (int, error) { return chatRepo.CountDailyEnabled(ctx) }, 2},
		// CountPrivateChatsWithConfiguredGroup is intentionally not asserted
		// here: privateChatCond only matches the real telegram/vk platforms,
		// so a repo scoped to the "vt" test platform always counts zero.
	}
	for _, tc := range counts {
		got, err := tc.got()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, got, tc.want)
		}
	}

	if avg, err := chatRepo.GetAvgChatPerGroup(ctx); err != nil {
		t.Fatalf("GetAvgChatPerGroup: %v", err)
	} else if avg != 1.5 {
		t.Errorf("GetAvgChatPerGroup = %v, want 1.5", avg)
	}

	if access, err := chatRepo.GetChatsByAccessLevel(ctx); err != nil {
		t.Fatalf("GetChatsByAccessLevel: %v", err)
	} else if access[model.ChatAccessAll] != 2 || access[model.ChatAccessConfigAdmin] != 1 || access[model.ChatAccessAdminOnly] != 1 {
		t.Errorf("GetChatsByAccessLevel = %v, want {0:2 1:1 2:1}", access)
	}

	if platforms, err := chatRepo.GetChatCountByPlatform(ctx); err != nil {
		t.Fatalf("GetChatCountByPlatform: %v", err)
	} else if platforms[model.Platform(platform)] != 4 {
		t.Errorf("GetChatCountByPlatform = %v, want vt:4", platforms)
	}

	top, err := chatRepo.GetTopGroupsByChatCount(ctx, 2)
	if err != nil {
		t.Fatalf("GetTopGroupsByChatCount: %v", err)
	}
	if len(top) != 2 || top[0] != (NameCount{Name: "АиЭС", Count: 2}) || top[1] != (NameCount{Name: "НГО", Count: 1}) {
		t.Errorf("GetTopGroupsByChatCount = %+v, want [{АиЭС 2} {НГО 1}]", top)
	}

	deptCounts, err := chatRepo.GetChatCountByDepartment(ctx)
	if err != nil {
		t.Fatalf("GetChatCountByDepartment: %v", err)
	}
	byName := make(map[string]int, len(deptCounts))
	for _, nc := range deptCounts {
		byName[nc.Name] = nc.Count
	}
	if byName["Политехническое"] != 2 || byName["НГО"] != 1 || byName["unknown"] != 1 {
		t.Errorf("GetChatCountByDepartment = %+v, want {Политехническое:2 НГО:1 unknown:1}", deptCounts)
	}

	if names, err := chatRepo.GetWatchedGroupNames(ctx); err != nil {
		t.Fatalf("GetWatchedGroupNames: %v", err)
	} else if len(names) != 1 || names[0] != "АиЭС" {
		t.Errorf("GetWatchedGroupNames = %v, want [АиЭС]", names)
	}

	if grouped, err := chatRepo.GetGroupedCountChatCountByTime(ctx); err != nil {
		t.Fatalf("GetGroupedCountChatCountByTime: %v", err)
	} else if len(grouped) != 1 || grouped[0].Count != 2 {
		t.Errorf("GetGroupedCountChatCountByTime = %+v, want [{08:00 2}]", grouped)
	}

	// GetNewChatCountByYearByPeriod skips groups whose names do not parse as
	// "<prefix>-<year>-..."; of the seeded chats only the groupless one counts,
	// under year 0.
	years, err := chatRepo.GetNewChatCountByYearByPeriod(ctx, time.Now().Add(-24*time.Hour), time.Now())
	if err != nil {
		t.Fatalf("GetNewChatCountByYearByPeriod: %v", err)
	}
	if len(years) != 1 || years[0] != 1 {
		t.Errorf("GetNewChatCountByYearByPeriod = %v, want {0:1}", years)
	}

	// Log repository (unscoped): the seeded rows are the only ones in the day.
	logCounts := []struct {
		name string
		got  func() (int, error)
		want int
	}{
		{"CountUpdateLogsByPeriod", func() (int, error) { return logRepo.CountUpdateLogsByPeriod(ctx, dayStart, dayEnd) }, 4},
		{"CountSuccessfulUpdateLogsByPeriod", func() (int, error) { return logRepo.CountSuccessfulUpdateLogsByPeriod(ctx, dayStart, dayEnd) }, 2},
		{"CountDistinctChatsByPeriod", func() (int, error) { return logRepo.CountDistinctChatsByPeriod(ctx, dayStart, dayEnd) }, 3},
		{"CountBroadcastTaskLogsByPeriod", func() (int, error) { return logRepo.CountBroadcastTaskLogsByPeriod(ctx, dayStart, dayEnd) }, 2},
		{"CountBroadcastLogsByPeriod", func() (int, error) { return logRepo.CountBroadcastLogsByPeriod(ctx, dayStart, dayEnd) }, 3},
		{"CountSuccessfulBroadcastLogsByPeriod", func() (int, error) { return logRepo.CountSuccessfulBroadcastLogsByPeriod(ctx, dayStart, dayEnd) }, 2},
		{"CountBroadcastLogsByPeriodAndKind(daily)", func() (int, error) {
			return logRepo.CountBroadcastLogsByPeriodAndKind(ctx, model.BDaily, dayStart, dayEnd)
		}, 2},
		{"CountBroadcastLogsByPeriodAndKind(pair)", func() (int, error) {
			return logRepo.CountBroadcastLogsByPeriodAndKind(ctx, model.BPair, dayStart, dayEnd)
		}, 1},
		{"CountActualRequests", func() (int, error) { return logRepo.CountActualRequests(ctx, dayStart, dayEnd) }, 5},
		{"CountPotentialRequests", func() (int, error) { return logRepo.CountPotentialRequests(ctx, dayStart, dayEnd) }, 3},
	}
	for _, tc := range logCounts {
		got, err := tc.got()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, got, tc.want)
		}
	}

	if cached, uncached, err := logRepo.CountScheduleRequestsByPeriod(ctx, dayStart, dayEnd); err != nil {
		t.Fatalf("CountScheduleRequestsByPeriod: %v", err)
	} else if cached != 1 || uncached != 2 {
		t.Errorf("CountScheduleRequestsByPeriod = (%d,%d), want (1,2)", cached, uncached)
	}

	if errs, err := logRepo.GetUpdateErrorStatsByPeriod(ctx, dayStart, dayEnd); err != nil {
		t.Fatalf("GetUpdateErrorStatsByPeriod: %v", err)
	} else if len(errs) != 1 || errs[0] != (NameCount{Name: "boom", Count: 2}) {
		t.Errorf("GetUpdateErrorStatsByPeriod = %+v, want [{boom 2}]", errs)
	}

	if errs, err := logRepo.GetBroadcastErrorStatsByPeriod(ctx, dayStart, dayEnd); err != nil {
		t.Fatalf("GetBroadcastErrorStatsByPeriod: %v", err)
	} else if len(errs) != 1 || errs[0] != (NameCount{Name: "fail", Count: 1}) {
		t.Errorf("GetBroadcastErrorStatsByPeriod = %+v, want [{fail 1}]", errs)
	}

	kinds, err := logRepo.GetUpdateLogCountByKind(ctx, dayStart, dayEnd)
	if err != nil {
		t.Fatalf("GetUpdateLogCountByKind: %v", err)
	}
	if kinds["message"] != 2 || kinds["callback_query"] != 1 || kinds["keyboard"] != 1 {
		t.Errorf("GetUpdateLogCountByKind = %v, want {message:2 callback_query:1 keyboard:1}", kinds)
	}

	latency, err := logRepo.GetUpdateLatencyStatsByPeriod(ctx, dayStart, dayEnd)
	if err != nil {
		t.Fatalf("GetUpdateLatencyStatsByPeriod: %v", err)
	}
	if latency.Count != 4 || latency.MaxMs != 300 || latency.P95Ms != 300 {
		t.Errorf("latency = %+v, want count=4 max=300 p95=300", latency)
	}
	// PG CAST(AVG(...) AS INTEGER) rounds, SQLite truncates: accept both.
	if latency.AvgMs != 162 && latency.AvgMs != 163 {
		t.Errorf("latency avg = %d, want 162 or 163", latency.AvgMs)
	}

	hours, err := logRepo.GetRequestsCountByHour(ctx, dayStart, dayEnd)
	if err != nil {
		t.Fatalf("GetRequestsCountByHour: %v", err)
	}
	hourTotal := 0
	for _, h := range hours {
		hourTotal += h.Count
	}
	if hourTotal != 4 {
		t.Errorf("GetRequestsCountByHour total = %d, want 4 (%+v)", hourTotal, hours)
	}

	topSched, err := logRepo.GetTopRequestedSchedules(ctx, dayStart, dayEnd, 2)
	if err != nil {
		t.Fatalf("GetTopRequestedSchedules: %v", err)
	}
	if len(topSched) != 2 || topSched[0] != (NameCount{Name: "АиЭС", Count: 2}) || topSched[1] != (NameCount{Name: "НГО", Count: 1}) {
		t.Errorf("GetTopRequestedSchedules = %+v, want [{АиЭС 2} {НГО 1}]", topSched)
	}

	taskStats, err := logRepo.GetBroadcastTaskStatsByKind(ctx, dayStart, dayEnd)
	if err != nil {
		t.Fatalf("GetBroadcastTaskStatsByKind: %v", err)
	}
	sort.Slice(taskStats, func(i, j int) bool { return taskStats[i].Kind < taskStats[j].Kind })
	wantStats := []BroadcastTaskKindStats{
		{Kind: model.BDaily, Tasks: 1, Groups: 2, AvgElapsedMs: 1000},
		{Kind: model.BPair, Tasks: 1, Groups: 1, AvgElapsedMs: 2000},
	}
	if len(taskStats) != len(wantStats) {
		t.Fatalf("GetBroadcastTaskStatsByKind = %+v, want %+v", taskStats, wantStats)
	}
	for i := range wantStats {
		if taskStats[i] != wantStats[i] {
			t.Errorf("taskStats[%d] = %+v, want %+v", i, taskStats[i], wantStats[i])
		}
	}
}

// TestPostgresScheduleCreateOrUpdate covers the ON CONFLICT path of
// ScheduleRepository on PostgreSQL (cache_key unique constraint).
func TestPostgresScheduleCreateOrUpdate(t *testing.T) {
	db := openPostgresTestDB(t)
	ctx := context.Background()
	repo := NewScheduleRepository(db)

	const key = "schedule_pg_test_key"
	t.Cleanup(func() { db.Exec(`DELETE FROM schedules WHERE cache_key = ?`, key) })

	if err := repo.CreateOrUpdate(ctx, &model.Schedule{CacheKey: key, Data: "v1"}); err != nil {
		t.Fatalf("CreateOrUpdate(v1): %v", err)
	}
	got, err := repo.GetByKey(ctx, key)
	if err != nil {
		t.Fatalf("GetByKey: %v", err)
	}
	if got.Data != "v1" {
		t.Fatalf("data = %q, want v1", got.Data)
	}

	if err := repo.CreateOrUpdate(ctx, &model.Schedule{CacheKey: key, Data: "v2"}); err != nil {
		t.Fatalf("CreateOrUpdate(v2): %v", err)
	}
	got2, err := repo.GetByKey(ctx, key)
	if err != nil {
		t.Fatalf("GetByKey after update: %v", err)
	}
	if got2.Data != "v2" {
		t.Fatalf("data after update = %q, want v2", got2.Data)
	}
	if got2.ID != got.ID {
		t.Fatalf("id changed on conflict update: %d -> %d", got.ID, got2.ID)
	}
}

// TestPostgresBroadcastJobClaim exercises enqueue + claim (SKIP LOCKED) +
// finish of BroadcastJobRepository on PostgreSQL.
func TestPostgresBroadcastJobClaim(t *testing.T) {
	db := openPostgresTestDB(t)
	ctx := context.Background()
	repo := NewBroadcastJobRepository(db)

	const createdBy = int64(987_654_321)
	t.Cleanup(func() { db.Exec(`DELETE FROM broadcast_jobs WHERE created_by = ?`, createdBy) })

	job := &model.BroadcastJob{
		Audience:  "all",
		Platform:  model.Platform("vt"),
		HTML:      "<b>hi</b>",
		Status:    model.JobPending,
		CreatedBy: createdBy,
	}
	if err := repo.Enqueue(ctx, job); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if job.ID == 0 {
		t.Fatal("job id not populated after enqueue")
	}

	claimed, err := repo.ClaimNext(ctx, model.Platform("vt"))
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if claimed == nil {
		t.Fatal("ClaimNext returned nil for a pending job")
	}
	if claimed.ID != job.ID {
		t.Fatalf("claimed id = %d, want %d", claimed.ID, job.ID)
	}

	claimed.Status = model.JobDone
	if err := repo.Finish(ctx, claimed); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	var status string
	if err := db.Model(&model.BroadcastJob{}).Where("id = ?", job.ID).Pluck("status", &status).Error; err != nil {
		t.Fatalf("read back status: %v", err)
	}
	if status != model.JobDone {
		t.Fatalf("status = %q, want %q", status, model.JobDone)
	}
}

func strPtrPG(s string) *string { return &s }
