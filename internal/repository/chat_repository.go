package repository

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/pkg/refutil"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ChatRepository interface {
	CreateChat(context.Context, *model.Chat) error
	CreateOrUpdateChat(context.Context, *model.Chat) (created bool, err error)

	UpdateChat(context.Context, *model.Chat) error

	GetChat(ctx context.Context, id int64) (*model.Chat, error)
	GetChatByChatID(context.Context, model.ChatID) (*model.Chat, error)
	GetChatByUsernameOrChatID(context.Context, string) (*model.Chat, error)

	GetAllChats(context.Context) ([]*model.Chat, error)
	GetPrivateChats(context.Context) ([]*model.Chat, error)
	GetNewChats(context.Context, time.Duration) ([]*model.Chat, error)
	GetChatsByGroup(context.Context, model.GroupName) ([]*model.Chat, error)
	GetChatsByDepartment(context.Context, string) ([]*model.Chat, error)
	GetChatsByWatchedGroup(context.Context, model.GroupName) ([]*model.Chat, error)
	GetGroupChats(context.Context) ([]*model.Chat, error)
	GetChatsWithDailyTime(ctx context.Context, time string) ([]*model.Chat, error)
	GetChatsWithPairNotification(context.Context) ([]*model.Chat, error)
	GetChatsWithChangeAlert(context.Context) ([]*model.Chat, error)
	GetChatsWithDarkMode(context.Context) ([]*model.Chat, error)
	GetActiveChats(context.Context, time.Duration) ([]*model.Chat, error)
	CountActiveChats(context.Context, time.Duration) (int, error)

	CountAllChats(context.Context) (int, error)
	CountPricateChats(context.Context) (int, error)
	CountNewChatsByPeriod(context.Context, time.Time, time.Time) (int, error)
	GetNewChatCountByYearByPeriod(context.Context, time.Time, time.Time) (map[int]int, error)
	// CountChatActivitiesByPeriod returns the number of chats split by activity
	// level within the given period.
	CountChatActivitiesByPeriod(context.Context, time.Time, time.Time) (ChatActivityCounts, error)
	CountChatsWithConfiguredGroup(context.Context) (int, error)
	CountUniqueConfiguredGroups(context.Context) (int, error)
	CountDailyEnabled(context.Context) (int, error)
	CountPairEnabled(context.Context) (int, error)
	CountChangeEnabled(context.Context) (int, error)
	CountDarkEnabled(context.Context) (int, error)
	GetAvgChatPerGroup(context.Context) (float64, error)
	GetGroupedCountChatCountByTime(context.Context) ([]TimeCount, error)
	// GetChatCountByDepartment returns the number of chats per department,
	// ordered by count descending.
	GetChatCountByDepartment(context.Context) ([]NameCount, error)
	// GetChatsByAccessLevel returns the number of chats per access level.
	GetChatsByAccessLevel(context.Context) (map[model.ChatAccessLevel]int, error)
	// GetChatCountByPlatform returns the number of chats per platform.
	GetChatCountByPlatform(context.Context) (map[model.Platform]int, error)
	// GetTopGroupsByChatCount returns the configured groups with the most chats.
	GetTopGroupsByChatCount(ctx context.Context, limit int) ([]NameCount, error)
	// CountPrivateChatsWithConfiguredGroup returns the number of private chats
	// that have a group configured.
	CountPrivateChatsWithConfiguredGroup(context.Context) (int, error)

	DeleteChat(ctx context.Context, id int64) error

	CountAllConfiguredGroups(context.Context) (int, error)
	GetWatchedGroupNames(context.Context) ([]string, error)

	AddRecentTeacher(context.Context, *model.RecentTeacher) error
	GetRecentTeachers(ctx context.Context, chatID int64) ([]*model.RecentTeacher, error)
}

// NewChatRepository returns a chat repository scoped to the given platform.
// Platform chats are stored in one table and discriminated by the platform
// column. An empty platform (admin dashboard) spans all platforms.
func NewChatRepository(db *gorm.DB, platform model.Platform) ChatRepository {
	return &chatRepository{db: db, platform: platform}
}

type chatRepository struct {
	db       *gorm.DB
	platform model.Platform
}

