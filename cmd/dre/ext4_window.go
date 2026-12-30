package main

import (
	"flag"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

// nil distinguishes an absent option from a declared offset or group 0.
type recordCoordinates struct {
	start, size, offset      *int64
	block, first, per, group *int64
}

func (c *recordCoordinates) flags(fs *flag.FlagSet) {
	add := func(dest **int64, name, help string) {
		fs.Func(name, help, func(s string) error {
			n, e := strconv.ParseUint(s, 10, 63)
			if e != nil || *dest != nil {
				return dre.ErrRange
			}
			value := int64(n)
			*dest = &value
			return nil
		})
	}
	add(&c.start, "window-start", "volume byte offset of the supplied fragment")
	add(&c.size, "inode-size", "exact bytes per inode")
	add(&c.offset, "byte-offset", "absolute byte offset of the selected record within the volume")
	add(&c.block, "block-size", "filesystem block size in bytes")
	add(&c.first, "inode-table-block", "first block of this group's inode table")
	add(&c.per, "inodes-per-group", "number of records in a group")
	add(&c.group, "group", "optional expected group number")
}

func (c recordCoordinates) window(raw bool, number uint64) (*dre.Ext4RecordWindow, error) {
	wantsTable := c.block != nil || c.first != nil || c.per != nil || c.group != nil
	if !wantsTable && c.start == nil && c.offset == nil && c.size == nil {
		if raw && number != 0 || !raw && number == 0 {
			return nil, dre.ErrRange
		}
		return nil, nil
	}
	if !raw || c.start == nil || c.size == nil {
		return nil, dre.ErrRange
	}
	w := dre.Ext4RecordWindow{Start: *c.start, InodeSize: *c.size, ByteOffset: c.offset}
	if wantsTable {
		if c.block == nil || c.first == nil || c.per == nil || number == 0 {
			return nil, dre.ErrRange
		}
		w.Table = &dre.Ext4InodeTable{Number: number, BlockSize: *c.block, FirstBlock: *c.first, InodesPerGroup: *c.per, Group: c.group}
	} else if number != 0 {
		return nil, dre.ErrRange
	}
	if _, e := w.Position(); e != nil {
		return nil, e
	}
	return &w, nil
}
