package main

// A crunched program can carry a second program as data, copy it to $0801
// and start it; the Leisure Suit Larry demo carries its game that way. The
// second program's WiC64 code only exists once it has unpacked itself, and
// it may run with the KERNAL switched off ($01 = $35), so swapping its
// userport accesses for calls into the KERNAL can't work. When it uses the
// WiC64 library, its wic64_execute (send a request, receive the reply) is
// replaced instead, by a stand-in that switches the KERNAL on for the length
// of the request and lets the KERNAL's own routines do it:
//
//   - the first program's patcher also redirects its jump into the second
//     program ($080D) through a hand-off step, kept after the patcher
//   - the hand-off step copies an installer into $0500 (memory the second
//     program's unpacker leaves alone) and points the unpacker's last jump
//     at it
//   - the installer copies the stand-in over the library's send and receive
//     routines (only wic64_execute uses them), puts a JMP to it at
//     wic64_execute, and starts the program
//
// The stand-in saves $0293-$02B4, the KERNAL's variables and room for an
// 18-byte switch at $02A1 that turns the KERNAL on, calls it and turns it
// back off (the stand-in itself may sit under the KERNAL, so the switch
// can't be part of it). Interrupts are off while a request runs.

import (
	"bytes"
	"errors"
	"fmt"
)

// A tiny 6502 assembler: bytes with labels, fixed up at the end
type asm6502 struct {
	org    uint16
	b      []byte
	labels map[string]uint16
	fixups []asmFixup
}

type asmFixup struct {
	at    int
	label string
	kind  byte // 'a' absolute, 'l' low byte, 'h' high byte, 'r' branch
	add   int
}

func newAsm(org uint16) *asm6502 { return &asm6502{org: org, labels: map[string]uint16{}} }

func (a *asm6502) pc() uint16        { return a.org + uint16(len(a.b)) }
func (a *asm6502) label(name string) { a.labels[name] = a.pc() }
func (a *asm6502) raw(b ...byte)     { a.b = append(a.b, b...) }

// opcode with an absolute address
func (a *asm6502) abs(op byte, addr uint16) { a.raw(op, byte(addr), byte(addr>>8)) }

// opcode with the address of a label (plus add)
func (a *asm6502) absL(op byte, name string, add int) {
	a.fixups = append(a.fixups, asmFixup{len(a.b) + 1, name, 'a', add})
	a.raw(op, 0, 0)
}

// LDA/LDX #< or #> of a label
func (a *asm6502) immL(op byte, name string, hi bool) {
	k := byte('l')
	if hi {
		k = 'h'
	}
	a.fixups = append(a.fixups, asmFixup{len(a.b) + 1, name, k, 0})
	a.raw(op, 0)
}

// a branch that may be far: the opposite branch over a JMP
func (a *asm6502) brFar(op byte, name string) {
	a.raw(op^0x20, 3)
	a.absL(0x4c, name, 0)
}

func (a *asm6502) br(op byte, name string) {
	a.fixups = append(a.fixups, asmFixup{len(a.b) + 1, name, 'r', 0})
	a.raw(op, 0)
}

func (a *asm6502) done() ([]byte, error) {
	for _, f := range a.fixups {
		t, ok := a.labels[f.label]
		if !ok {
			return nil, fmt.Errorf("no label %s", f.label)
		}
		v := int(t) + f.add
		switch f.kind {
		case 'a':
			a.b[f.at], a.b[f.at+1] = byte(v), byte(v>>8)
		case 'l':
			a.b[f.at] = byte(v)
		case 'h':
			a.b[f.at] = byte(v >> 8)
		case 'r':
			d := v - int(a.org) - (f.at + 1)
			if d < -128 || d > 127 {
				return nil, fmt.Errorf("branch to %s out of range", f.label)
			}
			a.b[f.at] = byte(int8(d))
		}
	}
	return a.b, nil
}

