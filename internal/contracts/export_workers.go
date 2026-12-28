package contracts

const ExportVersion = "+export-workers/1"
const MaxExportWorkers = 32

// Jobs is the upper bound requested for independent output files.
// The read meter is shared: with a finite read allowance preserve the
// same source order and stopping point as a serial run. Listing and
// preview never stage files.
func (q Request) ExportWidth() int {
	if q.ListOnly || q.ReportOnly || q.Jobs <= 0 {
		return 0
	}
	if q.Budget.ReadBytes > 0 {
		return 1
	}
	return q.Jobs
}
