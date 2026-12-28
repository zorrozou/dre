// Package linux implements kernel-specific, read-only device binding.
// No function here discovers unrequested disks or changes a device setting.
package linux

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Observation contains transient host information. Never serialize the
// loop path, the backing inode or the raw boot identifier into a report.
type Observation struct {
	Block   c.BlockIdentity
	Size    int64
	Backing string
}

func number(dev uint64) string {
	return fmt.Sprintf("%d:%d", dev>>8&0xfff|dev>>32&0xfffff000, dev&255|dev>>12&0xffffff00)
}

func line(p string) (string, error) {
	f, e := os.Open(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	buf, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(buf) < 2 || len(buf) > 4096 || buf[len(buf)-1] != '\n' {
		return "", c.ErrUnsafe
	}
	s := string(buf[:len(buf)-1])
	if strings.ContainsAny(s, "\n\r\x00") {
		return "", c.ErrUnsafe
	}
	return s, nil
}

func numeric(p string) (int64, error) {
	raw, e := line(p)
	if e != nil {
		return 0, e
	}
	u, e := strconv.ParseUint(raw, 10, 63)
	if e != nil || strconv.FormatUint(u, 10) != raw {
		return 0, c.ErrUnsafe
	}
	return int64(u), nil
}

func bytesAt(p string) (int64, error) {
	n, e := numeric(p)
	if e != nil || n > math.MaxInt64/512 {
		return 0, c.ErrUnsafe
	}
	return n * 512, nil
}

func match(p, value string) bool {
	s, e := line(p)
	return e == nil && s == value
}

func resolve(id string) (string, error) {
	path, e := filepath.EvalSymlinks("/sys/dev/block/" + id)
	var st syscall.Statfs_t
	if e != nil || !strings.HasPrefix(path, "/sys/devices/") || syscall.Statfs(path, &st) != nil || st.Type != 0x62656572 || !match(path+"/dev", id) {
		return "", fmt.Errorf("%w: unresolved block identity", c.ErrUnsafe)
	}
	return path, nil
}

func disk(node string) (string, error) {
	if _, e := os.Lstat(node + "/partition"); errors.Is(e, os.ErrNotExist) {
		return node, nil
	}
	n, e := numeric(node + "/partition")
	if e != nil || n < 1 {
		return "", c.ErrUnsafe
	}
	return filepath.Dir(node), nil
}

func unused(p string) bool {
	f, e := os.Open(p)
	if e != nil {
		return false
	}
	defer f.Close()
	_, e = f.Readdirnames(1)
	return e == io.EOF
}

func geometry(node, whole string) (Observation, error) {
	var o Observation
	b := &o.Block
	var e error
	if b.Number, e = line(node + "/dev"); e != nil {
		return Observation{}, e
	}
	if b.Disk, e = line(whole + "/dev"); e != nil {
		return Observation{}, e
	}
	seq, e := numeric(whole + "/diskseq")
	if e != nil || seq < 1 {
		return Observation{}, fmt.Errorf("%w: disk sequence unavailable", c.ErrUnsafe)
	}
	b.Sequence = uint64(seq)
	if !match(node+"/ro", "1") || !match(whole+"/ro", "1") {
		return Observation{}, fmt.Errorf("%w: kernel read-only disk required", c.ErrUnsafe)
	}
	b.ReadOnly = true
	if !unused(node+"/holders") || node != whole && !unused(whole+"/holders") || !unused(whole+"/slaves") {
		return Observation{}, fmt.Errorf("%w: occupied or stacked device", c.ErrUnsafe)
	}
	if b.Logical, e = numeric(whole + "/queue/logical_block_size"); e != nil {
		return Observation{}, e
	}
	if b.Physical, e = numeric(whole + "/queue/physical_block_size"); e != nil {
		return Observation{}, e
	}
	if b.Logical < 512 || b.Logical > 65536 || b.Logical&(b.Logical-1) != 0 || b.Physical < b.Logical || b.Physical&(b.Physical-1) != 0 || b.Physical > 1<<30 {
		return Observation{}, fmt.Errorf("%w: invalid sector sizes", c.ErrUnsafe)
	}
	if b.Capacity, e = bytesAt(whole + "/size"); e != nil {
		return Observation{}, e
	}
	if o.Size, e = bytesAt(node + "/size"); e != nil {
		return Observation{}, e
	}
	if node != whole {
		if b.Start, e = bytesAt(node + "/start"); e != nil {
			return Observation{}, e
		}
	}
	if o.Size == 0 || o.Size > b.Capacity || b.Start > b.Capacity-o.Size || b.Start%b.Logical != 0 || o.Size%b.Logical != 0 || b.Capacity%b.Logical != 0 {
		return Observation{}, c.ErrRange
	}
	return o, nil
}

// Observe reads only the selected device's kernel metadata and, for a
// loop, stats its ordinary backing file through the same path rules as an
// image. It never opens the device node, even to query its capacity.
func Observe(fi os.FileInfo, statImage func(string) (c.Origin, error)) (Observation, error) {
	if fi == nil || fi.Mode().Type() != os.ModeDevice {
		return Observation{}, c.ErrUnsafe
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return Observation{}, c.ErrUnsafe
	}
	id := number(uint64(st.Rdev))
	node, e := resolve(id)
	if e != nil {
		return Observation{}, e
	}
	whole, e := disk(node)
	if e != nil {
		return Observation{}, e
	}
	o, e := geometry(node, whole)
	if e != nil {
		return Observation{}, e
	}
	b := &o.Block
	if b.Number != id {
		return Observation{}, c.ErrIdentity
	}
	boot, e := line("/proc/sys/kernel/random/boot_id")
	if e != nil || len(boot) != 36 {
		return Observation{}, fmt.Errorf("%w: boot identity unavailable", c.ErrUnsafe)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n%d\n", boot, whole, b.Sequence)
	if strings.HasPrefix(b.Disk, "7:") {
		dir := whole + "/loop"
		if !match(dir+"/offset", "0") || !match(dir+"/sizelimit", "0") {
			return Observation{}, fmt.Errorf("%w: sliced loop", c.ErrUnsafe)
		}
		path, e := line(dir + "/backing_file")
		if e != nil || !filepath.IsAbs(path) || strings.HasSuffix(path, " (deleted)") || statImage == nil {
			return Observation{}, c.ErrUnsafe
		}
		origin, e := statImage(path)
		if e != nil || origin.Path != path || origin.Size != b.Capacity {
			return Observation{}, fmt.Errorf("%w: unconfirmed loop backing", c.ErrUnsafe)
		}
		o.Backing = path
		fmt.Fprintf(h, "%s\n%s\n%d\n%d\n", origin.Path, origin.Object, origin.Size, origin.ModifiedNS)
	} else if strings.HasPrefix(whole, "/sys/devices/virtual/") {
		return Observation{}, fmt.Errorf("%w: unsupported virtual block device", c.ErrUnsafe)
	}
	if !match(whole+"/diskseq", strconv.FormatUint(b.Sequence, 10)) || !match(node+"/dev", id) {
		return Observation{}, c.ErrIdentity
	}
	b.Session = hex.EncodeToString(h.Sum(nil))
	return o, nil
}
