package botutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/model"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/rs/zerolog/log"
	"go.yaml.in/yaml/v3"
)

const (
	ErrMsgTryLater             = "Произошла ошибка, попробуйте позже"
	ErrMsgCouldNotLoadSchedule = "Не удалось загрузить расписание, попробуйте позже"
	ErrMsgCouldNotUpdateData   = "Не удалось обновить данные, попробуйте позже"
	ErrMsgCouldNotSendSchedule = "Не удалось отправить расписание, попробуте позже"
	ErrMsgSelectGroupAgain     = "Не удалось найти группу, выберите группу ещё раз"

	MsgStaleSchedule = "<i>Не удалось обновить расписание, информация может быть не актуальной!</i>"

	MsgGroupRemoved = "Группа %s больше не существует на сайте колледжа.\n\nНастройки сброшены — выберите новую группу через /settings"
)

// ScheduleLinkLabel is the text of the inline link button opening the college
// schedule page.
const ScheduleLinkLabel = "Сайт"

// CollegeScheduleURL is the fallback schedule page used when a specific
// group or teacher page cannot be built.
const CollegeScheduleURL = "https://coworking.tyuiu.ru/shs/index.php"

func SendErrorMessage(ctx context.Context, b *bot.Bot, params *bot.SendMessageParams) error {
	err := SendTempMessage(ctx, b, 7*time.Second, params)
	if err != nil {
		log.Error().Err(err).Any("params", params).Msg("Failed to send error message")
	}
	return err
}

// IsNetworkError reports whether err is a transport-level error (proxy/network),
// as opposed to a Telegram business error that should not be retried.
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, bot.ErrorNotFound),
		errors.Is(err, bot.ErrorConflict),
		errors.Is(err, bot.ErrorForbidden),
		errors.Is(err, bot.ErrorBadRequest),
		errors.Is(err, bot.ErrorUnauthorized),
		bot.IsTooManyRequestsError(err),
		bot.IsMigrateError(err):
		return false
	default:
		return true
	}
}

// IsMessageNotModified reports whether err is Telegram's "message is not
// modified" error raised when an edit produces identical content.
func IsMessageNotModified(err error) bool {
	return errors.Is(err, bot.ErrorBadRequest) &&
		strings.Contains(strings.ToLower(err.Error()), "message is not modified")
}

// IsPermanentError reports whether err indicates a permanent failure to send
// messages to a specific chat, such that the subscription should be disabled.
// Examples: chat not found, bot blocked by user, not enough rights, etc.
func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Check for known strings indicating chat or user problems.
	if strings.Contains(msg, "chat not found") ||
		strings.Contains(msg, "user is deactivated") ||
		strings.Contains(msg, "bot was blocked by the user") ||
		strings.Contains(msg, "not enough rights") ||
		strings.Contains(msg, "group chat was deleted") ||
		strings.Contains(msg, "supergroup chat was deleted") ||
		strings.Contains(msg, "channel chat was deleted") {
		return true
	}
	switch {
	case errors.Is(err, bot.ErrorForbidden):
		// Forbidden includes bot being kicked, blocked, or not enough rights.
		return true
	}
	return false
}

// GetRetryAfter extracts the Retry-After delay from a Telegram 429 error,
// if present. Returns (0, false) for any other error. The returned duration
// is capped at MaxRetryAfter to avoid unbounded waits.
func GetRetryAfter(err error) (time.Duration, bool) {
	if err == nil {
		return 0, false
	}
	var tmr *bot.TooManyRequestsError
	if !errors.As(err, &tmr) {
		return 0, false
	}
	if tmr.RetryAfter <= 0 {
		return 0, true
	}
	d := min(time.Duration(tmr.RetryAfter)*time.Second, MaxRetryAfter)
	return d, true
}

// MaxRetryAfter caps how long we wait for a Telegram 429 before retrying.
const MaxRetryAfter = 60 * time.Second