// copies n bytes from src to dst, in runs of up to 256 (X counts)
func (a *asm6502) copyBytes(src, dst uint16, n int, tag string) {
	for off := 0; off < n; off += 256 {
		c := n - off
		if c > 256 {
			c = 256
		}
		l := fmt.Sprintf("%s%d", tag, off)
		a.raw(0xa2, 0x00) // LDX #0
		a.label(l)
		a.raw(0xbd, byte(src+uint16(off)), byte((src+uint16(off))>>8)) // LDA src,X
		a.raw(0x9d, byte(dst+uint16(off)), byte((dst+uint16(off))>>8)) // STA dst,X
		a.raw(0xe8)                                                    // INX
		a.raw(0xe0, byte(c))                                           // CPX #c (256: 0)
		a.br(0xd0, l)                                                  // BNE
	}
}

// The KERNAL's fixed entry points (uci-wic64-kernal.asm)
const (
	kernPut   = 0xf72c
	kernGet   = 0xf735
	kernDir   = 0xf73e
	kernClose = 0xf750
)

const (
	saveFrom   = 0x0293 // the KERNAL's variables ...
	saveLen    = 34     // ... through the switch at $02A1-$02B2
	switchAt   = 0x02a1
	installAt  = 0x0500 // where the installer waits (the second unpacker leaves $0200-$07FF alone)
	switchTgt  = 7      // the switch's JSR operand
	switchPort = 12     // the switch's LDA #($01 to go back to)
)

// The switch: KERNAL on, call it, back off. Keeps A from the call and C.
var switchCode = []byte{
	0x48,       // PHA
	0xa9, 0x37, // LDA #$37
	0x85, 0x01, // STA $01
	0x68,             // PLA
	0x20, 0x00, 0x00, // JSR (set per call)
	0x08,       // PHP
	0x48,       // PHA
	0xa9, 0x00, // LDA #(the $01 the call came with)
	0x85, 0x01, // STA $01
	0x68, // PLA
	0x28, // PLP
	0x60, // RTS
}

// The library's routines and variables in a program
type wic64Lib struct {
	execute uint16 // wic64_execute
	from    uint16 // the stand-in goes in [from, to): wic64_send up to wic64_initialize
	to      uint16
	request uint16 // wic64_request; response, status, response size follow it
}

// Finds wic64_execute by its calls: initialize, send_header, BCS,
// prepare, send, BCS, receive_header, BCS
func findWiC64Lib(mem *[0x10000]byte) (*wic64Lib, error) {
	var found []*wic64Lib
	for e := 0x0200; e < 0x10000-24; e++ {
		m := mem[e:]
		if m[0] != 0x20 || m[3] != 0x20 || m[6] != 0xb0 || m[8] != 0x20 || m[11] != 0x20 ||
			m[14] != 0xb0 || m[16] != 0x20 || m[19] != 0xb0 {
			continue
		}
		w := func(i int) uint16 { return uint16(m[i]) | uint16(m[i+1])<<8 }
		initA, hdr, send, rcv := w(1), w(4), w(12), w(17)
		if !(send < hdr && hdr < rcv && rcv < initA && initA < uint16(e) && int(initA)-int(send) < 0x400) {
			continue
		}
		// send_header sets the header sizes, then reads wic64_request
		i := bytes.Index(mem[hdr:min(int(hdr)+64, 0x10000)], []byte{0xa9, 0x04, 0x8d})
		if i < 0 {
			continue
		}
		p := int(hdr) + i
		if p+12 >= 0x10000 || mem[p+5] != 0xa9 || mem[p+6] != 0x03 || mem[p+7] != 0x8d || mem[p+10] != 0xad {
			continue
		}
		found = append(found, &wic64Lib{execute: uint16(e), from: send, to: initA, request: uint16(mem[p+11]) | uint16(mem[p+12])<<8})
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("found the WiC64 library %d times", len(found))
	}
	lib := found[0]
	// nothing outside the library may call the routines being replaced
	for a := 0x0200; a < 0x10000-2; a++ {
		if a >= int(lib.from)-0x40 && a < int(lib.request) {
			continue
		}
		if mem[a] == 0x20 || mem[a] == 0x4c {
			t := uint16(mem[a+1]) | uint16(mem[a+2])<<8
			if t >= lib.from && t < lib.to {
				return nil, fmt.Errorf("$%04x calls the library's $%04x directly", a, t)
			}
		}
	}
	return lib, nil
}

