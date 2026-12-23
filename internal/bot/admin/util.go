package adminbot

import (
	"fmt"
	"regexp"

	"github.com/azzimoda/raspishika-gx/internal/dashboard"
	"github.com/azzimoda/raspishika-gx/internal/model"
	"github.com/azzimoda/raspishika-gx/internal/reporter"
	"github.com/azzimoda/raspishika-gx/pkg/refutil"
)

// callbackDataRegexp matches a callback data that starts with command and may
// carry extra "\n"-separated arguments after it.
func callbackDataRegexp(command string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf("^%s(\n.*)*$", command))
}

func (h *handler) reportChat(chat *model.Chat) reporter.ReportBuilder {

	r := h.Report()
	if chat == nil {
		return r
	}
	return r.
		Debug("chatID", chat.PeerID).
		Debug("username", refutil.DerefOrTypeDefault(chat.UserName)).
		Debug("state", chat.State).
		Debug("department", refutil.DerefOrTypeDefault(chat.DepartmentName)).
		Debug("group", refutil.DerefOrTypeDefault(chat.GroupName)).
		Debug("daily_sending", refutil.DerefOrTypeDefault(chat.DailySendingTime)).
		Debug("pair_sending", chat.PairSending).
		Debug("change_alert", chat.ChangeAlert).
		Debug("access", chat.Access).
		Debug("dark_mode", chat.DarkMode).
		Debug("created_at", dashboard.FormatMomentLocal(chat.CreatedAt)).
		Debug("updated_at", dashboard.FormatMomentLocal(chat.UpdatedAt)).
		Platform(chat.Platform)
}
