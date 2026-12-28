package binary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/hex"
	"hash"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Use the tag numbers from the RPM release header. The two sections have
// different namespaces, including the meaning of 1000.
// https://github.com/rpm-software-management/rpm/blob/rpm-6.0.1-release/include/rpm/rpmtag.h
func rpmDigest(v rpmValue, kind uint32, sum []byte) bool {
	raw, ok := rpmSum(v, kind, len(sum))
	return ok && bytes.Equal(raw, sum)
}

func rpmSum(v rpmValue, kind uint32, n int) ([]byte, bool) {
	if v.kind != kind || v.count != 1 || len(v.raw) != 2*n+1 {
		return nil, false
	}
	raw, e := hex.DecodeString(string(v.raw[:len(v.raw)-1]))
	return raw, e == nil
}

func rpmSize(sig, h rpmSection, modern bool) (uint64, bool) {
	if modern {
		for tag := range sig.tags {
			if tag >= 1000 {
				return 0, false
			}
		}
		v, ok := h.number(5114, 4)
		if v != 6 || !ok {
			return 0, false
		}
		return h.number(5112, 5)
	}
	if _, exists := h.tags[5114]; exists {
		if v, ok := h.number(5114, 4); !ok || v != 4 {
			return 0, false
		}
	}
	total, ok := sig.number(1000, 4)
	if _, exists := sig.tags[270]; exists {
		if _, both := sig.tags[1000]; both {
			return 0, false
		}
		total, ok = sig.number(270, 5)
	}
	if !ok || total <= uint64(len(h.raw)) {
		return 0, false
	}
	n := total - uint64(len(h.raw))
	if _, exists := h.tags[5112]; exists {
		if v, ok := h.number(5112, 5); !ok || v != n {
			return 0, false
		}
	}
	return n, true
}

func rpmPayloadHead(format string, p []byte, modern bool) bool {
	switch format {
	case "gzip":
		return bytes.HasPrefix(p, []byte("\x1f\x8b\x08"))
	case "bzip2":
		return bytes.HasPrefix(p, []byte("BZh")) && len(p) >= 4 && p[3] >= '1' && p[3] <= '9'
	case "xz":
		return bytes.HasPrefix(p, []byte("\xfd7zXZ\x00"))
	case "zstd":
		return bytes.HasPrefix(p, []byte(ZstdMagic))
	case "", "none":
		if bytes.HasPrefix(p, []byte("07070X")) {
			return true
		}
		return !modern && (bytes.HasPrefix(p, []byte("070701")) || bytes.HasPrefix(p, []byte("070702")))
	}
	return false
}

func (s scope) rpmContents(h rpmSection, at, n int64, modern bool) ([]validate.Match, error) {
	sums := map[uint32]hash.Hash{5092: sha256.New()}
	for _, tag := range []uint32{5121, 5123} {
		if _, ok := h.tags[tag]; !ok && !modern {
			continue
		}
		if tag == 5121 {
			sums[tag] = sha512.New()
		} else {
			sums[tag] = sha3.New256()
		}
	}
	if _, ok := h.tags[5092]; !ok {
		return s.result(96, "unbounded", "RPM lacks supported stored payload digest")
	}
	if _, ok := h.tags[5093]; ok {
		if alg, ok := h.number(5093, 4); !ok || alg != 8 {
			return s.result(96, "failed", "unexpected RPM payload digest selector")
		}
	}
	expected := make(map[uint32][]byte)
	for tag, w := range sums {
		kind := uint32(6)
		if tag == 5092 {
			kind = 8
		}
		digest, ok := rpmSum(h.tags[tag], kind, w.Size())
		if !ok {
			return s.result(96, "failed", "missing or malformed RPM stored payload digest")
		}
		expected[tag] = digest
	}
	codec := h.text(1125)
	if _, ok := h.tags[1125]; ok && codec == "" {
		return s.result(96, "failed", "invalid RPM payload compression tag")
	}
	switch codec {
	case "gzip", "bzip2", "xz", "zstd", "", "none":
	default:
		return s.result(96, "unbounded", "unsupported RPM payload encoding")
	}
	for pos := int64(0); pos < n; {
		if e := s.ctx.Err(); e != nil {
			return nil, e
		}
		chunk := min(n-pos, int64(64<<10))
		b, ok, e := s.read(at+pos, chunk)
		if e != nil {
			return nil, e
		}
		if !ok {
			if modern {
				return s.result(at+n, "unknown", "missing bytes in RPM payload with checked length")
			}
			return s.result(96, "unbounded", "missing RPM payload, length outside checked main header")
		}
		if pos == 0 && !rpmPayloadHead(codec, b, modern) {
			return s.result(96, "failed", "unrecognized or inconsistent RPM payload encoding")
		}
		for _, w := range sums {
			_, _ = w.Write(b)
		}
		pos += chunk
	}
	for tag, w := range sums {
		if !bytes.Equal(expected[tag], w.Sum(nil)) {
			return s.result(96, "failed", "incorrect or missing RPM stored payload digest")
		}
	}
	return s.result(at+n, "passed", "RPM main header and stored payload digests agree; no origin or signature verification")
}

// RPM validates modern v4 and v6 packages. Never install, execute, extract or
// follow an embedded path. Content hashes say nothing about the publisher.
func RPM(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "rpm")
	if e != nil {
		return nil, e
	}
	lead, ok, e := s.read(0, 96)
	if e != nil || !ok || !RPMHeader(lead) {
		return nil, e
	}
	modern := lead[4] == 4
	sig, reason, e := s.rpmSection(96, 62)
	if e != nil {
		return nil, e
	}
	if reason != "" {
		return s.result(96, reason, "RPM signature section missing or inconsistent")
	}
	pos := 96 + int64(len(sig.raw))
	if pad := (-pos) & 7; pad > 0 {
		p, ok, e := s.read(pos, pad)
		if e != nil {
			return nil, e
		}
		if !ok {
			return s.short(96)
		}
		if !allZero(p) {
			return s.result(96, "failed", "invalid RPM alignment padding")
		}
		pos += pad
	}
	h, reason, e := s.rpmSection(pos, 63)
	if e != nil {
		return nil, e
	}
	if reason != "" {
		return s.result(96, reason, "RPM main header missing or inconsistent")
	}
	pos += int64(len(h.raw))
	if h.text(1000) == "" || h.text(1001) == "" || h.text(1002) == "" || h.text(1124) != "cpio" {
		return s.result(96, "failed", "missing RPM package or cpio fields")
	}
	if _, ok := sig.tags[273]; !ok {
		return s.result(96, "unbounded", "RPM lacks supported header digest")
	}
	digest := sha256.Sum256(h.raw)
	if !rpmDigest(sig.tags[273], 6, digest[:]) {
		return s.result(96, "failed", "RPM header SHA256 mismatch")
	}
	if _, ok := sig.tags[279]; ok || modern {
		sum := sha3.Sum256(h.raw)
		if !rpmDigest(sig.tags[279], 6, sum[:]) {
			return s.result(96, "failed", "incorrect or missing RPM header SHA3-256")
		}
	}
	size, ok := rpmSize(sig, h, modern)
	if !ok || size == 0 {
		return s.result(96, "failed", "invalid RPM payload size or format")
	}
	if size > uint64(s.limit-pos) {
		return s.short(96)
	}
	return s.rpmContents(h, pos, int64(size), modern)
}