// The stand-in for wic64_execute, at org: "R" and "E" requests (an "E"
// reply's size above 64 KB fails). Returns carry clear and A = the status,
// like wic64_execute.
func standInCode(org uint16, lib *wic64Lib) ([]byte, error) {
	req := lib.request
	resp := req + 2
	status := req + 8 // then the response size
	a := newAsm(org)
	setTarget := func(t uint16) {
		a.raw(0xa2, byte(t)) // LDX #<t
		a.abs(0x8e, switchAt+switchTgt)
		a.raw(0xa2, byte(t>>8)) // LDX #>t
		a.abs(0x8e, switchAt+switchTgt+1)
	}
	call := func() { a.abs(0x20, switchAt) } // JSR the switch
	dec16 := func(v, tag string) {           // decrement a 16-bit variable
		a.absL(0xad, v, 0) // LDA v
		a.br(0xd0, tag)    // BNE
		a.absL(0xce, v, 1) // DEC v+1
		a.label(tag)       //
		a.absL(0xce, v, 0) // DEC v
	}
	isZero16 := func(v, to string) { // to: when zero
		a.absL(0xad, v, 0) // LDA v
		a.absL(0x0d, v, 1) // ORA v+1
		a.br(0xf0, to)     // BEQ
	}

	a.raw(0x08, 0x78) // PHP, SEI
	a.raw(0xa2, saveLen-1)
	a.label("save")
	a.abs(0xbd, saveFrom) // LDA $0293,X
	a.absL(0x9d, "buf", 0)
	a.raw(0xca)
	a.br(0x10, "save")
	a.raw(0xa2, byte(len(switchCode)-1))
	a.label("put")
	a.absL(0xbd, "switch", 0)
	a.abs(0x9d, switchAt)
	a.raw(0xca)
	a.br(0x10, "put")
	a.raw(0xa5, 0x01)                // LDA $01
	a.abs(0x8d, switchAt+switchPort) // into the switch
	a.raw(0xa9, 0x00)                // LDA #0
	a.abs(0x8d, 0x0293)              // the KERNAL's state: idle
	a.abs(0xad, req)                 // the request's address into the reads
	a.absL(0x8d, "hd", 1)
	a.absL(0x8d, "rd", 1)
	a.abs(0xad, req+1)
	a.absL(0x8d, "hd", 2)
	a.absL(0x8d, "rd", 2)
	a.raw(0xa0, 0x00) // LDY #0: the protocol
	a.absL(0x20, "hd", 0)
	a.absL(0x8d, "proto", 0)
	a.raw(0xc9, 'R')
	a.br(0xf0, "isR")
	a.raw(0xc9, 'E')
	a.brFar(0xd0, "bad")
	a.raw(0xa0, 0x04) // "E": the size's upper 16 bits must be 0
	a.absL(0x20, "hd", 0)
	a.absL(0x8d, "tot", 0)
	a.raw(0xc8)
	a.absL(0x20, "hd", 0)
	a.absL(0x0d, "tot", 0)
	a.brFar(0xd0, "bad")
	a.raw(0xa9, 0x06)
	a.br(0xd0, "add")
	a.label("isR")
	a.raw(0xa9, 0x04)
	a.label("add") // total = header + payload size
	a.absL(0x8d, "tot", 0)
	a.raw(0xa0, 0x02)
	a.absL(0x20, "hd", 0)
	a.raw(0x18)
	a.absL(0x6d, "tot", 0)
	a.absL(0x8d, "tot", 0)
	a.raw(0xc8)
	a.absL(0x20, "hd", 0)
	a.raw(0x69, 0x00)
	a.absL(0x8d, "tot", 1)

	a.raw(0xa9, 0xff) // DDR out: sending
	setTarget(kernDir)
	call()
	setTarget(kernPut)
	a.label("send")
	isZero16("tot", "sent")
	a.label("rd")
	a.abs(0xad, 0xffff) // LDA (the request), changed above
	call()
	a.absL(0xee, "rd", 1)
	a.br(0xd0, "rd1")
	a.absL(0xee, "rd", 2)
	a.label("rd1")
	dec16("tot", "rd2")
	a.absL(0x4c, "send", 0)

	a.label("sent")
	a.raw(0xa9, 0x00) // DDR in: the request goes out, the reply comes back
	setTarget(kernDir)
	call()
	setTarget(kernGet)
	call() // the byte before the reply
	a.brFar(0xb0, "fail")
	a.raw(0xa2, 0x03) // reply header: 3 bytes, 5 for "E"
	a.absL(0xad, "proto", 0)
	a.raw(0xc9, 'E')
	a.br(0xd0, "hdrn")
	a.raw(0xa2, 0x05)
	a.label("hdrn")
	a.absL(0x8e, "tot", 0)
	a.raw(0xa0, 0x00)
	a.label("hdr")
	call()
	a.brFar(0xb0, "fail")
	a.abs(0x99, status) // STA status,Y
	a.raw(0xc8)
	a.absL(0xcc, "tot", 0) // CPY
	a.br(0xd0, "hdr")
	a.abs(0xad, resp) // the response's address into the write
	a.absL(0x8d, "wr", 1)
	a.abs(0xad, resp+1)
	a.absL(0x8d, "wr", 2)
	a.abs(0xad, status+1)
	a.absL(0x8d, "tot", 0)
	a.abs(0xad, status+2)
	a.absL(0x8d, "tot", 1)
	a.label("recv")
	isZero16("tot", "ok")
	call()
	a.brFar(0xb0, "fail")
	a.label("wr")
	a.abs(0x8d, 0xffff) // STA (the response), changed above
	a.absL(0xee, "wr", 1)
	a.br(0xd0, "wr1")
	a.absL(0xee, "wr", 2)
	a.label("wr1")
	dec16("tot", "wr2")
	a.absL(0x4c, "recv", 0)

	a.label("ok")
	setTarget(kernClose)
	call()
	a.absL(0x20, "rest", 0)
	a.raw(0x28) // PLP
	a.abs(0xad, status)
	a.raw(0x18, 0x60) // CLC, RTS
	a.label("bad")    // a request it can't send
	a.label("fail")
	setTarget(kernClose)
	call()
	a.absL(0x20, "rest", 0)
	a.raw(0x28, 0x38, 0x60) // PLP, SEC, RTS

	a.label("rest") // the saved bytes back
	a.raw(0xa2, saveLen-1)
	a.label("rest1")
	a.absL(0xbd, "buf", 0)
	a.abs(0x9d, saveFrom)
	a.raw(0xca)
	a.br(0x10, "rest1")
	a.raw(0x60)

	a.label("hd") // LDA (request),Y
	a.raw(0xb9, 0xff, 0xff, 0x60)
	a.label("switch")
	a.raw(switchCode...)
	a.label("proto")
	a.raw(0)
	a.label("tot")
	a.raw(0, 0)
	a.label("buf")
	a.raw(make([]byte, saveLen)...)
	return a.done()
}

