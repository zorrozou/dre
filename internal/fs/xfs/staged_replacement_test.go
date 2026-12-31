package xfs

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestReassignedTarget(t *testing.T) {
	const old = 11
	const live = 12
	after := map[string]uint64{"dst": live, "same": 13}
	prior := map[string]uint64{"dst": old, "src": live, "same": 13}
	start := map[string]uint64{"dst": old, "src": live}
	images := []map[string]uint64{after, prior, start}
	if got := reassignedTarget(images, old, "dst"); got != live || prior["src"] != live || prior["dst"] != old {
		t.Fatal(got, prior)
	}
	for _, v := range []struct {
		name  string
		at    int
		key   string
		value uint64
	}{
		{"missing destination", 0, "dst", 0}, {"unchanged destination", 0, "dst", old},
		{"duplicate alias after", 0, "another", live}, {"other change", 0, "same", 14},
		{"old survives", 0, "old", old}, {"old alias", 1, "other", old},
		{"different incoming", 1, "src", 14}, {"two incoming names", 1, "other", live},
		{"no old name", 1, "dst", 0}, {"earlier different owner", 2, "dst", 13},
		{"lost incoming", 2, "src", 0}, {"earlier duplicate", 2, "other", old},
	} {
		t.Run(v.name, func(t *testing.T) {
			u := slices.Clone(images)
			u[v.at] = maps.Clone(u[v.at])
			if v.value == 0 {
				delete(u[v.at], v.key)
			} else {
				u[v.at][v.key] = v.value
			}
			if n := reassignedTarget(u, old, "dst"); n != 0 {
				t.Fatal(n)
			}
		})
	}
	if reassignedTarget(images[:2], old, "dst") != 0 || reassignedTarget(images, 0, "dst") != 0 || reassignedTarget(images, old, "") != 0 {
		t.Fatal("missing identity or history")
	}
}

// Use a small independent oracle that enumerates the possible source
// names. No input image may be changed on success or rejection.
func FuzzReassignedTarget(fz *testing.F) {
	fz.Add([]byte{2, 0, 3, 0, 1, 2, 3, 0, 1, 2, 0, 0})
	fz.Add([]byte{2, 0, 3, 0, 1, 2, 3, 0, 1, 2, 2, 0})
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, data []byte) {
		keys := []string{"d", "s", "a", "b"}
		var images, saved []map[string]uint64
		for len(data) >= 4 && len(images) < 16 {
			var m map[string]uint64
			for i, k := range keys {
				if n := uint64(data[i] % 5); n > 0 {
					if m == nil {
						m = make(map[string]uint64)
					}
					m[k] = n
				}
			}
			images = append(images, m)
			saved = append(saved, maps.Clone(m))
			data = data[4:]
		}
		var want uint64
		if len(images) >= 3 {
			candidate := images[0]["d"]
			for _, from := range keys[1:] {
				valid := candidate > 1 && images[0][from] == 0
				for _, k := range keys[1:] {
					if k != from && (images[0][k] != images[1][k] || images[0][k] == candidate || images[0][k] == 1) {
						valid = false
					}
				}
				for _, before := range images[1:] {
					if before["d"] != 1 || before[from] != candidate {
						valid = false
					}
					for _, k := range keys[1:] {
						if k != from && (before[k] == candidate || before[k] == 1) {
							valid = false
						}
					}
				}
				if valid {
					want = candidate
				}
			}
		}
		if got := reassignedTarget(images, 1, "d"); got != want {
			t.Fatalf("got %d want %d in %v", got, want, saved)
		}
		for i, m := range saved {
			if !maps.Equal(images[i], m) {
				t.Fatal("modified directory")
			}
		}
	})
}

