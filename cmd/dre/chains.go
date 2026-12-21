package main

import (
	"flag"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

func chainFlags(fs *flag.FlagSet, q *dre.Request) {
	var chain dre.PriorChainOptions
	fs.Func("orphan-gap-policy", "unknown intervals between independent leaves: reject (default) or zero-hypothesis", func(s string) error {
		if chain.GapPolicy != "" || s != "reject" && s != "zero-hypothesis" {
			return dre.ErrRange
		}
		chain.GapPolicy = s
		q.PriorChain = &chain
		return nil
	})
	number := func(name, description string, field *int) {
		fs.Func(name, description, func(raw string) error {
			n, e := strconv.Atoi(raw)
			if e != nil || n <= 0 || *field != 0 {
				return dre.ErrRange
			}
			*field = n
			q.PriorChain = &chain
			return nil
		})
	}
	number("max-chain-depth", "maximum pages per leaf chain", &chain.MaxDepth)
	number("max-chain-states", "cumulative leaf-chain state limit", &chain.MaxStates)
	number("max-chain-edge-checks", "cumulative search work units including overlap and index costs", &chain.MaxWork)
	number("max-inferred-gap-count", "cumulative proposed gap count, requires zero-hypothesis", &chain.MaxGaps)
	fs.Func("max-inferred-gap-bytes", "cumulative proposed gap bytes, requires zero-hypothesis", func(raw string) error {
		n, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || n <= 0 || chain.MaxGapBytes != 0 {
			return dre.ErrRange
		}
		chain.MaxGapBytes = n
		q.PriorChain = &chain
		return nil
	})
}
