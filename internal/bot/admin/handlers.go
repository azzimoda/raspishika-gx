package adminbot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	botutil "github.com/azzimoda/raspishika-gx/internal/bot/util"
	"github.com/azzimoda/raspishika-gx/internal/dashboard"
	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/internal/reporter"
	"github.com/azzimoda/raspishika-gx/internal/service"

	"github.com/avast/retry-go/v5"
	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
)

func newHandler(s *service.Services, reporter reporter.Reporter, broadcast service.MassBroadcastEnqueuer) *handler {
	return &handler{Services: s, Reporter: reporter, broadcast: broadcast}
}

type handler struct {
	*service.Services
	reporter.Reporter
	broadcast service.MassBroadcastEnqueuer
	flowMu    sync.Mutex
	flow      *broadcastFlow
}

func (h *handler) registerHandlers(b *bot.Bot) {
	b.RegisterHandler(bot.HandlerTypeMessageText, "start", bot.MatchTypeCommandStartOnly, h.handleCmdStart)
	b.RegisterHandler(bot.HandlerTypeMessageText, "dashboard", bot.MatchTypeCommandStartOnly, h.handleCmdDashboard)
	b.RegisterHandler(bot.HandlerTypeMessageText, "errors", bot.MatchTypeCommandStartOnly, h.handleCmdErrors)
	b.RegisterHandler(bot.HandlerTypeMessageText, "help", bot.MatchTypeCommandStartOnly, h.handleCmdHelp)
	b.RegisterHandler(bot.HandlerTypeMessageText, "broadcast", bot.MatchTypeCommandStartOnly, h.handleCmdBroadcast)
	b.RegisterHandler(bot.HandlerTypeMessageText, "cancel", bot.MatchTypeCommandStartOnly, h.handleCmdCancel)

	// Broadcast wizard callbacks
	registerBroadcastCallback := func(command string, f bot.HandlerFunc) {
		b.RegisterHandlerRegexp(bot.HandlerTypeCallbackQueryData, callbackDataRegexp(command), f)
	}
	registerBroadcastCallback(botutil.CallbackCommandBroadcastAll, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastPriv, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastGroupChats, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastByGroup, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastDept, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastActive, h.handleBroadcastAudience)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastConfirm, h.handleBroadcastConfirm)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastEdit, h.handleBroadcastEdit)
	registerBroadcastCallback(botutil.CallbackCommandBroadcastCancel, h.handleBroadcastCancel)

	b.RegisterHandlerRegexp(bot.HandlerTypeCallbackQueryData, callbackDataRegexp(botutil.CallbackCommandExportStats), h.handleExportStats)

	// While a broadcast wizard is active, ordinary text messages feed it.
	b.RegisterHandlerMatchFunc(h.broadcastTextMatch, h.handleBroadcastText)
}

// broadcastTextMatch matches a plain message only while a broadcast wizard is
// waiting for a spec or text input.
func (h *handler) broadcastTextMatch(update *models.Update) bool {
	if update.Message == nil || update.Message.Text == "" {
		return false
	}
	h.flowMu.Lock()
	defer h.flowMu.Unlock()
	if h.flow == nil {
		return false
	}
	return h.flow.step == broadcastStepSpec || h.flow.step == broadcastStepText
}

func (*handler) handleDefault(ctx context.Context, b *bot.Bot, update *models.Update) {
	log.Debug().Any("update", update).Msg("Unhandled update")
}

func (h *handler) handleCmdStart(ctx context.Context, b *bot.Bot, update *models.Update) {
	log.Debug().Msg("Handling command start...")

	_, argsStr := botutil.ParseCommand(update.Message.Text)
	if argsStr == "" {
		b.SendMessage(ctx, &bot.SendMessageParams{ChatID: update.Message.Chat.ID, Text: "Welcome back, Master!"})
		return
	}

	args := botutil.ParseStartCommand(argsStr)
	switch args.Arg(0) {
	case "chat":
		usernameOrChatID := args.Arg(1)

		chat, err := h.Chat.GetChatByUsernameOrChatID(ctx, usernameOrChatID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				h.Report().Msg("Chat not found")
			} else {
				h.Report().Err(err).Msg("Error getting chat")
			}
			return
		}
		h.reportChat(chat).Msg("Chat found")
	case "group":
		groupName := args.Arg(1)

		group, err := h.Schedule.GetGroupByName(ctx, model.GroupName(groupName))
		if err != nil {
			h.Report().Err(err).Msg("Error getting group")
			return
		}

		h.Report().Debug("name", group.GroupName).Debug("department", group.DepartmentName).
			Debug("gr", group.GroupID).Debug("sid", group.DepartmentID).
			Msg("Group found") // TODO: Add data about chats with this group.
	}
}

func (h *handler) handleCmdHelp(ctx context.Context, b *bot.Bot, update *models.Update) {
	helpText := `Dashboard metrics help:

Chats
  Total — all chats (Telegram + VK).
  Private/Group — Telegram private vs group chats.
  Activity — active/semi/inactive based on last update.
  New registered — chats added since bot launch.
  DAU — distinct chats with at least one update in the period.

Groups
  Total — unique schedule groups known to the bot.

Updates
  Total — all update_logs in the period.
  Success — updates served from cache (cached = true).
  Latency — average/p95/max handler latency (ms).
  By kind — breakdown by update kind (message, callback_query, ...).

Broadcast
  Tasks/Delivered — total broadcast tasks / total delivered logs (includes mass).
  Delivered — daily/pair/change/mass breakdown.
  By kind — tasks, groups sent, avg elapsed per kind.

Requests
  Potential — chats with a group set (schedule is possible).
  Actual — manual uncached requests + broadcast group requests.
  Top requested — most requested groups/teachers.
  By hour — request count per hour of day.

Errors (/errors <period>)
  Updates — handler errors, grouped by normalized text.
  Broadcast — delivery errors, grouped by normalized text.
  Count/% — occurrences and share within the source, sorted by frequency.`

	b.SendMessage(ctx, &bot.SendMessageParams{ChatID: update.Message.Chat.ID, Text: helpText})
}