// The installer, at installAt: copies the stand-in into place, puts a JMP
// to it at wic64_execute and starts the program. Keeps A, X and the flags.
func installerCode(lib *wic64Lib, stand []byte, entry uint16) ([]byte, error) {
	a := newAsm(installAt)
	a.raw(0x08)
	a.absL(0x8d, "sa", 0)
	a.absL(0x8e, "sx", 0)
	// the stand-in follows the installer; its address is only known at the end
	a.label("copy")
	copyAt := len(a.b)
	a.copyBytes(0, lib.from, len(stand), "c") // source fixed below
	a.raw(0xa9, 0x4c)
	a.abs(0x8d, lib.execute)
	a.raw(0xa9, byte(lib.from))
	a.abs(0x8d, lib.execute+1)
	a.raw(0xa9, byte(lib.from>>8))
	a.abs(0x8d, lib.execute+2)
	a.absL(0xae, "sx", 0)
	a.absL(0xad, "sa", 0)
	a.raw(0x28)
	a.abs(0x4c, entry)
	a.label("sa")
	a.raw(0)
	a.label("sx")
	a.raw(0)
	src := a.pc()
	a.raw(stand...)
	b, err := a.done()
	if err != nil {
		return nil, err
	}
	// point the copy loops' LDA at the stand-in's bytes here
	for k, i := 0, copyAt; k*256 < len(stand); k, i = k+1, i+13 {
		s := src + uint16(k*256)
		b[i+3], b[i+4] = byte(s), byte(s>>8)
	}
	return b, nil
}

