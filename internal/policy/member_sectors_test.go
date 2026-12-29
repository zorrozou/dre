package policy

import (
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"testing"
)

func TestMemberSectors(t *testing.T) {
	q := c.Request{MemberPartitions: true, Storage: &c.Storage{Target: "a", Attachments: []c.Binding{{View: "b"}}}}
	origins := []c.Origin{{ID: "a"}, {ID: "b"}, {ID: "virtual-backing"}}
	origins[0].Block.Logical = 4096
	origins[2].Block.Logical = 512
	if e := memberSectors(&q, origins); e != nil || q.SectorSize != 4096 {
		t.Fatal(e)
	}
	q.SectorSize = 512
	if e := memberSectors(&q, origins); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	origins[1].Block.Logical = 512
	q.SectorSize = 0
	if e := memberSectors(&q, origins); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
}