// scoped returns the DB limited to the repository's platform. An empty
// platform spans all platforms.
func (r *chatRepository) scoped() *gorm.DB {
	if r.platform == "" {
		return r.db
	}
	return r.db.Where("platform = ?", string(r.platform))
}

// platformCond matches the repository's platform for a query that selects from
// chats, optionally under the given table alias. An empty platform spans all
// platforms.
func (r *chatRepository) platformCond(alias string) (string, []any) {
	if r.platform == "" {
		return "", nil
	}
	if alias == "" {
		return "platform = ?", []any{string(r.platform)}
	}
	return alias + ".platform = ?", []any{string(r.platform)}
}

// whereClause renders a WHERE clause from the given conditions, dropping empty
// ones, or an empty string when there is nothing to filter on. Raw queries
// embed its result through a single %s so the platform filter can disappear
// without leaving the query malformed.
func whereClause(conds ...string) string {
	kept := make([]string, 0, len(conds))
	for _, cond := range conds {
		if cond != "" {
			kept = append(kept, cond)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(kept, " AND ")
}

// platformScoped renders a raw query's %s placeholder as a WHERE clause that
// covers the repository's platform and the query's own conditions, and returns
// the platform's placeholder values. Args still have to be passed to gorm in
// the order their placeholders appear in the rendered SQL, so the caller
// appends its own values at the right position.
//
// scoped() cannot be used for raw queries: gorm's Raw replaces the whole
// statement and drops any Where clause already set, so a platform-scoped
// repository would read every platform's rows.
func (r *chatRepository) platformScoped(query, alias string, conds ...string) (string, []any) {
	cond, args := r.platformCond(alias)
	return fmt.Sprintf(query, whereClause(append([]string{cond}, conds...)...)), args
}

// privateChatCond matches private chats within the repository's platform.
// Telegram group chats are negative, so every positive Telegram peer ID is
// private. VK group conversations start at ChatPeerOffset, so a positive
// peer below the offset is private there. The all-platform (admin/dashboard)
// case combines both rules.
func (r *chatRepository) privateChatCond() (string, []any) {
	switch r.platform {
	case model.PlatformTelegram:
		return "tg_chat_id > 0", nil
	case model.PlatformVK:
		return "tg_chat_id > 0 AND tg_chat_id < ?", []any{model.ChatPeerOffset}
	default:
		return "(platform = 'telegram' AND tg_chat_id > 0) OR (platform = 'vk' AND tg_chat_id > 0 AND tg_chat_id < ?)", []any{model.ChatPeerOffset}
	}
}

// groupChatCond matches group chats within the repository's platform.
// Telegram group chats are negative. VK group conversations start at
// ChatPeerOffset. The all-platform (admin/dashboard) case combines both rules.
func (r *chatRepository) groupChatCond() (string, []any) {
	switch r.platform {
	case model.PlatformTelegram:
		return "tg_chat_id < 0", nil
	case model.PlatformVK:
		return "tg_chat_id >= ?", []any{model.ChatPeerOffset}
	default:
		return "(platform = 'telegram' AND tg_chat_id < 0) OR (platform = 'vk' AND tg_chat_id >= ?)", []any{model.ChatPeerOffset}
	}
}

func (r *chatRepository) CreateChat(ctx context.Context, chat *model.Chat) error {
	if r.platform != "" {
		chat.Platform = r.platform
	}
	return r.db.WithContext(ctx).Create(chat).Error
}
func (r *chatRepository) CreateOrUpdateChat(ctx context.Context, chat *model.Chat) (created bool, err error) {
	var existingChat model.Chat
	err = r.scoped().WithContext(ctx).
		Where("tg_chat_id = ?", chat.PeerID).
		First(&existingChat).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Create new chat. Two concurrent updates for the same never-seen chat
		// may both miss the select above, so the insert is made atomic at the
		// database level: the loser of the race gets RowsAffected == 0 and
		// falls back to reloading the row the winner created.
		log.Debug().Any("peerID", chat.PeerID).Msg("Chat does not exist, creating...")
		if r.platform != "" {
			chat.Platform = r.platform
		}
		res := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(chat)
		if res.Error != nil {
			return true, fmt.Errorf("failed to create chat (%v): %w", chat, res.Error)
		}
		if res.RowsAffected == 0 {
			if err := r.scoped().WithContext(ctx).Where("tg_chat_id = ?", chat.PeerID).First(chat).Error; err != nil {
				return false, fmt.Errorf("failed to load chat after concurrent create (%d): %w", chat.PeerID, err)
			}
			return false, nil
		}
		return true, nil
	}
	if err != nil {
		log.Error().Err(err).Any("peerID", chat.PeerID).Msg("Failed to get chat")
		return false, fmt.Errorf("failed to get chat by peer ID (%d): %w", chat.PeerID, err)
	}

	if refutil.DerefOrTypeDefault(existingChat.UserName) != *chat.UserName {
		// Update username
		existingChat.UserName = chat.UserName
		if err := r.UpdateChat(ctx, &existingChat); err != nil {
			return false, fmt.Errorf("failed to update chat's username (%v -> %v): %w",
				existingChat.UserName, chat.UserName, err)
		}
		*chat = existingChat
		return false, nil
	}

	// Return existing chat
	*chat = existingChat
	log.Trace().Any("peerID", existingChat.PeerID).Msg("Chat already exists")
	return false, nil
}

func (r *chatRepository) UpdateChat(ctx context.Context, chat *model.Chat) error {
	return r.db.WithContext(ctx).
		Model(&model.Chat{}).
		Where("id = ?", chat.ID).
		Updates(map[string]any{
			"username":            chat.UserName,
			"state":               chat.State,
			"department":          chat.DepartmentName,
			"group":               chat.GroupName,
			"daily_sending_time":  chat.DailySendingTime,
			"pair_sending":        chat.PairSending,
			"update_notification": chat.ChangeAlert,
			"access":              chat.Access,
			"dark_mode":           chat.DarkMode,
			"daily_disabled":      chat.DailyDisabled,
			"pair_disabled":       chat.PairDisabled,
			"change_disabled":     chat.ChangeDisabled,
			"updated_at":          time.Now(),
		}).Error
}

func (r *chatRepository) GetChat(ctx context.Context, id int64) (*model.Chat, error) {
	var chat model.Chat
	err := r.scoped().WithContext(ctx).Where("id = ?", id).First(&chat).Error
	return &chat, err
}
func (r *chatRepository) GetChatByChatID(ctx context.Context, chatID model.ChatID) (*model.Chat, error) {
	chat := model.Chat{}
	err := r.scoped().WithContext(ctx).Where("tg_chat_id = ?", chatID).First(&chat).Error
	return &chat, err
}
func (r *chatRepository) GetChatByUsernameOrChatID(ctx context.Context, usernameOrChatID string) (*model.Chat, error) {
	chat := model.Chat{}
	username := strings.TrimPrefix(usernameOrChatID, "@")
	var err error
	if chatID, parseErr := strconv.ParseInt(username, 10, 64); parseErr == nil {
		err = r.scoped().WithContext(ctx).Where("tg_chat_id = ?", chatID).First(&chat).Error
	} else {
		err = r.scoped().WithContext(ctx).Where("username = ?", username).First(&chat).Error
	}
	return &chat, err
}

func (r *chatRepository) GetAllChats(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetPrivateChats(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	cond, args := r.privateChatCond()
	err := r.scoped().WithContext(ctx).Where(cond, args...).Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetGroupChats(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	cond, args := r.groupChatCond()
	err := r.scoped().WithContext(ctx).Where(cond, args...).Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetNewChats(ctx context.Context, dur time.Duration) ([]*model.Chat, error) {
	var chats []*model.Chat
	if err := r.scoped().WithContext(ctx).
		Where("created_at > ?", time.Now().Add(-dur)).
		Find(&chats).Error; err != nil {
		return nil, err
	}
	return chats, nil
}
func (r *chatRepository) GetChatsByGroup(ctx context.Context, group model.GroupName) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).Where("group = ?", group).Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsByDepartment(ctx context.Context, dept string) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).Where("department = ?", dept).Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsByWatchedGroup(ctx context.Context, group model.GroupName) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).
		Where("group = ? AND update_notification IS TRUE", group).
		Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsWithDailyTime(ctx context.Context, time string) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).
		Where(`"group" IS NOT NULL AND daily_sending_time = ? AND daily_disabled IS FALSE`, time).
		Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsWithPairNotification(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).
		Where(`"group" IS NOT NULL AND "group" != '' AND pair_sending IS TRUE AND pair_disabled IS FALSE`).
		Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsWithChangeAlert(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).Where("update_notification IS TRUE AND change_disabled IS FALSE").Find(&chats).Error
	return chats, err
}
func (r *chatRepository) GetChatsWithDarkMode(ctx context.Context) ([]*model.Chat, error) {
	var chats []*model.Chat
	err := r.scoped().WithContext(ctx).Where("dark_mode IS TRUE").Find(&chats).Error
	return chats, err
}