// The hand-off step, at org in the first program's memory: puts the
// installer at installAt, points the second program's last jump at it
// (ops: where its address bytes are once the second program is at $0801)
// and goes on to the second program. Keeps A, X and the flags.
func handOffCode(org uint16, inst []byte, ops [2]uint16, start uint16) ([]byte, error) {
	a := newAsm(org)
	a.raw(0x08)
	a.absL(0x8d, "sa", 0)
	a.absL(0x8e, "sx", 0)
	copyAt := len(a.b)
	a.copyBytes(0, installAt, len(inst), "c")
	a.raw(0xa9, byte(installAt&0xff))
	a.abs(0x8d, ops[0])
	a.raw(0xa9, byte(installAt>>8))
	a.abs(0x8d, ops[1])
	a.absL(0xae, "sx", 0)
	a.absL(0xad, "sa", 0)
	a.raw(0x28)
	a.abs(0x4c, start)
	a.label("sa")
	a.raw(0)
	a.label("sx")
	a.raw(0)
	src := a.pc()
	a.raw(inst...)
	b, err := a.done()
	if err != nil {
		return nil, err
	}
	for k, i := 0, copyAt; k*256 < len(inst); k, i = k+1, i+13 {
		s := src + uint16(k*256)
		b[i+3], b[i+4] = byte(s), byte(s>>8)
	}
	return b, nil
}

// A second program carried in the unpacked first one
type nestedPlan struct {
	at      uint16 // where it is in the first program's memory
	prg     []byte // as a program file (loads at $0801)
	start   uint16 // its SYS address
	handOff uint16 // the first program's JMP to it
	second  *unpacked
	lib     *wic64Lib
	ops     [2]uint16 // its last jump's address bytes, once it is at $0801
}

