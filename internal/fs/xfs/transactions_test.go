package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// exercise only the post-CRC operation assembler. Frame headers and
// cycled payloads are tested separately against generated log members.
func exampleSpan() []logFrame {
	head := make([]byte, 16)
	copy(head, "NART")
	le.PutUint32(head[8:], 42)
	le.PutUint32(head[12:], 2)
	frames := make([]logFrame, 3)
	for i := range frames {
		sector := uint32(7 + 64*i)
		frames[i] = logFrame{logRecord: logRecord{lsn: 1<<32 | uint64(sector), sector: sector, length: 64, previous: sector - 64}, tx: 42, used: 32256}
	}
	frames[0].previous = 2
	frames[0].ops = []logOperation{{txStart, nil}, {0, head}, {txMore, []byte{0x3c, 0x12}}}
	frames[1].ops = []logOperation{{txPrevious | txEnd, []byte{2, 0}}, {txMore, []byte("first")}}
	frames[2].ops = []logOperation{{txPrevious | txEnd, []byte("last")}, {txCommit, nil}}
	return frames
}

func feedLogFrames(ctx context.Context, d *disk, seq []logFrame) (logRecord, error) {
	var a logAssembly
	for i := len(seq) - 1; i >= 0; i-- {
		r, ready, e := a.accept(ctx, d, seq[i])
		if e != nil {
			return logRecord{}, e
		}
		if ready {
			if i != 0 || a.unfinished() {
				return logRecord{}, f.ErrCorrupt
			}
			return r, nil
		}
	}
	return logRecord{}, f.ErrGap
}

func TestLogAssembly(t *testing.T) {
	ctx := context.Background()
	v := exampleSpan()
	r, e := feedLogFrames(ctx, &disk{}, v)
	if e != nil || r.lsn != v[0].lsn || r.previous != 2 || len(r.buffers) != 1 || len(r.buffers[0]) != 2 || string(r.buffers[0][1]) != "firstlast" {
		t.Fatal(r, e)
	}
	for _, bad := range [][]logFrame{v[1:], v[:2], {v[0], v[2]}, {v[0], v[1], v[1], v[2]}, {v[2], v[1], v[0]}} {
		if out, e := feedLogFrames(ctx, &disk{}, bad); e == nil || out.lsn != 0 {
			t.Fatal(out, e)
		}
	}
	for i, change := range []func(*disk, []logFrame){
		func(d *disk, r []logFrame) { d.external = true },
		func(d *disk, r []logFrame) { d.v4 = true },
		func(d *disk, r []logFrame) { d.secondary = true },
		func(d *disk, r []logFrame) { r[1].tx++ },
		func(d *disk, r []logFrame) { r[1].lsn += 1 << 32 },
		func(d *disk, r []logFrame) { r[1].lsn = r[0].lsn },
		func(d *disk, r []logFrame) { r[1].length-- },
		func(d *disk, r []logFrame) { r[1].used -= 512 },
		func(d *disk, r []logFrame) { r[0].trailing = 4 },
		func(d *disk, r []logFrame) { r[2].previous++ },
		func(d *disk, r []logFrame) { r[1].unmount = true },
		func(d *disk, r []logFrame) { r[1].ops[0].flags = 0 },
		func(d *disk, r []logFrame) { r[1].ops[0].flags = txPrevious },
		func(d *disk, r []logFrame) { r[1].ops[1].flags = 0 },
		func(d *disk, r []logFrame) { r[1].ops[1].flags = txCommit },
		func(d *disk, r []logFrame) { r[1].ops[1].flags = txStart },
		func(d *disk, r []logFrame) { r[0].ops[1].data[8]++ },
		func(d *disk, r []logFrame) { r[0].ops[1].data[12]++ },
		func(d *disk, r []logFrame) { r[0].ops[0].data = []byte{1} },
		func(d *disk, r []logFrame) { r[2].ops[1].data = []byte{1} },
		func(d *disk, r []logFrame) { r[1].ops[0].data = nil },
		func(d *disk, r []logFrame) { r[0].ops[1].data = nil },
		func(d *disk, r []logFrame) { r[1].ops[0].data[0]++ },
	} {
		v = exampleSpan()
		var d disk
		change(&d, v)
		if out, e := feedLogFrames(ctx, &d, v); e == nil || len(out.buffers) > 0 || len(out.inodes) > 0 {
			t.Fatal(i, out, e)
		}
	}
}

func TestLogAssemblyLimits(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	seq := exampleSpan()
	if _, e := feedLogFrames(ctx, &disk{}, seq); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for i, a := range []logAssembly{{ops: maxLogOps}, {used: maxLogBytes}, {reverse: make([]logFrame, maxLogFrames)}} {
		frame := seq[2]
		if i == 2 {
			a.reverse[maxLogFrames-1] = seq[2]
			frame = seq[1]
		}
		if _, ready, e := a.accept(context.Background(), &disk{}, frame); ready || !errors.Is(e, f.ErrBudget) {
			t.Fatal(i, ready, e)
		}
	}
}

func FuzzLogAssembly(fz *testing.F) {
	fz.Add([]byte("payload"), uint8(2), uint8(4), uint8(0))
	fz.Add([]byte("ab"), uint8(1), uint8(0), uint8(8))
	fz.Fuzz(func(t *testing.T, data []byte, a, b, bad uint8) {
		if len(data) < 3 || len(data) > 4096 {
			return
		}
		l := 1 + int(a)%(len(data)-2)
		n := l + 1 + int(b)%(len(data)-l-1)
		parts := exampleSpan()
		parts[0].ops[2] = logOperation{0, []byte{0x3c, 0x12, 2, 0}}
		parts[0].ops = append(parts[0].ops, logOperation{txMore, data[:l]})
		parts[1].ops = []logOperation{{txPrevious | txMore, data[l:n]}}
		parts[2].ops[0].data = data[n:]
		if bad != 0 {
			parts[1].ops[0].flags ^= bad
		}
		r, e := feedLogFrames(context.Background(), &disk{}, parts)
		if bad == 0 {
			if e != nil || len(r.buffers) != 1 || len(r.buffers[0]) != 2 || !bytes.Equal(r.buffers[0][1], data) {
				t.Fatal(e, r)
			}
		} else if e == nil || len(r.buffers) != 0 {
			t.Fatal(bad, e)
		}
	})
}
