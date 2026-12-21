// Package driver provides a closed registry. Only drivers explicitly named by
// a canonical plan can inspect their signatures or evaluate a candidate.
package driver

import (
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/validate/gzip"
	"github.com/zorrozou/dre/internal/validate/lucene"
	"slices"
)

type Checker func(context.Context, content.View, int64, []int64, c.Request) ([]validate.Match, error)
type Driver struct {
	Name   string
	Header string
	Footer string
	Check  Checker
}

var all = []Driver{
	{Name: "lucene", Header: "\x3f\xd7\x6c\x17", Footer: "\xc0\x28\x93\xe8", Check: func(ctx context.Context, v content.View, off int64, feet []int64, q c.Request) ([]validate.Match, error) {
		return lucene.Check(ctx, v, off, feet, q.MaxRecord)
	}},
	{Name: "gzip", Header: "\x1f\x8b\x08", Check: func(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
		return gzip.Check(ctx, v, off, q.MaxRecord, q.MaxExpanded)
	}},
}

func Names() []string {
	var names []string
	for _, d := range all {
		names = append(names, d.Name)
	}
	return names
}
func Select(names []string) ([]Driver, error) {
	if len(names) == 0 {
		return slices.Clone(all), nil
	}
	var selected []Driver
	for _, d := range all {
		if slices.Contains(names, d.Name) {
			selected = append(selected, d)
		}
	}
	if len(selected) != len(names) {
		return nil, fmt.Errorf("%w: unknown or repeated recovery driver", c.ErrGrant)
	}
	return selected, nil
}