func (h *handler) handleCmdDashboard(ctx context.Context, b *bot.Bot, update *models.Update) {
	_, args := botutil.ParseCommand(update.Message.Text)

	spec, ok := dashboard.ParsePeriodSpec(args)
	if !ok {
		spec, _ = dashboard.ParsePeriodSpec("1d")
		args = "1d"
	}

	g, gctx := errgroup.WithContext(ctx)
	var generalStats *service.GeneralStatsData
	var configStats *service.ConfigStatsData
	g.Go(func() (err error) {
		generalStats, err = h.Stats.GetGeneralStats(gctx, spec.Start, spec.End)
		return err
	})
	g.Go(func() (err error) {
		configStats, err = h.Stats.GetConfigStats(gctx)
		return err
	})
	if err := g.Wait(); err != nil {
		h.Report().Err(err).Msg("Failed to collect statistics")
		return
	}

	blocks := buildDashboard(generalStats, configStats, spec)
	_, err := h.Report().MsgRichWithMarkup("Dashboard", blocks, dashboardExportMarkup(args))
	if err != nil {
		h.Report().Err(err).Msg("Failed to send dashboard")
	}
}

// handleCmdErrors renders the most frequent update-handler and broadcast
// errors for the requested period, split by source and sorted by frequency.
func (h *handler) handleCmdErrors(ctx context.Context, b *bot.Bot, update *models.Update) {
	_, args := botutil.ParseCommand(update.Message.Text)

	spec, ok := dashboard.ParsePeriodSpec(args)
	if !ok {
		spec, _ = dashboard.ParsePeriodSpec("1d")
		args = "1d"
	}

	errorStats, err := h.Stats.GetErrorStats(ctx, spec.Start, spec.End)
	if err != nil {
		h.Report().Err(err).Msg("Failed to collect error statistics")
		return
	}

	blocks := buildErrorsMessage(errorStats, spec)
	if _, err := h.Report().MsgRichWithMarkup("Errors", blocks, dashboardExportMarkup(args)); err != nil {
		h.Report().Err(err).Msg("Failed to send errors report")
	}
}

// handleExportStats sends the dashboard statistics as a JSON file in response
// to pressing the "Export JSON" button on the dashboard message.
func (h *handler) handleExportStats(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update.CallbackQuery == nil || update.CallbackQuery.Message.Message == nil {
		return
	}
	// Acknowledge the press immediately so the button stops spinning.
	b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID})

	period := botutil.ParseCallbackData(update.CallbackQuery.Data).Arg(0)
	spec, ok := dashboard.ParsePeriodSpec(period)
	if !ok {
		spec, _ = dashboard.ParsePeriodSpec("1d")
	}

	g, gctx := errgroup.WithContext(ctx)
	var generalStats *service.GeneralStatsData
	var configStats *service.ConfigStatsData
	var errorStats *service.ErrorStatsData
	g.Go(func() (err error) {
		generalStats, err = h.Stats.GetGeneralStats(gctx, spec.Start, spec.End)
		return err
	})
	g.Go(func() (err error) {
		configStats, err = h.Stats.GetConfigStats(gctx)
		return err
	})
	g.Go(func() (err error) {
		errorStats, err = h.Stats.GetErrorStats(gctx, spec.Start, spec.End)
		return err
	})
	if err := g.Wait(); err != nil {
		h.Report().Err(err).Msg("Failed to collect statistics for export")
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID, Text: "Не удалось собрать статистику", ShowAlert: true,
		})
		return
	}

	payload, err := dashboard.ExportStatsPayload(generalStats, configStats, errorStats, spec)
	if err != nil {
		h.Report().Err(err).Msg("Failed to build export payload")
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID, Text: "Не удалось сформировать файл", ShowAlert: true,
		})
		return
	}

	_, err = b.SendDocument(ctx, &bot.SendDocumentParams{
		ChatID:   update.CallbackQuery.Message.Message.Chat.ID,
		Document: &models.InputFileUpload{Filename: dashboard.ExportFilename(spec), Data: bytes.NewReader(payload)},
		Caption:  fmt.Sprintf("Статистика дашборда: %s", dashboard.GeneralPeriodLabel(spec)),
	})
	if err != nil {
		h.Report().Err(err).Msg("Failed to send export document")
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID, Text: "Не удалось отправить файл", ShowAlert: true,
		})
	}
}

var me *models.User
var meOnce sync.Once

func GetMe(b *bot.Bot) *models.User {

	meOnce.Do(func() {
		if err := retry.New(retry.Attempts(5), retry.Delay(100*time.Millisecond)).Do(func() (err error) {
			me, err = b.GetMe(context.Background())
			return
		}); err != nil {
			log.Error().Err(err).Msg("Failed to get me")
		}
	})
	return me
}
