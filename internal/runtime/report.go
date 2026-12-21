package runtime

import (
	"encoding/json"
	"strings"
)

// Until the hub's report tool exists, an agent ends its last message with a
// fenced block, whatever runtime runs it:
//
//	```afm-report
//	{"status": "done", "summary": "what happened"}
//	```
const reportFence = "```afm-report"

// ParseReport returns the last afm-report block in text, or nil if there is
// none or it is not valid. A missing report is the caller's to handle (resume
// once, then stall), so it is not an error here.
func ParseReport(text string) *Report {
	start := strings.LastIndex(text, reportFence)
	if start < 0 {
		return nil
	}
	body := text[start+len(reportFence):]
	end := strings.Index(body, "```")
	if end < 0 {
		return nil
	}
	var rep Report
	if err := json.Unmarshal([]byte(body[:end]), &rep); err != nil || rep.Status == "" {
		return nil
	}
	return &rep
}
