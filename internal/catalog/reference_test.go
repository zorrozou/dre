package catalog

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestRuleReference(t *testing.T) {
	threshold := 0
	f := &c.CarveFilter{MinConfidence: &threshold}
	seen := map[string]bool{}
	for _, p := range profiles {
		if seen[p.rule] || p.driver == "" || len(p.rule) != 4 || len(p.prefix) > 8 || p.points < 1 || p.points > 100 {
			t.Fatal(p)
		}
		seen[p.rule] = true
	}
	if len(seen) != 56 {
		t.Fatal(len(seen))
	}
	var b firstBytes
	b.add(0, []byte("BZ"))
	b.add(2, []byte("h1"))
	hit := &c.Candidate{Driver: "bzip2", Grade: "invalid"}
	hit.ReferenceScore = b.reference(hit)
	if hit.ReferenceScore == nil || hit.ReferenceScore.Rule != "F030" || !Eligible(f, hit) {
		t.Fatal(hit)
	}
	// A reference is independent of the integrity verdict and never grants publication.
	f.MinGrade = "partial"
	if Eligible(f, hit) {
		t.Fatal("bad evidence passed")
	}
	hit.Grade = "partial"
	if !Eligible(f, hit) {
		t.Fatal("qualified fragment lost")
	}
	threshold = 98
	if Eligible(f, hit) {
		t.Fatal("threshold ignored")
	}
	b = firstBytes{}
	b.add(0, []byte("BZ"))
	b.add(3, []byte("h1"))
	if b.reference(hit) != nil {
		t.Fatal("prefix joined across gap")
	}
	b.add(2, []byte("h9"))
	if score := b.reference(hit); score == nil || score.Rule != "F031" {
		t.Fatal(score)
	}
	x := &c.Candidate{Driver: "lucene", Codec: "Lucene87StoredFieldsFastData", Grade: "verified", ReferenceScore: &c.ReferenceScore{Rule: "F065", Points: 85}}
	threshold = 0
	if Eligible(f, x) {
		t.Fatal("generic rule substituted for known codec")
	}
	x.ReferenceScore = b.reference(x)
	if !Eligible(f, x) || x.ReferenceScore.Rule != "F050" {
		t.Fatal("codec mismatch")
	}
	if Eligible(nil, x) || Eligible(&c.CarveFilter{}, x) {
		t.Fatal("unsolicited score")
	}
	x.ReferenceScore = nil
	if !Eligible(f, x) {
		t.Fatal("zero cutoff rejected unrated")
	}
	threshold = 1
	if Eligible(f, x) {
		t.Fatal("positive cutoff accepted unrated")
	}
}

func FuzzReferencePrefix(f *testing.F) {
	f.Add([]byte("BZh1"), uint8(2), uint8(4))
	f.Add([]byte("\xff\xd8\xff\xe0"), uint8(1), uint8(0))
	f.Add([]byte("GIF89a"), uint8(8), uint8(9))
	f.Fuzz(func(t *testing.T, data []byte, width, which uint8) {
		p := profiles[int(which)%len(profiles)]
		x := &c.Candidate{Driver: p.driver, Codec: p.codec}
		data = data[:min(len(data), 17)]
		var all, parts firstBytes
		all.add(0, data)
		step := 1 + int(width)%8
		for at := 0; at < len(data); at += step {
			parts.add(int64(at), data[at:min(len(data), at+step)])
		}
		if parts != all {
			t.Fatal("prefix depends on read segmentation")
		}
		a, b := all.reference(x), parts.reference(x)
		if (a == nil) != (b == nil) || a != nil && *a != *b {
			t.Fatal("class depends on read segmentation")
		}
		if a == nil {
			return
		}
		x.ReferenceScore = a
		floor := a.Points
		filter := &c.CarveFilter{MinConfidence: &floor}
		if !Eligible(filter, x) {
			t.Fatal("reference not self consistent")
		}
		floor++
		if Eligible(filter, x) {
			t.Fatal("higher floor ignored")
		}
	})
}