// SendMessageWithRetry sends a message, retrying on network errors so replies
// are not lost when a proxy dies mid-flight.
func SendMessageWithRetry(ctx context.Context, b *bot.Bot, params *bot.SendMessageParams) (*models.Message, error) {
	return RetryNetwork(ctx, nil, func() (*models.Message, error) {
		return b.SendMessage(ctx, params)
	})
}

// SendTempMessage sends a temporary message that will be automatically deleted after the specified duration.
func SendTempMessage(ctx context.Context, b *bot.Bot, dur time.Duration, params *bot.SendMessageParams) error {
	msg, err := SendMessageWithRetry(ctx, b, params)
	if err != nil {
		log.Error().Err(err).Msg("Error sending temporary message")
		return fmt.Errorf("error sending temporary message: %w", err)
	}

	go func() {
		time.Sleep(dur)
		success, err := b.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: msg.Chat.ID, MessageID: msg.ID})
		if err != nil {
			log.Error().Err(err).Msg("Error deleting temporary message")
		}
		if !success {
			log.Warn().Msg("Temporary message could not be deleted")
		}
	}()

	return nil
}

// ParseCommand parses a command string into a command and arguments.
func ParseCommand(text string) (command string, args string) {
	re := regexp.MustCompile(`^/(\w+)(@\w+)?(\s([\s\S]+))?$`)
	submatches := re.FindStringSubmatch(text)
	if submatches != nil {
		command = submatches[1]
		args = submatches[4]
	} else {
		command = text
	}
	return command, args
}

// ParseCallbackData parses callback data into a CallbackCommand struct.
//
// The data is expected to be in the format of a command followed by newline-separated arguments.
func ParseCallbackData(data string) CallbackCommand {
	lines := strings.Split(data, "\n")
	command := ""
	if len(lines) >= 1 {
		command = lines[0]
	}
	args := []string{}
	if len(lines) >= 2 {
		args = lines[1:]
	}
	return CallbackCommand{Command: command, Args: args}
}

// NewCallbackCommand builds callback data for an inline button.
func NewCallbackCommand(command string, args ...string) CallbackCommand {
	return CallbackCommand{Command: command, Args: args}
}

// CallbackCommand represents a parsed callback command with a command and arguments.
type CallbackCommand struct {
	Command string
	Args    []string
}

// Arg returns the argument at the specified index, or an empty string if out of bounds.
func (c CallbackCommand) Arg(i int) string {
	if i < 0 || i >= len(c.Args) {
		return ""
	}
	return c.Args[i]
}

func (c CallbackCommand) String() string {
	b := new(strings.Builder)
	fmt.Fprint(b, c.Command)
	for _, s := range c.Args {
		fmt.Fprintf(b, "\n%s", s)
	}
	return b.String()
}

func DeleteMessage(ctx context.Context, b *bot.Bot, message *models.Message) (bool, error) {
	if message == nil {
		return false, nil
	}
	ok, err := b.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: message.Chat.ID, MessageID: message.ID})
	if err != nil {
		log.Warn().Err(err).Msg("Message not deleted with error")
	} else if !ok {
		log.Warn().Msg("Message not deleted")
	}
	return ok, err
}

// ErrFailedParsingCommandsDocument is returned when the bot commands YAML
// document has an unexpected shape.
var ErrFailedParsingCommandsDocument = errors.New("failed to parse command YAML document")

func ParseBotCommands(bytes []byte) ([]models.BotCommand, error) {
	var node yaml.Node
	if err := yaml.Unmarshal(bytes, &node); err != nil {
		return nil, fmt.Errorf("unmarshalling command config file: %w", err)
	}
	if node.Kind != yaml.DocumentNode || len(node.Content) < 1 {
		return nil, ErrFailedParsingCommandsDocument
	}

	node = *node.Content[0]
	if node.Kind != yaml.MappingNode {
		return nil, ErrFailedParsingCommandsDocument
	}

	var commands []models.BotCommand
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		value := node.Content[i+1].Value
		commands = append(commands, models.BotCommand{Command: key, Description: value})
	}
	return commands, nil
}

