package main

// Which userport instructions to leave alone. A program can carry a second
// program as data, often crunched, which it copies into place and starts
// later (the Leisure Suit Larry demo carries its game that way). A cruncher
// keeps some code as it is, so the packed data can hold what looks like the
// second program's userport code, and patching it there corrupts that
// program. So an instruction is left alone when it comes after the BASIC SYS
// line of such a second program and isn't reached from this program's start
// by following jumps, calls and both ways of every branch (without running
// anything). Everything else is patched as before: plenty of real code is
// only reached through SYS from BASIC lines, an address table, or after
// being copied elsewhere.

// Instruction lengths, by the low five bits of the opcode
var opLen = [32]int{
	1, 2, 0, 2, 2, 2, 2, 2, 1, 2, 1, 2, 3, 3, 3, 3,
	2, 2, 0, 2, 2, 2, 2, 2, 1, 3, 1, 3, 3, 3, 3, 3,
}

func instrLen(op byte) int {
	switch op {
	case 0x20:
		return 3
	case 0x40, 0x60:
		return 1
	case 0x80, 0xa0, 0xc0, 0xe0, 0x82, 0xa2, 0xc2, 0xe2:
		return 2
	}
	return opLen[op&0x1f] // 0: a JAM opcode
}

// Marks the first byte of every instruction reached from the entries
func reachedCode(mem *[0x10000]byte, entries ...uint16) *[0x10000]bool {
	var seen [0x10000]bool
	todo := append([]uint16{}, entries...)
	for len(todo) > 0 {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for !seen[pc] {
			op := mem[pc]
			n := instrLen(op)
			if n == 0 || op == 0x00 {
				break // JAM or BRK: not code we follow
			}
			seen[pc] = true
			lo, hi := mem[pc+1], mem[pc+2]
			abs := uint16(lo) | uint16(hi)<<8
			next := pc + uint16(n)
			switch {
			case op == 0x20: // JSR
				todo = append(todo, abs)
			case op == 0x4c: // JMP
				todo = append(todo, abs)
				next = pc
			case op == 0x6c: // JMP (ind): where the pointer points now
				todo = append(todo, uint16(mem[abs])|uint16(mem[abs&0xff00|uint16(byte(abs)+1)])<<8)
				next = pc
			case op == 0x40 || op == 0x60: // RTI, RTS
				next = pc
			case op&0x1f == 0x10: // branches
				todo = append(todo, next+uint16(int8(lo)))
			}
			if next == pc {
				break
			}
			pc = next
		}
	}
	return &seen
}

// Undoes the swaps patchUserport made inside a second program carried as data.
// mem holds the program as it sits in memory; addr(i) gives the address of
// byte i of the patched buffer; own is where the program's own BASIC line is. Returns how many swaps are left.
func keepReached(orig, patched []byte, addr func(i int) int, mem *[0x10000]byte, own uint16, reached *[0x10000]bool) int {
	n := 0
	for i := 0; i < len(patched); i++ {
		if patched[i] == orig[i] {
			continue
		}
		start := i
		if patched[i] != 0x20 { // only the operand changed: LDA/BIT $DD0D
			start = i - 1
		}
		if start < 0 || start+3 > len(patched) {
			continue
		}
		a := addr(start)
		if a >= 0 && (reached[a] || !afterEmbedded(mem, own, uint16(a))) {
			n++
		} else {
			copy(patched[start:start+3], orig[start:start+3])
		}
		i = start + 2
	}
	return n
}

// patchUserport for a program file, leaving a second program inside it alone.
// A file without a SYS line is patched as before.
func patchUserportFile(prg []byte) ([]byte, int) {
	patched, n := patchUserport(prg)
	if n == 0 {
		return prg, 0
	}
	start, ok := basicSys(prg)
	if !ok {
		return patched, n
	}
	load := int(prg[0]) | int(prg[1])<<8
	var mem [0x10000]byte
	copy(mem[load:], prg[2:])
	reached := reachedCode(&mem, start)
	n = keepReached(prg, patched, func(i int) int {
		if i < 2 {
			return -1
		}
		return (load + i - 2) & 0xffff
	}, &mem, uint16(load), reached)
	if n == 0 {
		return prg, 0
	}
	return patched, n
}

// Whether a BASIC "SYS" line other than the program's own (at own) comes
// before site: the start of a second program carried as data
func afterEmbedded(mem *[0x10000]byte, own, site uint16) bool {
	for a := uint16(0x0200); a < site && a < 0xfff0; a++ {
		if a == own || mem[a+1] < 0x08 || mem[a+1] > 0x0a || mem[a+4] != 0x9e {
			continue
		}
		link := uint16(mem[a]) | uint16(mem[a+1])<<8
		// the link points just past the line's 0
		end := a + 5
		for end < a+40 && mem[end] != 0 {
			end++
		}
		digits := 0
		for k := a + 5; k < end; k++ {
			if mem[k] >= '0' && mem[k] <= '9' {
				digits++
			} else if mem[k] != ' ' {
				digits = -100
			}
		}
		if digits > 0 && mem[end] == 0 && link-0x0801 == end+1-a {
			return true
		}
	}
	return false
}