// GetActiveChats returns the chats that have at least one update log within
// the given period.
func (r *chatRepository) GetActiveChats(ctx context.Context, dur time.Duration) ([]*model.Chat, error) {
	var chats []*model.Chat
	since := time.Now().Add(-dur)
	err := r.scoped().WithContext(ctx).
		Where("id IN (SELECT DISTINCT chat_id FROM update_logs WHERE created_at > ?)", since).
		Find(&chats).Error
	return chats, err
}

// CountActiveChats returns the number of chats that have at least one update
// log within the given period.
func (r *chatRepository) CountActiveChats(ctx context.Context, dur time.Duration) (int, error) {
	var count int64
	since := time.Now().Add(-dur)
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("id IN (SELECT DISTINCT chat_id FROM update_logs WHERE created_at > ?)", since).
		Count(&count).Error
	return int(count), err
}

func (r *chatRepository) CountAllChats(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).Model(&model.Chat{}).Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountPricateChats(ctx context.Context) (int, error) {
	var count int64
	cond, args := r.privateChatCond()
	err := r.scoped().WithContext(ctx).Model(&model.Chat{}).Where(cond, args...).Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountNewChatsByPeriod(ctx context.Context, start, end time.Time) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("created_at BETWEEN ? AND ?", start, end).
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) GetNewChatCountByYearByPeriod(ctx context.Context, start, end time.Time) (map[int]int, error) {
	result := make([]struct {
		Group *string
		Count int
	}, 0)
	const query = `
		SELECT "group", count(*) AS count
		FROM chats
		%s
		GROUP BY "group"
	`
	q, platformArgs := r.platformScoped(query, "", "created_at BETWEEN ? AND ?")
	err := r.db.WithContext(ctx).Raw(q, append(platformArgs, start, end)...).Scan(&result).Error
	if err != nil {
		return nil, err
	}

	m := make(map[int]int)
	for _, r := range result {
		groupName := model.GroupName(refutil.DerefOrTypeDefault(r.Group))
		year := 0
		if groupName != "" {
			if _, year, _, _, err = groupName.Parse(); err != nil {
				continue
			}
		}
		m[year] += r.Count
	}
	return m, nil
}

