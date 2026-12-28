package job

import c "github.com/zorrozou/dre/internal/contracts"

func validInodeTime(t c.InodeTime, low uint32, extended bool) bool {
	if t.Low != low || extended != (t.Extra != nil) {
		return false
	}
	sec := int64(int32(low))
	if !extended {
		return t.Seconds == sec && t.State == "seconds" && t.Nanoseconds == nil
	}
	if t.Seconds != sec+(int64(*t.Extra&3)<<32) {
		return false
	}
	ns := *t.Extra >> 2
	if ns >= 1_000_000_000 {
		return t.State == "invalid_fraction" && t.Nanoseconds == nil
	}
	return t.State == "nanoseconds" && t.Nanoseconds != nil && *t.Nanoseconds == ns
}

func validInodeDetails(o c.InodeObservation, g *c.InodeGeometry) bool {
	base := o.Fields
	a := base.Details
	x := a.Linux
	if g.CreatorOS == nil || a.Creator != *g.CreatorOS || a.Creator != 0 {
		return false
	}
	if x == nil || x.Extra%4 != 0 || g.BlockSize > 65536 {
		return false
	}
	end := 128 + int64(x.Extra)
	if end > g.InodeSize || (x.VersionHigh != nil) != (end >= 156) || (x.Project != nil) != (end >= 160) || (x.Created != nil) != (end >= 148) {
		return false
	}
	if x.AttributeBlock >= 1<<48 || !x.WideAddress && x.AttributeBlock >= 1<<32 || (x.Checksum != nil) != (o.RecordCheck == "passed") || x.Checksum != nil && end < 132 && *x.Checksum > 65535 {
		return false
	}
	if !validInodeTime(x.ATime, base.ATimeLow, end >= 144) || !validInodeTime(x.CTime, base.CTimeLow, end >= 136) || !validInodeTime(x.MTime, base.MTimeLow, end >= 140) || x.Created != nil && !validInodeTime(*x.Created, x.Created.Low, end >= 152) {
		return false
	}
	state := "decoded"
	for _, stamp := range []*c.InodeTime{&x.ATime, &x.CTime, &x.MTime, x.Created} {
		if stamp != nil && stamp.State == "invalid_fraction" {
			state = "partial"
		}
	}
	huge := base.Flags&0x40000 != 0
	if huge && !x.HugeEnabled {
		return a.State == "partial" && x.Usage == nil && x.UsageState == "feature_conflict"
	}
	u := x.Usage
	if u == nil || x.UsageState != "decoded" || uint32(u.Count) != base.BlocksLow || u.Count >= 1<<48 || !x.HugeEnabled && u.Count >= 1<<32 || a.State != state {
		return false
	}
	if huge {
		return u.Unit == "filesystem_block" && u.Bytes == u.Count*uint64(g.BlockSize)
	}
	return u.Unit == "sector_512" && u.Bytes == u.Count*512
}
