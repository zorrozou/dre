package main

import (
	"github.com/zorrozou/dre/pkg/dre"
	"strconv"
	"strings"
)

func parseBlockSizes(raw string, dst *[]int64) error {
	if *dst != nil || len(raw) > 128 {
		return dre.ErrRange
	}
	items := strings.Split(raw, ",")
	if len(items) > 12 {
		return dre.ErrRange
	}
	for _, item := range items {
		b, e := strconv.ParseInt(item, 10, 64)
		if e != nil || b <= 0 || strconv.FormatInt(b, 10) != item {
			return dre.ErrRange
		}
		*dst = append(*dst, b)
	}
	return nil
}

type probeExit int

func (code probeExit) Error() string { return "block probe result " + strconv.Itoa(int(code)) }

func probeStatus(s dre.Summary) error {
	if s.BlockProbe == nil || s.Status != "completed" {
		return probeExit(1)
	}
	switch s.BlockProbe.Selection {
	case "unique_in_requested_set":
		return nil
	case "no_match":
		return probeExit(2)
	case "ambiguous":
		return probeExit(3)
	}
	return probeExit(1)
}