// ChatActivityCounts holds the number of chats split by their activity level
// within a given period.
type ChatActivityCounts struct {
	Active     int
	Semiactive int
	Inactive   int
}

// CountChatActivitiesByPeriod counts active, semiactive and inactive chats in
// a single pass over the given period. Each chat falls into exactly one bucket:
//   - active: at least one update log within the period;
//   - semiactive: no logs within the period, but a group configured and at
//     least one of daily/pair/change broadcast enabled;
//   - inactive: no logs within the period and otherwise (no group or no
//     broadcast enabled).
func (r *chatRepository) CountChatActivitiesByPeriod(ctx context.Context, start, end time.Time) (ChatActivityCounts, error) {
	const query = `
		SELECT
			COALESCE(SUM(CASE WHEN cnt > 0 THEN 1 ELSE 0 END), 0) AS active,
			COALESCE(SUM(CASE WHEN cnt = 0 AND has_group AND has_broadcast THEN 1 ELSE 0 END), 0) AS semiactive,
			COALESCE(SUM(CASE WHEN cnt = 0 AND (NOT has_group OR NOT has_broadcast) THEN 1 ELSE 0 END), 0) AS inactive
		FROM (
			SELECT c.id,
				COUNT(ul.id) AS cnt,
				("group" IS NOT NULL AND "group" != '') AS has_group,
				(daily_sending_time IS NOT NULL OR pair_sending IS TRUE OR update_notification IS TRUE) AS has_broadcast
			FROM chats c
			LEFT JOIN update_logs ul
				ON ul.chat_id = c.id AND ul.created_at BETWEEN ? AND ?
			%s
			GROUP BY c.id
		) AS per_chat
	`
	var counts ChatActivityCounts
	q, platformArgs := r.platformScoped(query, "c")
	err := r.db.WithContext(ctx).Raw(q, append([]any{start, end}, platformArgs...)...).Scan(&counts).Error
	return counts, err
}

