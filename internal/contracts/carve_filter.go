package contracts

// CarveFilter selects proposed file starts and total candidate lengths.
// Block numbers start at the beginning of the granted logical view. To is
// exclusive. Zero To or Limit means no additional upper bound. Read remains
// the independent absolute authority for all evidence and exported bytes.
type CarveFilter struct {
	MaxStreamBlocks       int64  `json:"max_stream_blocks,omitempty"`
	MaxFooterSearchBlocks int64  `json:"max_footer_search_blocks,omitempty"`
	MaxFileBlocks         int64  `json:"max_file_blocks,omitempty"`
	MinGrade              string `json:"min_grade,omitempty"`
	MinConfidence         *int   `json:"min_conf,omitempty"`
	BlockSize             int64  `json:"block_size"`
	From                  int64  `json:"from"`
	To                    int64  `json:"to,omitempty"`
	Limit                 int64  `json:"limit,omitempty"`
	MinSize               int64  `json:"min_size,omitempty"`
	MaxSize               int64  `json:"max_size,omitempty"`
}

// CarveSelection separates the output filter from marker discovery.
// Context-sensitive drivers can require an index over the whole read grant.
type CarveSelection struct {
	Windows         []ValidationWindow `json:"windows,omitempty"`
	GradeExcluded   int                `json:"excluded_grade,omitempty"`
	ScoreExcluded   int                `json:"excluded_score,omitempty"`
	UnratedExcluded int                `json:"excluded_unrated,omitempty"`
	Starts          Span               `json:"starts"`
	Discovery       Span               `json:"discovery"`
	Outside         int                `json:"outside_start"`
	SizeExcluded    int                `json:"excluded_size"`
}

// Starts validates the options without multiplying an untrusted block index
// or rounding past the last short block.
func (f CarveFilter) Starts(w Span) (Span, error) {
	bs := f.BlockSize
	if !f.ValidThresholds() || !f.ValidBlockLimits() || !w.Valid() || bs < 512 || bs > 65536 || bs&(bs-1) != 0 || f.From < 0 || f.To < 0 || f.Limit < 0 || f.MinSize < 0 || f.MaxSize < 0 ||
		f.MaxSize != 0 && f.MinSize > f.MaxSize {
		return Span{}, ErrRange
	}
	blocks := (w.Length-1)/bs + 1
	if f.From >= blocks || f.To > blocks || f.To != 0 && f.To <= f.From {
		return Span{}, ErrRange
	}
	end := blocks
	if f.To > 0 {
		end = f.To
	}
	if f.Limit > 0 && f.Limit < end-f.From {
		end = f.From + f.Limit
	}
	at := w.Offset + f.From*bs
	stop := w.End()
	if end < blocks {
		stop = w.Offset + end*bs
	}
	return Span{Offset: at, Length: stop - at}, nil
}

func (f CarveFilter) SizeAllowed(n int64) bool {
	return n > 0 && n >= f.MinSize && (f.MaxSize == 0 || n <= f.MaxSize)
}

func (f CarveFilter) Allows(w, region Span) bool {
	starts, e := f.Starts(w)
	return e == nil && w.Contains(region) && region.Offset >= starts.Offset && region.Offset < starts.End() && f.SizeAllowed(region.Length)
}
