package contracts

const ReadRateVersion = "+read-rate/1"

// MemberReadRate addresses a physical member of Request.Storage. It
// cannot name a missing device, an intermediate view or an attachment.
type MemberReadRate struct {
	ID             string `json:"id"`
	BytesPerSecond int64  `json:"bytes_per_second"`
}

func (q Request) Paced() bool {
	return q.Budget.SourceReadBPS != 0 || len(q.MemberReadRates) != 0
}