func (r *chatRepository) CountChatsWithConfiguredGroup(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where(`"group" IS NOT NULL AND "group" != ''`).
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountUniqueConfiguredGroups(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where(`"group" IS NOT NULL AND "group" != ''`).
		Distinct("group").
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountDailyEnabled(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("daily_sending_time IS NOT NULL AND daily_sending_time != ''").
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountPairEnabled(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("pair_sending IS TRUE").
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountChangeEnabled(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("update_notification IS TRUE").
		Count(&count).Error
	return int(count), err
}
func (r *chatRepository) CountDarkEnabled(ctx context.Context) (int, error) {
	var count int64
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where("dark_mode IS TRUE").
		Count(&count).Error
	return int(count), err
}

// GetAvgChatPerGroup returns the average number of chats per group.
func (r *chatRepository) GetAvgChatPerGroup(ctx context.Context) (float64, error) {
	const query = `
		SELECT AVG(chats) FROM (
			SELECT COUNT(*) AS chats FROM chats
			%s
			GROUP BY "group"
		) AS per_group
	`
	var avg *float64
	q, args := r.platformScoped(query, "", `"group" IS NOT NULL AND "group" != ''`)
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&avg).Error
	return refutil.DerefOrTypeDefault(avg), err
}

func (r *chatRepository) GetGroupedCountChatCountByTime(ctx context.Context) ([]TimeCount, error) {
	const query = `
		SELECT daily_sending_time AS time, count(*) AS count FROM chats
		%s
		GROUP BY daily_sending_time
		ORDER BY daily_sending_time
	`
	var result []TimeCount
	q, args := r.platformScoped(query, "",
		`"group" IS NOT NULL AND "group" != ''`,
		`daily_sending_time IS NOT NULL AND daily_sending_time != ''`,
	)
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&result).Error
	return result, err
}

func (r *chatRepository) GetChatCountByDepartment(ctx context.Context) ([]NameCount, error) {
	const query = `
		SELECT COALESCE(NULLIF(department, ''), 'unknown') AS name, count(*) AS count
		FROM chats
		%s
		GROUP BY COALESCE(NULLIF(department, ''), 'unknown')
	`
	var result []NameCount
	q, args := r.platformScoped(query, "")
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&result).Error
	if err != nil {
		return nil, err
	}
	return mergeNameCounts(result), nil
}

// mergeNameCounts объединяет строки по нормализованному имени отделения
// и сортирует по убыванию количества, затем по имени.
func mergeNameCounts(rows []NameCount) []NameCount {
	merged := make(map[string]int, len(rows))
	for _, row := range rows {
		merged[normalizeDepartmentName(row.Name)] += row.Count
	}
	out := make([]NameCount, 0, len(merged))
	for name, count := range merged {
		out = append(out, NameCount{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// normalizeDepartmentName приводит устаревшие названия отделений
// (префикс «Отделение …» из старого Playwright-скрейпера) к каноническому виду.
func normalizeDepartmentName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" || s == "unknown" {
		return "unknown"
	}
	s = strings.TrimPrefix(s, "Отделение ")
	if s == "ПО" {
		return "Политехническое"
	}
	return s
}

func (r *chatRepository) GetChatsByAccessLevel(ctx context.Context) (map[model.ChatAccessLevel]int, error) {
	const query = `
		SELECT access, count(*) AS count FROM chats
		%s
		GROUP BY access
		ORDER BY access
	`
	var result []struct {
		Access model.ChatAccessLevel
		Count  int
	}
	q, args := r.platformScoped(query, "")
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&result).Error
	if err != nil {
		return nil, err
	}
	m := make(map[model.ChatAccessLevel]int, len(result))
	for _, row := range result {
		m[row.Access] = row.Count
	}
	return m, nil
}

func (r *chatRepository) GetChatCountByPlatform(ctx context.Context) (map[model.Platform]int, error) {
	const query = `
		SELECT platform, count(*) AS count FROM chats
		%s
		GROUP BY platform
		ORDER BY platform
	`
	var result []struct {
		Platform model.Platform
		Count    int
	}
	q, args := r.platformScoped(query, "")
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&result).Error
	if err != nil {
		return nil, err
	}
	m := make(map[model.Platform]int, len(result))
	for _, row := range result {
		m[row.Platform] = row.Count
	}
	return m, nil
}

func (r *chatRepository) GetTopGroupsByChatCount(ctx context.Context, limit int) ([]NameCount, error) {
	const query = `
		SELECT "group" AS name, count(*) AS count FROM chats
		%s
		GROUP BY "group"
		ORDER BY count DESC, name ASC
		LIMIT ?
	`
	var result []NameCount
	q, platformArgs := r.platformScoped(query, "", `"group" IS NOT NULL AND "group" != ''`)
	err := r.db.WithContext(ctx).Raw(q, append(platformArgs, limit)...).Scan(&result).Error
	return result, err
}

func (r *chatRepository) CountPrivateChatsWithConfiguredGroup(ctx context.Context) (int, error) {
	var count int64
	cond, args := r.privateChatCond()
	err := r.scoped().WithContext(ctx).
		Model(&model.Chat{}).
		Where(cond+" AND \"group\" IS NOT NULL AND \"group\" != ''", args...).
		Count(&count).Error
	return int(count), err
}

type TimeCount struct {
	Time  string
	Count int
}

func (r *chatRepository) DeleteChat(ctx context.Context, id int64) error {
	// Do not rely on SQLite's per-connection foreign_keys setting for /stop.
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("chat_id = ?", id).Delete(&model.RecentTeacher{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Chat{}, id).Error
	})
}

