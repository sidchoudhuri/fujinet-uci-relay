package main

// A 6502 for running a crunched program's unpacker, so the relay can see the
// program it unpacks. C64 memory layout and ROM switching ($00/$01), but no
// ROM contents and no chips: unpackers only move bytes around. Each byte
// remembers where it came from in the program file, so the relay can find
// the bytes of the unpacker's last jump in the file and change them.

import "errors"

type cpu6502 struct {
	a, x, y, sp, p byte
	pc             uint16
	ram            [65536]byte
	origin         [65536]int32  // file offset the byte was copied from, or -1
	writeSeq       [65536]uint32 // when the byte was last written (0: never)
	lastExec       [65536]uint32 // the write count when the byte last ran as an opcode, +1 (0: never)
	readAt         [65536]bool   // the byte was read (as data or code)
	writes         uint32
	steps          int
	aOrg, xOrg     int32
	yOrg           int32
	ddr, port      byte // $00 and $01
	raster         uint16

	// the last control transfer: where it was and where it went
	lastJump, lastJumpTo uint16
	lastKind             byte // 'J' JMP abs, 'I' JMP (ind), 'R' RTS/RTI, 'S' JSR, 'B' branch
	romCall              bool
}

const (
	flagC = 1 << iota
	flagZ
	flagI
	flagD
	flagB
	flagU
	flagV
	flagN
)

var errCPUStop = errors.New("stopped")

func newCPU() *cpu6502 {
	c := &cpu6502{sp: 0xf6, p: flagU | flagI, ddr: 0x2f, port: 0x37}
	for i := range c.origin {
		c.origin[i] = -1
	}
	c.aOrg, c.xOrg, c.yOrg = -1, -1, -1
	return c
}

func (c *cpu6502) banks() (basic, kernal, io, char bool) {
	v := c.port | ^c.ddr // inputs read as 1 (pull-ups)
	lo, hi, ch := v&1 != 0, v&2 != 0, v&4 != 0
	basic = lo && hi
	kernal = hi
	if lo || hi {
		io = ch
		char = !ch
	}
	return
}

// What the CPU sees at addr: RAM, nothing (a ROM, whose contents we don't
// have) or a chip. ok is false for ROM.
func (c *cpu6502) peek(addr uint16) (byte, bool) {
	switch {
	case addr == 0:
		return c.ddr, true
	case addr == 1:
		return c.port&c.ddr | ^c.ddr&0x37, true
	case addr >= 0xa000 && addr < 0xc000:
		if b, _, _, _ := c.banks(); b {
			return 0, false
		}
	case addr >= 0xd000 && addr < 0xe000:
		_, _, io, char := c.banks()
		if io {
			return c.readIO(addr), true
		}
		if char {
			return 0, false
		}
	case addr >= 0xe000:
		if _, k, _, _ := c.banks(); k {
			return 0, false
		}
	}
	return c.ram[addr], true
}

func (c *cpu6502) readIO(addr uint16) byte {
	switch addr {
	case 0xd012:
		c.raster++
		return byte(c.raster)
	case 0xd011:
		c.raster++
		return byte(c.raster>>1) & 0x80
	}
	return 0
}

func (c *cpu6502) read(addr uint16) byte {
	c.readAt[addr] = true
	b, _ := c.peek(addr)
	return b
}

func (c *cpu6502) isIO(addr uint16) bool {
	if addr < 0xd000 || addr >= 0xe000 {
		return false
	}
	_, _, io, _ := c.banks()
	return io
}

// A write goes to RAM (under a ROM too), except to the chips
func (c *cpu6502) write(addr uint16, v byte, org int32) {
	switch {
	case addr == 0:
		c.ddr = v
		return
	case addr == 1:
		c.port = v
		return
	case c.isIO(addr):
		return
	}
	c.ram[addr] = v
	c.origin[addr] = org
	c.writes++
	c.writeSeq[addr] = c.writes
}

