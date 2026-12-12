package mainbot

import (
	"context"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/internal/reporter"
	"github.com/azzimoda/raspishika-gx/pkg/refutil"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/rs/zerolog/log"
)

type contextKey string

const (
	keyChat           contextKey = "chat"
	keyError          contextKey = "error"
	keyNoLogFlag      contextKey = "default_handler"
	keyGroupOrTeacher contextKey = "group_or_teacher"
	keyCached         contextKey = "cached"
)

// addHandlerCtxErr adds an error to the handler error context.
func addHandlerCtxErr(ctx context.Context, err error) {
	handlerErrs, ok := ctx.Value(keyError).(*[]error)
	if ok {
		if err != nil {
			*handlerErrs = append(*handlerErrs, err)
		}
	} else {
		log.Warn().Err(err).Msg("Error context not found")
	}
}

func sendChatActionTyping(ctx context.Context, b *bot.Bot, chatID any, messageThreadID int) context.CancelFunc {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)

	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()

		for {
			if _, err := b.SendChatAction(ctx, &bot.SendChatActionParams{
				ChatID:          chatID,
				MessageThreadID: messageThreadID,
				Action:          models.ChatActionTyping,
			}); err != nil {
				log.Error().Err(err).Msg("Failed to send chat action")
				return
			}

			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	return cancel
}

func (h *handler) ReportChat(chat *model.Chat) reporter.ReportBuilder {
	r := h.Report()
	if chat == nil {
		return r
	}
	return r.Debug("chatID", chat.PeerID).Debug("username", refutil.DerefOrTypeDefault(chat.UserName)).
		Debug("group", refutil.DerefOrTypeDefault(chat.GroupName)).
		Platform(chat.Platform)
}

func setCtxGroupOrTeacherAndCached(ctx context.Context, groupOrTeacher string, cached bool) {
	if ctx == nil {
		return
	}

	groupOrTeacherValue := ctx.Value(keyGroupOrTeacher)
	if p, ok := groupOrTeacherValue.(*string); ok {
		*p = groupOrTeacher
	} else {
		log.Warn().Msg("groupOrTeacherValue is not a string pointer")
	}

	cachedValue := ctx.Value(keyCached)
	if p, ok := cachedValue.(*bool); ok {
		*p = cached
	} else {
		log.Warn().Msg("cachedValue is not a bool pointer")
	}
}
