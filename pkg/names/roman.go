package names

// Upper half of the Mac OS Roman character set. The ambiguous position is
// resolved below, never silently folded into either spelling. This table
// describes display code points, not the Classic HFS collation weights.
var highRoman = []rune(
	"ÄÅÇÉÑÖÜáàâäãåçéè" +
		"êëíìîïñóòôöõúùûü" +
		"†°¢£\u00a7•¶ß®©™´¨≠ÆØ" +
		"∞±≤≥¥µ∂∑∏π∫ªºΩæø" +
		"¿¡¬√ƒ≈∆«»…\u00a0ÀÃÕŒœ" +
		"–—“”‘’÷◊ÿŸ⁄€‹›ﬁﬂ" +
		"‡·‚„‰ÂÊÁËÈÍÎÏÌÓÔ" +
		"\uf8ffÒÚÛÙıˆ˜¯˘˙˚¸˝˛ˇ")

func roman(raw string, enc Encoding) (string, bool) {
	if len(raw) > 255 {
		return "", false
	}
	out := make([]rune, len(raw))
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		switch {
		case b < 128:
			out[i] = rune(b)
		case b == 0xdb && enc == MacRoman:
			return "", false
		case b == 0xdb && enc == MacRomanCurrency:
			out[i] = '¤'
		default:
			out[i] = highRoman[int(b)-128]
		}
	}
	return string(out), true
}