func (c *cpu6502) setNZ(v byte) {
	c.p &^= flagN | flagZ
	if v == 0 {
		c.p |= flagZ
	}
	c.p |= v & 0x80
}

func (c *cpu6502) push(v byte) {
	c.write(0x100|uint16(c.sp), v, -1)
	c.sp--
}

func (c *cpu6502) pull() byte {
	c.sp++
	return c.read(0x100 | uint16(c.sp))
}

func (c *cpu6502) fetch() byte {
	b := c.read(c.pc)
	c.pc++
	return b
}

func (c *cpu6502) fetch16() uint16 {
	lo := uint16(c.fetch())
	return lo | uint16(c.fetch())<<8
}

// Addressing modes: the effective address, and the origin of an immediate
// operand (so LDA #imm / STA keeps track of self-modified jumps)
func (c *cpu6502) addr(mode byte) (uint16, int32) {
	switch mode {
	case 'i': // immediate
		a := c.pc
		c.pc++
		return a, c.origin[a]
	case 'z':
		return uint16(c.fetch()), -1
	case 'x':
		return uint16(c.fetch() + c.x), -1
	case 'y':
		return uint16(c.fetch() + c.y), -1
	case 'a':
		return c.fetch16(), -1
	case 'X':
		return c.fetch16() + uint16(c.x), -1
	case 'Y':
		return c.fetch16() + uint16(c.y), -1
	case 'n': // (zp,X)
		z := c.fetch() + c.x
		return uint16(c.read(uint16(z))) | uint16(c.read(uint16(z+1)))<<8, -1
	case 'm': // (zp),Y
		z := c.fetch()
		return (uint16(c.read(uint16(z))) | uint16(c.read(uint16(z+1)))<<8) + uint16(c.y), -1
	}
	return 0, -1
}

// The value an instruction reads, with its origin
func (c *cpu6502) load(mode byte) (byte, int32) {
	a, org := c.addr(mode)
	if mode == 'i' {
		return c.ram[a], org
	}
	return c.read(a), c.origin[a]
}

func (c *cpu6502) adc(v byte) {
	if c.p&flagD != 0 {
		lo := int(c.a&0x0f) + int(v&0x0f) + int(c.p&flagC)
		hi := int(c.a>>4) + int(v>>4)
		if lo > 9 {
			lo += 6
		}
		if lo > 0x0f {
			hi++
		}
		bin := int(c.a) + int(v) + int(c.p&flagC)
		c.p &^= flagZ | flagN | flagV | flagC
		if byte(bin) == 0 {
			c.p |= flagZ
		}
		if (hi<<4)&0x80 != 0 {
			c.p |= flagN
		}
		if (^(int(c.a) ^ int(v)))&(int(c.a)^(hi<<4))&0x80 != 0 {
			c.p |= flagV
		}
		if hi > 9 {
			hi += 6
		}
		if hi > 0x0f {
			c.p |= flagC
		}
		c.a = byte(hi<<4) | byte(lo&0x0f)
		return
	}
	s := int(c.a) + int(v) + int(c.p&flagC)
	c.p &^= flagC | flagV
	if s > 0xff {
		c.p |= flagC
	}
	if (^(c.a ^ v))&(c.a^byte(s))&0x80 != 0 {
		c.p |= flagV
	}
	c.a = byte(s)
	c.setNZ(c.a)
}

func (c *cpu6502) sbc(v byte) {
	if c.p&flagD != 0 {
		borrow := 1 - int(c.p&flagC)
		lo := int(c.a&0x0f) - int(v&0x0f) - borrow
		hi := int(c.a>>4) - int(v>>4)
		if lo < 0 {
			lo -= 6
			hi--
		}
		if hi < 0 {
			hi -= 6
		}
		s := int(c.a) - int(v) - borrow
		c.p &^= flagC | flagV
		if s >= 0 {
			c.p |= flagC
		}
		if (c.a^v)&(c.a^byte(s))&0x80 != 0 {
			c.p |= flagV
		}
		c.setNZ(byte(s))
		c.a = byte(hi<<4) | byte(lo&0x0f)
		return
	}
	c.adc(^v)
}

