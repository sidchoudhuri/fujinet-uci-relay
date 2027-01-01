package main

// Crunched (packed) WiC64 programs: their userport code only exists once
// they've unpacked themselves on the C64, so patchUserport finds nothing in
// the file. The relay runs the unpacker (wic64cpu.go) until it jumps into
// the code it unpacked, finds the userport accesses there, and changes the
// file so that this last jump goes through a small patcher first:
//
//	PHP, STA save
//	LDA #b0 : STA site     (three of these per swapped instruction)
//	...
//	LDA save, PLP
//	JMP entry              (where the unpacker was going)
//
// The patcher goes in a part of memory the unpacker never touches, right
// after the program (padded if needed), and the unpacker's jump is found in
// the file through the bytes' origins. Then the changed file is unpacked
// again, and only used if it arrives at the same place with the swaps made.

import (
	"bytes"
	"errors"
	"fmt"
	"log"
)

const (
	unpackMaxSteps  = 20_000_000 // a 40 KB program unpacks in a few million; this is about half a second
	unpackMinWrites = 1024       // what an unpacker writes before its last jump, at least
	// An unpacker first copies itself somewhere (a few hundred bytes) and
	// jumps there; the program it unpacks is written after that
	unpackStubWrites = 512
)

type unpacked struct {
	cpu      *cpu6502
	entry    uint16
	jumpAt   uint16 // the last jump instruction
	kind     byte
	operand  [2]int32 // file offsets of the jump's address bytes (JMP abs) or its pointer's bytes (JMP (ind))
	loadAddr uint16
}

// The address a BASIC line "SYS nnnn" starts
func basicSys(prg []byte) (uint16, bool) {
	if len(prg) < 8 || prg[0] != 0x01 || prg[1] != 0x08 {
		return 0, false
	}
	line := prg[6:]
	end := bytes.IndexByte(line, 0)
	if end < 0 {
		return 0, false
	}
	line = line[:end]
	i := bytes.IndexByte(line, 0x9e) // SYS
	if i < 0 {
		return 0, false
	}
	n := 0
	digits := 0
	for _, ch := range line[i+1:] {
		if ch == ' ' || ch == '(' {
			continue
		}
		if ch < '0' || ch > '9' {
			break
		}
		n = n*10 + int(ch-'0')
		digits++
	}
	if digits == 0 || n > 0xffff {
		return 0, false
	}
	return uint16(n), true
}

// Runs a program's unpacker until it jumps into code it has unpacked (written
// after the unpacker copied itself, and not run since: the unpacked program
// often starts where the unpacker did, at $080D). stopAt, if set, stops there instead.
func unpack(prg []byte, stopAt int) (*unpacked, error) {
	return unpackWith(prg, stopAt, nil)
}

// unpack with some memory set beforehand (what another program left there)
func unpackWith(prg []byte, stopAt int, preset map[uint16][]byte) (*unpacked, error) {
	start, ok := basicSys(prg)
	if !ok {
		return nil, errors.New("no SYS line")
	}
	load := uint16(prg[0]) | uint16(prg[1])<<8
	c := newCPU()
	for at, b := range preset {
		copy(c.ram[at:], b)
	}
	for i, b := range prg[2:] {
		a := load + uint16(i)
		c.ram[a] = b
		c.origin[a] = int32(i + 2)
	}
	// as BASIC leaves things after RUN
	c.ram[0x2b], c.ram[0x2c] = 0x01, 0x08
	end := int(load) + len(prg) - 2
	c.ram[0x2d], c.ram[0x2e] = byte(end), byte(end>>8)
	c.pc = start
	c.push(0xa7) // return into BASIC, $A7EA
	c.push(0xe9)

	for c.steps < unpackMaxSteps {
		before := c.pc
		if err := c.step(); err != nil {
			return nil, fmt.Errorf("%v at $%04x", err, before)
		}
		if c.lastKind == 0 || c.lastKind == 'B' || c.lastKind == 'S' {
			if stopAt < 0 || int(c.pc) != stopAt {
				continue
			}
		}
		to := c.pc
		if stopAt >= 0 {
			if int(to) != stopAt {
				continue
			}
		} else if c.writes < unpackMinWrites || c.writeSeq[to] == 0 || c.writeSeq[to] < c.lastExec[to] ||
			c.writeSeq[to] <= unpackStubWrites {
			continue
		}
		u := &unpacked{cpu: c, entry: to, jumpAt: before, kind: c.lastKind, loadAddr: load, operand: [2]int32{-1, -1}}
		switch c.lastKind {
		case 'J':
			u.operand = [2]int32{c.origin[before+1], c.origin[before+2]}
		case 'I':
			ptr := uint16(c.ram[before+1]) | uint16(c.ram[before+2])<<8
			u.operand = [2]int32{c.origin[ptr], c.origin[ptr&0xff00|uint16(byte(ptr)+1)]}
		}
		return u, nil
	}
	return nil, errors.New("no jump into unpacked code")
}

// The userport accesses in the unpacked program: addresses and new bytes
type portSite struct {
	addr uint16
	b    [3]byte
}

func (u *unpacked) userportSites() []portSite {
	c := u.cpu
	img := c.ram[:]
	patched, n := patchUserport(img)
	if n == 0 {
		return nil
	}
	// only code reached from where the unpacked program starts
	if keepReached(img, patched, func(i int) int { return i }, &c.ram, 0x0801, reachedCode(&c.ram, u.entry)) == 0 {
		return nil
	}
	var sites []portSite
	for a := 0x0200; a < 0x10000-2; a++ {
		if patched[a] == img[a] {
			continue
		}
		start := a
		if patched[a] != 0x20 { // only the operand changed: LDA/BIT $DD0D
			start = a - 1
		}
		// only code the unpacker wrote, or that came with the file
		if c.writeSeq[start] != 0 || c.origin[start] >= 0 {
			sites = append(sites, portSite{uint16(start), [3]byte{patched[start], patched[start+1], patched[start+2]}})
		}
		a = start + 2
	}
	return sites
}

