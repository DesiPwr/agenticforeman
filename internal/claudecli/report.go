package claudecli

import "github.com/DesiPwr/agenticforeman/internal/runtime"

// Report is how an agent says its turn ended: the afm-report block that
// runtime.ParseReport reads.
type Report = runtime.Report

// ParseReport returns the last afm-report block in text, or nil if there is
// none or it is not valid. The block is the runtime's, so any runtime reads
// it the same way.
func ParseReport(text string) *Report { return runtime.ParseReport(text) }
