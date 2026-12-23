package dashboard

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/service"
)

// dashboardExport is the JSON file payload exported from a dashboard: the
// general+config statistics for the given period plus its human label.
type dashboardExport struct {
	Period  string                    `json:"period"`
	General *service.GeneralStatsData `json:"general"`
	Config  *service.ConfigStatsData  `json:"config"`
	Errors  *service.ErrorStatsData   `json:"errors,omitempty"`
}

// ExportStatsPayload renders the dashboard statistics as an indented JSON file
// payload ready to be sent as a document. The errors statistics are optional
// and omitted when nil.
func ExportStatsPayload(general *service.GeneralStatsData, config *service.ConfigStatsData, errors *service.ErrorStatsData, spec PeriodSpec) ([]byte, error) {
	payload, err := json.MarshalIndent(dashboardExport{
		Period:  GeneralPeriodLabel(spec),
		General: general,
		Config:  config,
		Errors:  errors,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(payload, '\n'), nil
}

// ExportFilename builds a file name for the dashboard export, e.g.
// "dashboard-2026-09-01-1d.json".
func ExportFilename(spec PeriodSpec) string {
	period := "period"
	if spec.IsRelative {
		period = FormatDuration(spec.End.Sub(spec.Start))
	} else if spec.Label != "" {
		period = strings.NewReplacer(" ", "", "→", "-", ":", "").Replace(spec.Label)
	}
	return fmt.Sprintf("dashboard-%s-%s.json", FormatMomentLocal(time.Now()), period)
}