// Looks for a second program in the unpacked first one and works out how
// to give it the stand-in. nil when there's none (or it can't be done; why
// is returned as an error for the log).
func findNested(u *unpacked) (*nestedPlan, error) {
	c := u.cpu
	var at uint16
	for a := uint16(0x0200); a < 0xfff0; a++ {
		if a != 0x0801 && afterEmbedded(&c.ram, 0x0801, a+1) && !afterEmbedded(&c.ram, 0x0801, a) {
			at = a
			break
		}
	}
	if at == 0 {
		return nil, nil
	}
	// up to the end of what the first program's unpacker wrote
	end := int(at)
	for gap := 0; end < 0x10000 && gap < 64; end++ {
		if c.writeSeq[end] != 0 || c.origin[end] >= 0 {
			gap = 0
		} else {
			gap++
		}
	}
	end -= 64
	prg := append([]byte{0x01, 0x08}, c.ram[at:end]...)
	start, ok := basicSys(prg)
	if !ok {
		return nil, errors.New("second program: no SYS line")
	}
	// the first program's jump into it
	var hand []uint16
	for a := 0x0200; a < 0x10000-2; a++ {
		if (a < int(at) || a >= end) && c.ram[a] == 0x4c && c.ram[a+1] == byte(start) && c.ram[a+2] == byte(start>>8) &&
			(c.writeSeq[a] != 0 || c.origin[a] >= 0) {
			hand = append(hand, uint16(a))
		}
	}
	if len(hand) != 1 {
		return nil, fmt.Errorf("second program at $%04x: %d jumps to $%04x", at, len(hand), start)
	}
	s, err := unpack(prg, -1)
	if err != nil {
		return nil, fmt.Errorf("second program: %v", err)
	}
	if s.kind != 'J' || s.operand[0] < 2 || s.operand[1] < 2 {
		return nil, errors.New("second program: its last jump isn't a JMP from the file")
	}
	for a := installAt; a < installAt+0x300; a++ {
		if s.cpu.writeSeq[a] != 0 || s.cpu.readAt[a] {
			return nil, fmt.Errorf("second program: its unpacker uses $%04x", a)
		}
	}
	lib, err := findWiC64Lib(&s.cpu.ram)
	if err != nil {
		return nil, fmt.Errorf("second program: %v", err)
	}
	return &nestedPlan{at: at, prg: prg, start: start, handOff: hand[0], second: s, lib: lib,
		ops: [2]uint16{0x0801 + uint16(s.operand[0]-2), 0x0801 + uint16(s.operand[1]-2)}}, nil
}

// Builds the hand-off step for org and checks it: the second program,
// unpacked with the installer in place, must start the same way with only
// the stand-in and the JMP to it changed.
func (n *nestedPlan) build(org uint16) ([]byte, error) {
	lib := n.lib
	stand, err := standInCode(lib.from, lib)
	if err != nil {
		return nil, err
	}
	if len(stand) > int(lib.to-lib.from) {
		return nil, fmt.Errorf("the stand-in (%d bytes) doesn't fit in $%04x-$%04x", len(stand), lib.from, lib.to-1)
	}
	inst, err := installerCode(lib, stand, n.second.entry)
	if err != nil {
		return nil, err
	}
	if len(inst) > 0x300 {
		return nil, errors.New("the installer is too big")
	}
	code, err := handOffCode(org, inst, n.ops, n.start)
	if err != nil {
		return nil, err
	}

	// the second program as the hand-off step leaves it
	prg := append([]byte{}, n.prg...)
	prg[n.second.operand[0]], prg[n.second.operand[1]] = byte(installAt&0xff), byte(installAt>>8)
	v, err := unpackWith(prg, int(n.second.entry), map[uint16][]byte{installAt: inst})
	if err != nil {
		return nil, fmt.Errorf("check: %v", err)
	}
	c := n.second.cpu
	if v.cpu.a != c.a || v.cpu.x != c.x || v.cpu.sp != c.sp || v.cpu.port != c.port || v.cpu.p != c.p {
		return nil, errors.New("check: second program: different registers at the start")
	}
	for a := 0; a < 0x10000; a++ {
		want := c.ram[a]
		switch {
		case a >= int(lib.from) && a < int(lib.from)+len(stand):
			want = stand[a-int(lib.from)]
		case a >= int(lib.execute) && a < int(lib.execute)+3:
			want = []byte{0x4c, byte(lib.from), byte(lib.from >> 8)}[a-int(lib.execute)]
		case c.writeSeq[a] == 0 || (a >= 0x0100 && a <= 0x0100+int(c.sp)):
			continue // never written, or free stack below the stack pointer
		}
		if o := v.cpu.origin[a]; o == n.second.operand[0] || o == n.second.operand[1] {
			continue
		}
		if v.cpu.ram[a] != want {
			return nil, fmt.Errorf("check: second program: $%04x differs", a)
		}
	}
	return code, nil
}