func (r *chatRepository) CountAllConfiguredGroups(ctx context.Context) (int, error) {
	const query = `
		SELECT count(*) FROM (
			SELECT DISTINCT "group" FROM chats
			%s
		) AS distinct_groups
	`
	var count int
	q, args := r.platformScoped(query, "", `"group" IS NOT NULL AND "group" != ''`)
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&count).Error
	return count, err
}

func (r *chatRepository) GetWatchedGroupNames(ctx context.Context) ([]string, error) {
	const query = `
		SELECT DISTINCT "group" FROM chats
		%s
	`
	var groupNames []string
	q, args := r.platformScoped(query, "",
		`"group" IS NOT NULL AND "group" != ''`,
		`update_notification IS TRUE`,
	)
	err := r.db.WithContext(ctx).Raw(q, args...).Scan(&groupNames).Error
	return groupNames, err
}

func (r *chatRepository) AddRecentTeacher(ctx context.Context, recentTeacher *model.RecentTeacher) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Delete existing row with same teacher
		if err := tx.
			Where("chat_id = ? AND teacher_id = ?", recentTeacher.ChatID, recentTeacher.TeacherID).
			Delete(&model.RecentTeacher{}).Error; err != nil {
			return fmt.Errorf("failed to delete same recent teacher: %w", err)
		}

		// Get recent teachers.
		var rt []*model.RecentTeacher
		if err := tx.Where("chat_id = ?", recentTeacher.ChatID).
			Order("created_at ASC").
			Find(&rt).Error; err != nil {
			return fmt.Errorf("failed to get recent teachers: %w", err)
		}

		if len(rt) >= 4 {
			// Delete oldest recent teacher.
			if err := tx.
				Where("chat_id = ? AND teacher_id = ?", rt[0].ChatID, rt[0].TeacherID).
				Delete(&model.RecentTeacher{}).Error; err != nil {
				return fmt.Errorf("failed to delete oldest recent teacher: %w", err)
			}
		}

		// Add new recent teacher.
		if err := tx.Create(recentTeacher).Error; err != nil {
			return fmt.Errorf("failed to insert recent teacher: %w", err)
		}

		return nil
	})
}
func (r *chatRepository) GetRecentTeachers(ctx context.Context, chatID int64) ([]*model.RecentTeacher, error) {
	var rt []*model.RecentTeacher
	err := r.db.WithContext(ctx).
		Where("chat_id = ?", chatID).
		Order("created_at ASC").
		Find(&rt).Error
	return rt, err
}