func SendWeekSchedule(
	ctx context.Context,
	b *bot.Bot,
	messageThreadID int,
	chat *model.Chat,
	conf model.ScheduleConfig,
	days []model.ScheduleDay,
	imageFilename string,
	imageData []byte,
	linkURL string,
	isOld bool,
) error {
	log.Debug().Msg("Sending week schedule message...")

	var errs []error

	if _, err := b.SendChatAction(ctx, &bot.SendChatActionParams{
		ChatID:          chat.PeerID,
		MessageThreadID: messageThreadID,
		Action:          models.ChatActionUploadPhoto,
	}); err != nil {
		errs = append(errs, err)
	}

	replyMarkup := WeekScheduleMarkup(conf, linkURL, days)
	if err := sendSchedulePhoto(ctx, b, chat, messageThreadID, imageFilename, imageData, replyMarkup, isOld); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

// MainMenuMarkup returns the main menu keyboard for the given chat type.
func MainMenuMarkup(isPrivate bool) models.ReplyMarkup {
	if isPrivate {
		return models.ReplyKeyboardMarkup{
			Keyboard: [][]models.KeyboardButton{
				{{Text: "Преподаватель"}, {Text: "Моё расписание"}},
			},
			ResizeKeyboard: true,
		}
	} else {
		return models.ReplyKeyboardRemove{RemoveKeyboard: true}
	}
}

// SendScheduleLabel sends the schedule header message (group/teacher name)
// with the main menu reply markup before the actual schedule image or day view.
func SendScheduleLabel(ctx context.Context, b *bot.Bot, chatID model.ChatID, threadID int, chat *model.Chat, conf model.ScheduleConfig) error {
	_, err := SendMessageWithRetry(ctx, b, &bot.SendMessageParams{
		ChatID:          int64(chatID),
		MessageThreadID: threadID,
		ParseMode:       models.ParseModeHTML,
		Text:            conf.FormatHTML(),
		ReplyMarkup:     MainMenuMarkup(chat.IsPrivate()),
	})
	return err
}

func sendSchedulePhoto(
	ctx context.Context,
	b *bot.Bot,
	chat *model.Chat,
	messageThreadID int,
	imageFilename string,
	imageData []byte,
	replyMarkup models.ReplyMarkup,
	isOld bool,
) error {
	log.Trace().Any("tgChatID", chat.PeerID).Str("filename", imageFilename).Msg("Sending schedule photo...")
	photoParams := &bot.SendPhotoParams{
		ChatID:          chat.PeerID,
		MessageThreadID: messageThreadID,
		Photo:           &models.InputFileUpload{Filename: imageFilename, Data: bytes.NewReader(imageData)},
		ReplyMarkup:     replyMarkup,
	}
	if isOld {
		photoParams.Caption = MsgStaleSchedule
		photoParams.ParseMode = models.ParseModeHTML
	}
	_, err := b.SendPhoto(ctx, photoParams)
	if err != nil {
		log.Error().Err(err).Msg("Failed to send schedule photo")
		err2 := SendErrorMessage(ctx, b, &bot.SendMessageParams{
			ChatID: chat.PeerID,
			Text:   ErrMsgCouldNotSendSchedule,
		})
		return errors.Join(err, err2)
	}
	return err
}

// SchedulePageURL builds the URL of the college schedule page for conf.
// For a group the departments are not needed;
// for a teacher they are used to build the "shed" query arguments.
func SchedulePageURL(conf model.ScheduleConfig, departments []model.Department) string {
	return model.ScheduleURL(conf, departments)
}

// DepartmentsGetter fetches the list of departments needed to build
// a teacher schedule page URL.
type DepartmentsGetter interface {
	GetDepartments(context.Context) ([]model.Department, error)
}

// TeacherSchedulePageURL builds the schedule page URL for a teacher,
// falling back to CollegeScheduleURL when departments cannot be fetched.
func TeacherSchedulePageURL(ctx context.Context, deps DepartmentsGetter, teacher *model.Teacher) string {
	departments, err := deps.GetDepartments(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get departments for teacher schedule URL, using fallback")
		return CollegeScheduleURL
	}
	return SchedulePageURL(model.TeacherScheduleConfig(teacher, false), departments)
}

// daysPerRow is the maximum number of short day buttons Telegram renders on a
// single keyboard row.
const daysPerRow = 7

// dayJumpRows returns keyboard rows of day-jump buttons, one button per
// schedule day split into rows of daysPerRow. When markCurrent is set, the
// button at currentIdx is enclosed in square brackets, e.g. "[Чт]".
func dayJumpRows(value string, days []model.ScheduleDay, currentIdx int, markCurrent bool) [][]models.InlineKeyboardButton {
	rows := make([][]models.InlineKeyboardButton, 0, len(days)/daysPerRow+1)
	row := make([]models.InlineKeyboardButton, 0, daysPerRow)
	for i, day := range days {
		label := weekdayAbbr(day.Weekday)
		if markCurrent && i == currentIdx {
			label = "[" + label + "]"
		}
		row = append(row, dayJumpButton(value, i, label))
		if len(row) == daysPerRow {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

// WeekScheduleMarkup returns the keyboard for a week schedule photo.
// Besides the schedule-link and refresh buttons it adds one button per
// schedule day (in table order) that opens that day as a text message.
func WeekScheduleMarkup(conf model.ScheduleConfig, linkURL string, days []model.ScheduleDay) models.InlineKeyboardMarkup {
	value := ""
	switch {
	case conf.Group != nil:
		value = string(conf.Group.GroupName)
	case conf.Teacher != nil:
		value = conf.Teacher.TeacherID
	default:
		return models.InlineKeyboardMarkup{}
	}
	return WeekScheduleMarkupFromValue(value, days, linkURL)
}

// WeekScheduleMarkupFromValue is WeekScheduleMarkup for an already-known
// callback value. It lets non-interactive senders (messenger adapters) reuse
// the exact same keyboard as the interactive week photo.
func WeekScheduleMarkupFromValue(value string, days []model.ScheduleDay, linkURL string) models.InlineKeyboardMarkup {
	keyboard := dayJumpRows(value, days, 0, false)

	bottomRow := make([]models.InlineKeyboardButton, 0, 2)
	if linkURL != "" {
		bottomRow = append(bottomRow, ScheduleLinkButton(linkURL))
	}
	bottomRow = append(bottomRow, UpdateInlineButton(UpdateKindWeek, value))
	keyboard = append(keyboard, bottomRow)

	return models.InlineKeyboardMarkup{InlineKeyboard: keyboard}
}

// DayScheduleMarkup returns the keyboard for a text day view: one button per
// schedule day (the current day is enclosed in square brackets, e.g. "[Чт]"),
// a "Неделя" button that returns to the week photo, and the schedule link and
// refresh buttons.
func DayScheduleMarkup(value string, days []model.ScheduleDay, idx int, linkURL string) models.InlineKeyboardMarkup {
	daysRow := dayJumpRows(value, days, idx, true)

	weekRow := []models.InlineKeyboardButton{OpenWeekButton(value)}

	bottomRow := make([]models.InlineKeyboardButton, 0, 2)
	if linkURL != "" {
		bottomRow = append(bottomRow, ScheduleLinkButton(linkURL))
	}
	bottomRow = append(bottomRow, UpdateInlineButton(UpdateKindDay, value, idx))

	daysRow = append(daysRow, weekRow, bottomRow)

	return models.InlineKeyboardMarkup{InlineKeyboard: daysRow}
}

// LinkOnlyMarkup returns the keyboard with a single link button
// to the college schedule page.
func LinkOnlyMarkup(linkURL string) models.InlineKeyboardMarkup {
	return models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{{ScheduleLinkButton(linkURL)}},
	}
}

// SimpleUpdateMarkup returns a single-row keyboard with the schedule link
// (when linkURL is non-empty) and the refresh button. It is used for messages
// where day navigation is not applicable.
func SimpleUpdateMarkup(kind UpdateKind, value, linkURL string) models.InlineKeyboardMarkup {
	row := make([]models.InlineKeyboardButton, 0, 2)
	if linkURL != "" {
		row = append(row, ScheduleLinkButton(linkURL))
	}
	row = append(row, UpdateInlineButton(kind, value))
	return models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{row}}
}

// ScheduleLinkButton returns an inline link button opening the college
// schedule page.
func ScheduleLinkButton(linkURL string) models.InlineKeyboardButton {
	return models.InlineKeyboardButton{Text: ScheduleLinkLabel, URL: linkURL}
}

// callbackTimestampLayout formats the cache-busting timestamp appended to
// update button callback data to prevent edit errors when the content is unchanged.
const callbackTimestampLayout = "20060102150405"

// dayJumpButton returns a button that opens the schedule day at the given
// index, labeled with the given text.
func dayJumpButton(value string, idx int, label string) models.InlineKeyboardButton {
	return models.InlineKeyboardButton{
		Text: label,
		CallbackData: NewCallbackCommand(
			CallbackCommandUpdateDay,
			value,
			fmt.Sprintf("%d", idx),
			time.Now().Format(callbackTimestampLayout),
		).String(),
	}
}

// OpenWeekButton returns the button that shows the week schedule as a photo.
func OpenWeekButton(value string) models.InlineKeyboardButton {
	return models.InlineKeyboardButton{
		Text: "Неделя",
		CallbackData: NewCallbackCommand(
			CallbackCommandOpenWeek,
			value,
			time.Now().Format(callbackTimestampLayout),
		).String(),
	}
}

// weekdayAbbr maps a Russian weekday name (in any case) to a short
// abbreviation used as a button label on the week schedule photo.
func weekdayAbbr(weekday string) string {
	switch strings.ToLower(weekday) {
	case "понедельник":
		return "Пн"
	case "вторник":
		return "Вт"
	case "среда":
		return "Ср"
	case "четверг":
		return "Чт"
	case "пятница":
		return "Пт"
	case "суббота":
		return "Сб"
	case "воскресенье":
		return "Вс"
	default:
		if len(weekday) > 0 {
			return strings.ToUpper(weekday[:1])
		}
		return ""
	}
}

// UpdateInlineButton builds an "Обновить" button. For a day view (kind ==
// UpdateKindDay) the day index is appended so the refresh keeps the same day.
func UpdateInlineButton(kind UpdateKind, value string, extra ...int) models.InlineKeyboardButton {
	args := make([]string, 0, 3)
	args = append(args, value)
	if kind == UpdateKindDay && len(extra) > 0 {
		args = append(args, fmt.Sprintf("%d", extra[0]))
	}
	args = append(args, time.Now().Format(callbackTimestampLayout))

	command := kind.CallbackCommand()
	if kind == UpdateKindWeek {
		command = CallbackCommandUpdateWeek
	}
	return models.InlineKeyboardButton{
		Text:         "Обновить",
		CallbackData: NewCallbackCommand(command, args...).String(),
	}
}

// Deprecated: use ScheduleService.IsVacation instead.
func IsVacation(t time.Time) bool {
	if t.Month() == time.August {
		return true
	}
	if t.Month() != time.July {
		return false
	}

	// Find first sunday of July
	firstSun := firstSunday(time.July, t.Year())

	// Vacation starts from the furst Sunday of July
	return t.Equal(firstSun) || t.After(firstSun)
}

func firstSunday(m time.Month, y int) time.Time {
	date := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	weekday := date.Weekday()
	daysToAdd := (time.Sunday - weekday + 7) % 7
	if daysToAdd == 0 && weekday != time.Sunday {
		daysToAdd = 7
	}

	return date.AddDate(0, 0, int(daysToAdd))
}
