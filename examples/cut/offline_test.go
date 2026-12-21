package cut_test

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

// Only a lab fixture adapter. Addresses come from the formatter's
// independent debug utilities. Do not use this parser as a mount check.
type inputLog struct {
	Slot        int
	Inode, Rank uint64
	Pages       []int64
}
type set struct {
	Kind, Domain string
	Logs         []inputLog
}

func checkGFS(b []byte, physical int64, inode uint64, logical int) (uint64, bool) {
	u := binary.BigEndian
	if len(b) != 4096 || u.Uint32(b) != 0x01161970 || u.Uint32(b[4:]) != 8 || u.Uint32(b[16:]) != 800 ||
		u.Uint32(b[32:]) != 0x80000001 || u.Uint32(b[36:]) != 0 || u.Uint32(b[40:]) != uint32(logical) ||
		u.Uint64(b[64:]) != uint64(physical) || u.Uint64(b[72:]) != inode {
		return 0, false
	}
	var head [48]byte
	copy(head[:], b[:44])
	if u.Uint32(b[44:]) != crc32.ChecksumIEEE(head[:]) || u.Uint32(b[48:]) != ^crc32.Checksum(b[52:], crc32.MakeTable(crc32.Castagnoli)) {
		return 0, false
	}
	return u.Uint64(b[24:]), true
}
func checkOCFS(b []byte, uuid string) bool {
	u := binary.BigEndian
	return len(b) == 4096 && u.Uint32(b) == 0xc03b3998 && u.Uint32(b[4:]) == 4 && u.Uint32(b[12:]) == 4096 &&
		u.Uint32(b[16:]) == 2048 && u.Uint32(b[20:]) == 1 && u.Uint32(b[24:]) == 1 && u.Uint32(b[28:]) == 1 &&
		u.Uint32(b[32:]) == 0 && strings.EqualFold(hex.EncodeToString(b[48:64]), uuid)
}
func TestOfflineCut(t *testing.T) {
	dir := os.Getenv("DRE_CUT_DIRECTORY")
	if dir == "" {
		t.Skip("fresh formatting fixtures only")
	}
	if !filepath.IsAbs(dir) || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Fatal("designated lab required")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	manifest, e := root.ReadFile("manifest")
	if e != nil {
		t.Fatal(e)
	}
	var sets []set
	if e = json.Unmarshal(manifest, &sets); e != nil || len(sets) != 2 {
		t.Fatal(e)
	}
	for _, g := range sets {
		if g.Kind != "gf" && g.Kind != "oc" || len(g.Logs) != 3 {
			t.Fatal(g.Kind)
		}
		src, e := root.Open(g.Kind + ".img")
		if e != nil {
			t.Fatal(e)
		}
		defer src.Close()
		st, e := src.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() != 512<<20 || st.Mode().Perm()&0222 != 0 {
			t.Fatal(e)
		}
		v, e := f.ReaderView("image", "fresh", src, st.Size(), nil)
		if e != nil {
			t.Fatal(e)
		}
		fence := h.Fence{ID: "immediately after formatting", Domain: g.Domain, Source: "isolated unmounted fixture"}
		var logs []h.Journal
		seen := map[int64]bool{}
		for i, log := range g.Logs {
			if i != log.Slot || log.Inode == 0 {
				t.Fatal(i)
			}
			slot := strconv.Itoa(i)
			p := h.Position{Domain: g.Domain, Slot: slot, Incarnation: fmt.Sprintf("fresh-inode-%d", log.Inode), At: h.Stamp{Timeline: "journal-" + slot, Order: log.Rank}}
			fence.Heads = append(fence.Heads, p)
			var high uint64
			ranks := map[uint64]bool{}
			for j, at := range log.Pages {
				if seen[at] || at < 0 || at >= st.Size()/4096 {
					t.Fatal(at)
				}
				seen[at] = true
				b, ok, e := f.Exact(t.Context(), v, at*4096, 4096)
				if !ok || e != nil {
					t.Fatal(e)
				}
				if g.Kind == "oc" {
					if len(log.Pages) != 1 || !checkOCFS(b, g.Domain) {
						t.Fatal(i, at)
					}
					b[48] ^= 1
					if checkOCFS(b, g.Domain) {
						t.Fatal("foreign UUID")
					}
					// The separate never-mounted lab receipt is the basis for
					// rank zero. The first expected transaction alone is insufficient.
				} else {
					seq, ok := checkGFS(b, at, log.Inode, j)
					if len(log.Pages) != 2048 || !ok || seq >= 2048 || ranks[seq] {
						t.Fatal(i, j, seq, ok)
					}
					ranks[seq] = true
					high = max(high, seq)
					if j == 0 {
						for _, k := range []int{24, 80, 1098} {
							b[k] ^= 1
							if _, ok := checkGFS(b, at, log.Inode, j); ok {
								t.Fatal("corrupt page accepted")
							}
							b[k] ^= 1
						}
					}
				}
			}
			if len(log.Pages) == 0 {
				t.Fatal(i)
			}
			p.At.Order = high
			logs = append(logs, h.Journal{Head: p, Window: h.Window{Timeline: p.At.Timeline, End: high}, Source: p.Incarnation, FenceID: fence.ID, State: h.Present})
		}
		slices.Reverse(logs)
		if _, e = h.NewCut(t.Context(), fence, logs, nil); e != nil {
			t.Fatal(e)
		}
		if _, e = h.NewCut(t.Context(), fence, logs[:2], nil); e != f.ErrGap {
			t.Fatal(e)
		}
		logs[2].Head.Incarnation = "reassigned"
		if _, e = h.NewCut(t.Context(), fence, logs, nil); e != f.ErrCorrupt {
			t.Fatal(e)
		}
		t.Logf("CUT %s journals=%d pages=%d read-only headers, missing peer and slot reuse", g.Kind, len(logs), len(seen))
	}
}