func (c *cpu6502) cmp(r, v byte) {
	c.p &^= flagC
	if r >= v {
		c.p |= flagC
	}
	c.setNZ(r - v)
}

func (c *cpu6502) branch(cond bool) {
	off := int8(c.fetch())
	if cond {
		c.pc = uint16(int(c.pc) + int(off))
		c.lastKind = 'B'
	}
}

// Read-modify-write
func (c *cpu6502) rmw(mode byte, f func(byte) byte) {
	if mode == 'A' {
		c.a = f(c.a)
		c.aOrg = -1
		return
	}
	a, _ := c.addr(mode)
	c.write(a, f(c.read(a)), -1)
}

func (c *cpu6502) asl(v byte) byte {
	c.p = c.p&^flagC | v>>7
	v <<= 1
	c.setNZ(v)
	return v
}

func (c *cpu6502) lsr(v byte) byte {
	c.p = c.p&^flagC | v&1
	v >>= 1
	c.setNZ(v)
	return v
}

func (c *cpu6502) rol(v byte) byte {
	in := c.p & flagC
	c.p = c.p&^flagC | v>>7
	v = v<<1 | in
	c.setNZ(v)
	return v
}

func (c *cpu6502) ror(v byte) byte {
	in := (c.p & flagC) << 7
	c.p = c.p&^flagC | v&1
	v = v>>1 | in
	c.setNZ(v)
	return v
}

var errBadOpcode = errors.New("unknown opcode")
var errROM = errors.New("jumped into ROM")

