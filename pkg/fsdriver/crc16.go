package fsdriver

// The bit order is part of the format. Both functions take the previous
// register value and return the unfinalized register for the next fragment.
// The caller owns initialization, byte order on disk and any excluded field.
var ibm16, itu16 = crc16Tables()

func crc16Tables() ([256]uint16, [256]uint16) {
	var reflected, forward [256]uint16
	for i := range reflected {
		a, b := uint16(i), uint16(i)<<8
		for range 8 {
			lo, hi := a&1, b&0x8000
			a >>= 1
			b <<= 1
			if lo != 0 {
				a ^= 0xa001
			}
			if hi != 0 {
				b ^= 0x1021
			}
		}
		reflected[i], forward[i] = a, b
	}
	return reflected, forward
}

// CRC16IBM updates the reflected 0x8005 CRC used by legacy ext group
// descriptors. To process pieces, pass each result to the next call.
func CRC16IBM(previous uint16, p []byte) uint16 {
	for _, b := range p {
		previous = previous>>8 ^ ibm16[byte(previous)^b]
	}
	return previous
}

// CRC16ITU updates the non-reflected 0x1021 CRC used by ECMA-167
// descriptor bodies. A missing fragment must not be treated as zeroes.
func CRC16ITU(previous uint16, p []byte) uint16 {
	for _, b := range p {
		previous = previous<<8 ^ itu16[byte(previous>>8)^b]
	}
	return previous
}
