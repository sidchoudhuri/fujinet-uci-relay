package main

// Swapping a WiC64 program's userport code for calls into the UCI WiC64
// KERNAL, as the program passes through the relay.
//
// A WiC64 program reads and writes the userport with a few instructions:
// $DD01 (data), $DD03 (direction: $FF the C64 sends, $00 it receives) and
// $DD0D (bit 4: the WiC64's handshake). Each is three bytes, as is a JSR, so
// every one is replaced in place and nothing in the program moves:
//
//	STA/STX/STY $DD01   ->  JSR put        (one byte of the request)
//	LDA/LDX/LDY $DD01   ->  JSR get        (one byte of the reply)
//	BIT $DD01           ->  JSR getbit
//	STA/STX/STY $DD03   ->  JSR dir        (sends the request when $00)
//	LDA/LDX/LDY $DD0D   ->  LDA $F747      (a $10: the handshake is always there)
//	BIT $DD0D           ->  BIT $F747
//
// $DD0D reads are only swapped where they wait for the handshake (an AND #$10
// right after, or BIT after LDA #$10), since a program may read $DD0D to
// acknowledge its own NMIs.

// The KERNAL's jump table (uci-wic64-kernal.asm), version 1
const (
	kPut    = 0xf72c
	kPutX   = 0xf72f
	kPutY   = 0xf732
	kGet    = 0xf735
	kGetX   = 0xf738
	kGetY   = 0xf73b
	kDir    = 0xf73e
	kDirX   = 0xf741
	kDirY   = 0xf744
	kFlag   = 0xf747
	kGetBit = 0xf74d
)

// Patches the WiC64 userport code in a program. Returns the program
// unchanged, and 0, if it has no userport transfers (no writes to both
// $DD01 and $DD03), so ordinary files pass through as they are.
func patchUserport(prg []byte) ([]byte, int) {
	hasData, hasDir := false, false
	for i := 0; i+2 < len(prg); i++ {
		if prg[i+2] != 0xdd {
			continue
		}
		switch {
		case (prg[i] == 0x8d || prg[i] == 0x8e || prg[i] == 0x8c) && prg[i+1] == 0x01:
			hasData = true
		case (prg[i] == 0x8d || prg[i] == 0x8e || prg[i] == 0x8c) && prg[i+1] == 0x03:
			hasDir = true
		}
	}
	if !hasData || !hasDir {
		return prg, 0
	}

	out := append([]byte{}, prg...)
	n := 0
	jsr := func(i, addr int) {
		out[i], out[i+1], out[i+2] = 0x20, byte(addr), byte(addr>>8)
		n++
	}
	for i := 0; i+2 < len(out); i++ {
		if out[i+2] != 0xdd {
			continue
		}
		op, lo := out[i], out[i+1]
		switch lo {
		case 0x01:
			switch op {
			case 0x8d:
				jsr(i, kPut)
			case 0x8e:
				jsr(i, kPutX)
			case 0x8c:
				jsr(i, kPutY)
			case 0xad:
				jsr(i, kGet)
			case 0xae:
				jsr(i, kGetX)
			case 0xac:
				jsr(i, kGetY)
			case 0x2c:
				jsr(i, kGetBit)
			default:
				continue
			}
			i += 2
		case 0x03:
			switch op {
			case 0x8d:
				jsr(i, kDir)
			case 0x8e:
				jsr(i, kDirX)
			case 0x8c:
				jsr(i, kDirY)
			default:
				continue
			}
			i += 2
		case 0x0d:
			waits := false
			switch op {
			case 0xad, 0xae, 0xac:
				// an AND #$10 within the next few bytes (some programs pad with NOPs)
				for k := i + 3; k+1 < len(out) && k <= i+8; k++ {
					if out[k] == 0x29 && out[k+1] == 0x10 {
						waits = true
						break
					}
					if out[k] != 0xea {
						break
					}
				}
			case 0x2c:
				waits = i >= 2 && out[i-2] == 0xa9 && out[i-1] == 0x10
			}
			if waits {
				out[i+1], out[i+2] = byte(kFlag&0xff), byte(kFlag>>8)
				n++
				i += 2
			}
		}
	}
	return out, n
}