// One instruction
func (c *cpu6502) step() error {
	at := c.pc
	if _, ok := c.peek(at); !ok {
		return errROM
	}
	c.lastExec[at] = c.writes + 1
	c.steps++
	c.lastKind = 0
	op := c.fetch()

	// the ALU group: aaabbbcc with cc=01
	if op&3 == 1 {
		mode := [8]byte{'n', 'z', 'i', 'a', 'm', 'x', 'Y', 'X'}[op>>2&7]
		switch op >> 5 {
		case 0:
			v, _ := c.load(mode)
			c.a |= v
			c.aOrg = -1
			c.setNZ(c.a)
		case 1:
			v, _ := c.load(mode)
			c.a &= v
			c.aOrg = -1
			c.setNZ(c.a)
		case 2:
			v, _ := c.load(mode)
			c.a ^= v
			c.aOrg = -1
			c.setNZ(c.a)
		case 3:
			v, _ := c.load(mode)
			c.adc(v)
			c.aOrg = -1
		case 4: // STA
			if mode == 'i' {
				return errBadOpcode
			}
			a, _ := c.addr(mode)
			c.write(a, c.a, c.aOrg)
		case 5:
			v, org := c.load(mode)
			c.a = v
			c.aOrg = org
			c.setNZ(v)
		case 6:
			v, _ := c.load(mode)
			c.cmp(c.a, v)
		case 7:
			v, _ := c.load(mode)
			c.sbc(v)
			c.aOrg = -1
		}
		return nil
	}

	switch op {
	// loads and stores of X and Y
	case 0xa2, 0xa6, 0xb6, 0xae, 0xbe:
		mode := map[byte]byte{0xa2: 'i', 0xa6: 'z', 0xb6: 'y', 0xae: 'a', 0xbe: 'Y'}[op]
		c.x, c.xOrg = c.load(mode)
		c.setNZ(c.x)
	case 0xa0, 0xa4, 0xb4, 0xac, 0xbc:
		mode := map[byte]byte{0xa0: 'i', 0xa4: 'z', 0xb4: 'x', 0xac: 'a', 0xbc: 'X'}[op]
		c.y, c.yOrg = c.load(mode)
		c.setNZ(c.y)
	case 0x86, 0x96, 0x8e:
		a, _ := c.addr(map[byte]byte{0x86: 'z', 0x96: 'y', 0x8e: 'a'}[op])
		c.write(a, c.x, c.xOrg)
	case 0x84, 0x94, 0x8c:
		a, _ := c.addr(map[byte]byte{0x84: 'z', 0x94: 'x', 0x8c: 'a'}[op])
		c.write(a, c.y, c.yOrg)

	// shifts and inc/dec
	case 0x0a, 0x06, 0x16, 0x0e, 0x1e:
		c.rmw(map[byte]byte{0x0a: 'A', 0x06: 'z', 0x16: 'x', 0x0e: 'a', 0x1e: 'X'}[op], c.asl)
	case 0x4a, 0x46, 0x56, 0x4e, 0x5e:
		c.rmw(map[byte]byte{0x4a: 'A', 0x46: 'z', 0x56: 'x', 0x4e: 'a', 0x5e: 'X'}[op], c.lsr)
	case 0x2a, 0x26, 0x36, 0x2e, 0x3e:
		c.rmw(map[byte]byte{0x2a: 'A', 0x26: 'z', 0x36: 'x', 0x2e: 'a', 0x3e: 'X'}[op], c.rol)
	case 0x6a, 0x66, 0x76, 0x6e, 0x7e:
		c.rmw(map[byte]byte{0x6a: 'A', 0x66: 'z', 0x76: 'x', 0x6e: 'a', 0x7e: 'X'}[op], c.ror)
	case 0xe6, 0xf6, 0xee, 0xfe:
		c.rmw(map[byte]byte{0xe6: 'z', 0xf6: 'x', 0xee: 'a', 0xfe: 'X'}[op], func(v byte) byte { v++; c.setNZ(v); return v })
	case 0xc6, 0xd6, 0xce, 0xde:
		c.rmw(map[byte]byte{0xc6: 'z', 0xd6: 'x', 0xce: 'a', 0xde: 'X'}[op], func(v byte) byte { v--; c.setNZ(v); return v })

	case 0xe8:
		c.x++
		c.xOrg = -1
		c.setNZ(c.x)
	case 0xca:
		c.x--
		c.xOrg = -1
		c.setNZ(c.x)
	case 0xc8:
		c.y++
		c.yOrg = -1
		c.setNZ(c.y)
	case 0x88:
		c.y--
		c.yOrg = -1
		c.setNZ(c.y)

	// compares and BIT
	case 0xe0, 0xe4, 0xec:
		v, _ := c.load(map[byte]byte{0xe0: 'i', 0xe4: 'z', 0xec: 'a'}[op])
		c.cmp(c.x, v)
	case 0xc0, 0xc4, 0xcc:
		v, _ := c.load(map[byte]byte{0xc0: 'i', 0xc4: 'z', 0xcc: 'a'}[op])
		c.cmp(c.y, v)
	case 0x24, 0x2c:
		v, _ := c.load(map[byte]byte{0x24: 'z', 0x2c: 'a'}[op])
		c.p &^= flagN | flagV | flagZ
		c.p |= v & (flagN | flagV)
		if c.a&v == 0 {
			c.p |= flagZ
		}

	// transfers
	case 0xaa:
		c.x, c.xOrg = c.a, c.aOrg
		c.setNZ(c.x)
	case 0xa8:
		c.y, c.yOrg = c.a, c.aOrg
		c.setNZ(c.y)
	case 0x8a:
		c.a, c.aOrg = c.x, c.xOrg
		c.setNZ(c.a)
	case 0x98:
		c.a, c.aOrg = c.y, c.yOrg
		c.setNZ(c.a)
	case 0xba:
		c.x, c.xOrg = c.sp, -1
		c.setNZ(c.x)
	case 0x9a:
		c.sp = c.x

	// stack
	case 0x48:
		c.write(0x100|uint16(c.sp), c.a, c.aOrg)
		c.sp--
	case 0x68:
		c.sp++
		c.a, c.aOrg = c.read(0x100|uint16(c.sp)), c.origin[0x100|uint16(c.sp)]
		c.setNZ(c.a)
	case 0x08:
		c.push(c.p | flagB | flagU)
	case 0x28:
		c.p = c.pull()&^flagB | flagU

	// flags
	case 0x18:
		c.p &^= flagC
	case 0x38:
		c.p |= flagC
	case 0x58:
		c.p &^= flagI
	case 0x78:
		c.p |= flagI
	case 0xb8:
		c.p &^= flagV
	case 0xd8:
		c.p &^= flagD
	case 0xf8:
		c.p |= flagD

	// branches
	case 0x10:
		c.branch(c.p&flagN == 0)
	case 0x30:
		c.branch(c.p&flagN != 0)
	case 0x50:
		c.branch(c.p&flagV == 0)
	case 0x70:
		c.branch(c.p&flagV != 0)
	case 0x90:
		c.branch(c.p&flagC == 0)
	case 0xb0:
		c.branch(c.p&flagC != 0)
	case 0xd0:
		c.branch(c.p&flagZ == 0)
	case 0xf0:
		c.branch(c.p&flagZ != 0)

	// jumps
	case 0x4c:
		c.pc = c.fetch16()
		c.lastKind = 'J'
	case 0x6c:
		ptr := c.fetch16()
		hiPtr := ptr&0xff00 | uint16(byte(ptr)+1) // the page-wrap bug
		c.pc = uint16(c.read(ptr)) | uint16(c.read(hiPtr))<<8
		c.lastKind = 'I'
	case 0x20:
		to := c.fetch16()
		ret := c.pc - 1
		if _, ok := c.peek(to); !ok {
			// a call into a ROM routine (clear the screen, ...): skipped
			c.romCall = true
			break
		}
		c.push(byte(ret >> 8))
		c.push(byte(ret))
		c.pc = to
		c.lastKind = 'S'
	case 0x60:
		lo := uint16(c.pull())
		c.pc = (lo | uint16(c.pull())<<8) + 1
		c.lastKind = 'R'
	case 0x40:
		c.p = c.pull()&^flagB | flagU
		lo := uint16(c.pull())
		c.pc = lo | uint16(c.pull())<<8
		c.lastKind = 'R'

	// NOPs, official and the common illegal ones
	case 0xea, 0x1a, 0x3a, 0x5a, 0x7a, 0xda, 0xfa:
	case 0x80, 0x82, 0x89, 0xc2, 0xe2, 0x04, 0x44, 0x64, 0x14, 0x34, 0x54, 0x74, 0xd4, 0xf4:
		c.pc++
	case 0x0c, 0x1c, 0x3c, 0x5c, 0x7c, 0xdc, 0xfc:
		c.pc += 2

	// illegal opcodes some packers use
	case 0xa7, 0xb7, 0xaf, 0xbf, 0xa3, 0xb3: // LAX
		mode := map[byte]byte{0xa7: 'z', 0xb7: 'y', 0xaf: 'a', 0xbf: 'Y', 0xa3: 'n', 0xb3: 'm'}[op]
		v, org := c.load(mode)
		c.a, c.x, c.aOrg, c.xOrg = v, v, org, org
		c.setNZ(v)
	case 0x87, 0x97, 0x8f, 0x83: // SAX
		a, _ := c.addr(map[byte]byte{0x87: 'z', 0x97: 'y', 0x8f: 'a', 0x83: 'n'}[op])
		c.write(a, c.a&c.x, -1)
	case 0xcb: // SBX
		v := c.fetch()
		ax := c.a & c.x
		c.p &^= flagC
		if ax >= v {
			c.p |= flagC
		}
		c.x = ax - v
		c.xOrg = -1
		c.setNZ(c.x)
	case 0x4b: // ALR
		c.a &= c.fetch()
		c.a = c.lsr(c.a)
		c.aOrg = -1
	case 0x0b, 0x2b: // ANC
		c.a &= c.fetch()
		c.aOrg = -1
		c.setNZ(c.a)
		c.p = c.p&^flagC | c.a>>7

	default:
		c.pc = at
		return errBadOpcode
	}
	return nil
}
