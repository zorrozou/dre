package safefs

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPortableNames(t *testing.T) {
	id := "ext4-" + strings.Repeat("a", 64)
	base := id + ".bin"
	for _, tc := range []struct{ leaf, stream, want string }{
		{"CON.txt", "", "CON.txt"}, {"COM1", "", "COM1"}, {"aux. ", "", "aux"},
		{"..\\..//NUL:: \x00\n..", "", "NUL"}, {"a + ? b", "", "a_b"},
		{"..", "", ""}, {"🤔", "", ""}, {"e\u0301.txt", "", "e_.txt"}, {"A\u202eB", "", "A_B"},
		{"旅行 照片.jpeg", "邮件:内容", "旅行_照片.jpeg-stream-邮件_内容"},
		{"ok", "\xff", ""}, {"\xffok", "", ""}, {"ok", "🚧", ""},
		{strings.Repeat("雨", 27), "", strings.Repeat("雨", 26)},
		{strings.Repeat("a", 110), strings.Repeat("B", 31), strings.Repeat("a", 48) + "-stream-" + strings.Repeat("B", 24)},
	} {
		name := ReadableName(id, tc.leaf, tc.stream)
		want := base
		if tc.want != "" {
			want = "DRE-" + tc.want + "+" + base
		}
		if name != want || !DeliveryName(name) || !OutputName(name+".trimmed") || Name(name) != (name == base) {
			t.Fatalf("%q %q -> %q want %q", tc.leaf, tc.stream, name, want)
		}
	}
	for _, bad := range []string{"DRE-+", "DRE-..+", "DRE-./+", "DRE-a\\+", "DRE-foo:+", "DRE-X.+", "DRE-a++", "DRE-💯+", "DRE-\\a+", "DRE-" + strings.Repeat("a", 81) + "+"} {
		if DeliveryName(bad + base) {
			t.Fatal(bad)
		}
	}
	for _, s := range []string{"DRE-a+" + id, "DRE-a+" + base + ".trimmed.trimmed", "DRE-a+" + strings.Replace(base, "aaa", "aag", 1), c.RawDataFile, c.RawIndexFile, c.RawMapFile, c.RawPartFile} {
		if DeliveryName(s) {
			t.Fatal(s)
		}
	}
}

func FuzzReadableName(f *testing.F) {
	f.Add("../A\\B:3", "")
	f.Add("测试.txt", "内容")
	f.Add("...", "\xff")
	f.Fuzz(func(t *testing.T, leaf, stream string) {
		id := "ntfs-" + strings.Repeat("3", 64)
		name := ReadableName(id, leaf, stream)
		if !strings.HasSuffix(name, id+".bin") || !utf8.ValidString(name) || len(name+trimSuffix) > 200 || strings.ContainsAny(name, "/\\:\x00") || !DeliveryName(name) || !OutputName(name+trimSuffix) || Name(name) && name != id+".bin" {
			t.Fatalf("bad %q", name)
		}
	})
}