// Unprivileged, read-only replay. The generator passes inode numbers
// recorded independently at file creation. Perturb only the parsed
// evidence in memory; prove a clean run still works after every case.
func TestLabStagedReplacement(t *testing.T) {
	if os.Getenv("DRE_STAGE_TARGET") == "" {
		t.Skip("requires xaliasstaggered")
	}
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Getenv("DRE_XFS_TEST_IMAGE") == "" {
		t.Fatal("missing lab image")
	}
	id := func(k string) uint64 {
		n, e := strconv.ParseUint(os.Getenv(k), 10, 64)
		if e != nil || n == 0 {
			t.Fatal(k, e)
		}
		return n
	}
	n, other := id("DRE_STAGE_TARGET"), id("DRE_STAGE_NEW")
	d := lab(t)
	ctx := t.Context()
	cfg := Driver{}
	p, err := cfg.Probe(ctx, d.vol)
	if err != nil {
		t.Fatal(err)
	}
	it, err := cfg.Open(ctx, d.vol, p)
	if err != nil {
		t.Fatal(err)
	}
	s := it.(*scanner)
	now, err := s.d.inodeAt(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.links[n]) != 1 || len(s.links[other]) != 1 || len(s.hist[other]) != 2 {
		t.Fatal("name or replacement count")
	}
	parent, err := strconv.ParseUint(s.links[n][0].Parent, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	h, empty := linkedCreation(s.hist[n])
	if empty == 0 || len(h) != 4 {
		t.Fatal("expected empty, allocated, unlinked, cleared and retired images")
	}
	full := h[3]
	r, err := s.d.extent(full.body)
	if err != nil {
		t.Fatal(err)
	}
	if proof, err := s.finalNames(ctx, now, h); err != nil || proof != "" {
		t.Fatal("single commit path unexpectedly matched", proof, err)
	}
	positive := func(t *testing.T) {
		t.Helper()
		candidate, finding, err := s.aliasUnlink(ctx, now, s.hist[n])
		if err != nil || finding == nil || candidate.number != n || candidate.lsn != full.lsn || !bytes.Equal(candidate.body, full.body) || !strings.Contains(finding.Reason, "both names present from empty target creation") || !strings.Contains(finding.Reason, "then full allocation") {
			t.Fatal("incomplete corroboration", err, finding)
		}
	}
	positive(t)
	timeline, err := s.splitTimeline(ctx)
	if err != nil || timeline == nil {
		t.Fatal(err)
	}
	ag := r.physical / s.d.agblocks
	if timeline.earliest[ag] == 0 || timeline.earliest[ag] >= full.lsn {
		t.Fatal("missing prior allocation evidence")
	}
	at := func(lsn uint64) int {
		i := slices.IndexFunc(s.hist[parent], func(v inode) bool { return v.lsn == lsn })
		if i < 0 {
			t.Fatalf("missing parent %d", lsn)
		}
		return i
	}
	first, allocation := at(empty), at(full.lsn)
	changes := []struct {
		name   string
		change func()
	}{
		{"missing empty creation", func() { s.hist[n] = s.hist[n][:4] }},
		{"different incarnation", func() { s.hist[n][4].gen++ }},
		{"nonempty creation", func() { s.hist[n][4].size = 1 }},
		{"missing old allocation", func() { s.hist[n] = slices.Delete(s.hist[n], 3, 4) }},
		{"changed target extent", func() { v := &s.hist[n][2]; v.body = slices.Clone(v.body); v.body[0] ^= 1 }},
		{"different incoming extent", func() { v := &s.hist[other][1]; v.body = slices.Clone(v.body); v.body[4] ^= 1 }},
		{"incoming link count", func() { s.hist[other][0].links++ }},
		{"incoming generation", func() { s.hist[other][1].gen++ }},
		{"incoming creation time", func() { s.hist[other][1].lsn++ }},
		{"missing replacement image", func() { s.hist[other] = s.hist[other][1:] }},
		{"extra incoming history", func() { s.hist[other] = append(s.hist[other], s.hist[other][1]) }},
		{"parent missing at creation", func() { s.hist[parent] = slices.Delete(s.hist[parent], first, first+1) }},
		{"parent missing at allocation", func() { s.hist[parent] = slices.Delete(s.hist[parent], allocation, allocation+1) }},
		{"different parent lineage", func() { s.hist[parent][allocation].birth++ }},
		{"wrong parent format", func() { s.hist[parent][allocation].format = extents }},
		{"ambiguous stamp", func() { s.hist[parent] = slices.Insert(s.hist[parent], first, s.hist[parent][first]) }},
		{"wrong event", func() { s.links[n][0].Change.Kind = f.LastUnlink }},
		{"wrong directory", func() { s.links[other][0].Parent = "0" }},
		{"wrong live path", func() { s.links[other][0].Path = "d/different" }},
		{"unproved replacement", func() { s.links[other][0].Proven = false }},
		{"extra alias", func() { s.links[n] = append(s.links[n], s.links[n][0]) }},
		{"occupancy only", func() { timeline.earliest[ag] = full.lsn }},
		{"lost allocation history", func() { delete(timeline.earliest, ag) }},
	}
	for _, tc := range changes {
		t.Run(tc.name, func(t *testing.T) {
			history, links, earliest := s.hist, s.links, timeline.earliest
			defer func() { s.hist, s.links, timeline.earliest = history, links, earliest; positive(t) }()
			s.hist = maps.Clone(history)
			s.links = maps.Clone(links)
			timeline.earliest = maps.Clone(earliest)
			for _, i := range []uint64{n, other, parent} {
				s.hist[i] = slices.Clone(history[i])
				s.links[i] = slices.Clone(links[i])
			}
			tc.change()
			cand, finding, e := s.aliasUnlink(ctx, now, s.hist[n])
			if e != nil || finding != nil || cand.number != 0 {
				t.Fatalf("unjustified release %v %v %v", cand.number, finding, e)
			}
		})
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, proof, e := s.aliasUnlink(cancelled, now, s.hist[n]); proof != nil || !errors.Is(e, context.Canceled) {
		t.Fatal("cancellation", proof, e)
	}
	t.Logf("stage checks %d plus cancellation", len(changes))
}