// The patcher: see the top of this file
func patcherCode(at uint16, sites []portSite, entry uint16) []byte {
	save := at + uint16(4+15*len(sites)+4) + 3 // the byte after the JMP
	var b []byte
	b = append(b, 0x08, 0x8d, byte(save), byte(save>>8)) // PHP, STA save
	for _, s := range sites {
		for k := 0; k < 3; k++ {
			a := s.addr + uint16(k)
			b = append(b, 0xa9, s.b[k], 0x8d, byte(a), byte(a>>8))
		}
	}
	b = append(b, 0xad, byte(save), byte(save>>8), 0x28) // LDA save, PLP
	b = append(b, 0x4c, byte(entry), byte(entry>>8))
	b = append(b, 0) // save
	return b
}

// Patches a crunched WiC64 program. Returns nil when it can't (not crunched,
// an unpacker it can't follow, no userport code, nowhere for the patcher).
func patchCrunched(prg []byte) ([]byte, int, error) {
	u, err := unpack(prg, -1)
	if err != nil {
		return nil, 0, err
	}
	sites := u.userportSites()
	if len(sites) == 0 {
		return nil, 0, errors.New("no userport code after unpacking")
	}
	if u.operand[0] < 2 || u.operand[1] < 2 {
		return nil, 0, fmt.Errorf("the last jump ($%04x to $%04x) isn't taken from the file", u.jumpAt, u.entry)
	}
	// a second program carried inside, with the WiC64 library: give it the
	// stand-in (wic64nested.go) through a hand-off step after the patcher
	nested, nerr := findNested(u)
	if nerr != nil {
		log.Printf("wic64: second program left as it is: %v", nerr)
	}
	var handOff []byte
	if nested != nil {
		sites = append(sites, portSite{nested.handOff, [3]byte{0x4c, 0, 0}}) // address set below
		if handOff, nerr = nested.build(0); nerr != nil {
			log.Printf("wic64: second program left as it is: %v", nerr)
			nested, handOff = nil, nil
			sites = sites[:len(sites)-1]
		}
	}
	patcherSize := len(patcherCode(0, sites, u.entry))
	size := patcherSize + len(handOff)

	// a place for the patcher: after the program (padded up to it), never
	// written or read by the unpacker (some copy more than the file), and RAM the CPU sees when the unpacker jumps
	// (with the ROMs back in, not $A000-$BFFF)
	c := u.cpu
	end := int(u.loadAddr) + len(prg) - 2
	usable := func(a int) bool {
		if c.writeSeq[a] != 0 || c.readAt[a] || c.isIO(uint16(a)) {
			return false
		}
		_, ok := c.peek(uint16(a))
		return ok
	}
	at := -1
	for a := end; a+size <= 0xd000; a++ {
		free := true
		for k := 0; k < size; k++ {
			if !usable(a + k) {
				free = false
				a += k
				break
			}
		}
		if free {
			at = a
			break
		}
	}
	if at < 0 || at-end > 0x3000 {
		return nil, 0, errors.New("no free memory for the patcher")
	}

	out := append([]byte{}, prg...)
	out = append(out, make([]byte, at-end)...)
	if nested != nil {
		h := uint16(at + patcherSize)
		sites[len(sites)-1].b = [3]byte{0x4c, byte(h), byte(h >> 8)}
		if handOff, err = nested.build(h); err != nil {
			return nil, 0, err
		}
	}
	out = append(out, patcherCode(uint16(at), sites, u.entry)...)
	out = append(out, handOff...)
	if u.kind == 'J' {
		out[u.operand[0]], out[u.operand[1]] = byte(at), byte(at>>8)
	} else {
		return nil, 0, errors.New("JMP (indirect) at the end isn't handled yet")
	}

	// unpack the changed program: same place, swaps made
	v, err := unpack(out, int(u.entry))
	if err != nil {
		return nil, 0, fmt.Errorf("check: %v", err)
	}
	if v.cpu.a != c.a || v.cpu.x != c.x || v.cpu.y != c.y || v.cpu.sp != c.sp || v.cpu.port != c.port {
		return nil, 0, errors.New("check: different registers at the start")
	}
	for _, s := range sites {
		for k := 0; k < 3; k++ {
			if v.cpu.ram[s.addr+uint16(k)] != s.b[k] {
				return nil, 0, fmt.Errorf("check: $%04x not swapped", s.addr)
			}
		}
	}
	for a := 0x0200; a < 0x10000; a++ {
		if c.writeSeq[a] == 0 || (a >= at && a < at+size) {
			continue
		}
		// a leftover copy of the last jump's own address bytes (an unpacker
		// may move the whole file before unpacking it): changed on purpose
		if o := v.cpu.origin[a]; o == u.operand[0] || o == u.operand[1] {
			continue
		}
		want := c.ram[a]
		for _, s := range sites {
			if a >= int(s.addr) && a <= int(s.addr)+2 {
				want = s.b[a-int(s.addr)]
			}
		}
		if v.cpu.ram[a] != want {
			return nil, 0, fmt.Errorf("check: $%04x differs after unpacking", a)
		}
	}
	return out, len(sites), nil
}
