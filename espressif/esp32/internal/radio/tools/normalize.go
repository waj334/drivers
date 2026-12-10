// Package main normalizes legacy GNU Xtensa RELA objects for static linking
// without relaxation. It preserves ELF and archive file offsets.
package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

type statistics struct {
	Objects  int `json:"objects"`
	Absolute int `json:"absolute"`
	Folded   int `json:"folded"`
	Markers  int `json:"markers"`
}

var littleEndian = binary.LittleEndian

// These records are no-ops or relaxation hints/differences whose values are
// already encoded in the target section. The targeted static linker does not
// relax instructions, and its R_NONE expression handling can crash. Remove the
// records while preserving their target bytes.
func isMarker(reloc uint32) bool {
	switch reloc {
	case 0, 11, 17, 18, 19, 57, 58, 59, 60, 61, 62, 63:
		return true
	}
	return false
}

func inRange(data []byte, offset, size uint64) bool {
	return offset <= uint64(len(data)) && size <= uint64(len(data))-offset
}

func normalizeObject(data []byte, stats *statistics, abs32 bool) ([]byte, error) {
	if len(data) < 52 || !bytes.Equal(data[:7], []byte("\x7fELF\x01\x01\x01")) {
		return nil, fmt.Errorf("expected a little-endian ELF32 object")
	}
	var header elf.Header32
	if err := binary.Read(bytes.NewReader(data[:52]), littleEndian, &header); err != nil {
		return nil, err
	}
	if elf.Type(header.Type) != elf.ET_REL || elf.Machine(header.Machine) != elf.EM_XTENSA {
		return nil, fmt.Errorf("expected ET_REL / EM_XTENSA")
	}
	if header.Version != 1 || header.Ehsize != 52 || header.Shentsize != 40 || header.Shnum == 0 {
		return nil, fmt.Errorf("unsupported ELF header or section table (including extended counts)")
	}
	shoff, shsize := uint64(header.Shoff), uint64(header.Shnum)*40
	if !inRange(data, shoff, shsize) {
		return nil, fmt.Errorf("section table outside object")
	}
	sections := make([]elf.Section32, header.Shnum)
	if err := binary.Read(bytes.NewReader(data[shoff:shoff+shsize]), littleEndian, sections); err != nil {
		return nil, err
	}
	out := bytes.Clone(data)
	seen := make(map[uint64]bool)
	for i, section := range sections {
		if elf.SectionType(section.Type) == elf.SHT_REL {
			return nil, fmt.Errorf("SHT_REL relocation section is unsupported")
		}
		if elf.SectionType(section.Type) != elf.SHT_RELA {
			continue
		}
		if elf.SectionFlag(section.Flags)&elf.SHF_COMPRESSED != 0 || section.Entsize != 12 ||
			section.Size%12 != 0 || section.Info >= uint32(len(sections)) {
			return nil, fmt.Errorf("invalid or compressed RELA section")
		}
		offset, size := uint64(section.Off), uint64(section.Size)
		if !inRange(data, offset, size) {
			return nil, fmt.Errorf("RELA section outside object")
		}
		target := sections[section.Info]
		if elf.SectionFlag(target.Flags)&elf.SHF_COMPRESSED != 0 {
			return nil, fmt.Errorf("compressed relocation target is unsupported")
		}
		write := offset
		for pos := offset; pos < offset+size; pos += 12 {
			entry := data[pos : pos+12]
			roffset := uint64(littleEndian.Uint32(entry))
			info := littleEndian.Uint32(entry[4:])
			addend := littleEndian.Uint32(entry[8:])
			reloc := info & 0xff
			if isMarker(reloc) {
				stats.Markers++
				continue
			}
			if reloc == 1 { // GNU R_XTENSA_32: S + A + *loc
				if roffset+4 > uint64(target.Size) || elf.SectionType(target.Type) == elf.SHT_NOBITS {
					return nil, fmt.Errorf("R_XTENSA_32 target is outside file-backed data")
				}
				location := uint64(target.Off) + roffset
				if !inRange(data, location, 4) {
					return nil, fmt.Errorf("R_XTENSA_32 target outside object")
				}
				if seen[location] {
					return nil, fmt.Errorf("overlapping R_XTENSA_32 relocations")
				}
				seen[location] = true
				value := littleEndian.Uint32(data[location:])
				// Unsigned addition wraps at 32 bits, including negative addends.
				addend += value
				littleEndian.PutUint32(out[location:], 0)
				if abs32 {
					info = info&^0xff | 64 // New ABI: R_XTENSA_32_ABS
				}
				stats.Absolute++
				if value != 0 {
					stats.Folded++
				}
			}
			copy(out[write:write+12], entry)
			littleEndian.PutUint32(out[write+4:], info)
			littleEndian.PutUint32(out[write+8:], addend)
			write += 12
		}
		// Compact inside the existing relocation section. Other section offsets,
		// symbol indices, and archive member/index offsets remain unchanged.
		clear(out[write : offset+size])
		littleEndian.PutUint32(out[shoff+uint64(i)*40+20:], uint32(write-offset))
	}
	stats.Objects++
	return out, nil
}

func normalize(data []byte, abs32 bool) ([]byte, statistics, error) {
	var stats statistics
	if bytes.HasPrefix(data, []byte(elf.ELFMAG)) {
		out, err := normalizeObject(data, &stats, abs32)
		return out, stats, err
	}
	if !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		return nil, stats, fmt.Errorf("expected a regular ar archive or ELF object (no thin archives)")
	}
	out := bytes.Clone(data)
	var offset uint64 = 8
	for offset < uint64(len(data)) {
		if !inRange(data, offset, 60) {
			return nil, stats, fmt.Errorf("truncated ar member header")
		}
		header := data[offset : offset+60]
		if string(header[58:]) != "`\n" {
			return nil, stats, fmt.Errorf("invalid ar member header")
		}
		name := strings.TrimSpace(string(header[:16]))
		size, err := strconv.ParseUint(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil {
			return nil, stats, fmt.Errorf("invalid ar member size: %w", err)
		}
		start := offset + 60
		if !inRange(data, start, size) {
			return nil, stats, fmt.Errorf("ar member outside archive")
		}
		var prefix uint64
		if strings.HasPrefix(name, "#1/") {
			prefix, err = strconv.ParseUint(strings.TrimSpace(name[3:]), 10, 64)
			if err != nil || prefix > size {
				return nil, stats, fmt.Errorf("invalid BSD ar filename size")
			}
		}
		member := data[start+prefix : start+size]
		if bytes.HasPrefix(member, []byte(elf.ELFMAG)) {
			normalized, err := normalizeObject(member, &stats, abs32)
			if err != nil {
				return nil, stats, fmt.Errorf("%s: %w", name, err)
			}
			copy(out[start+prefix:start+size], normalized)
		} else {
			switch name {
			case "/", "//", "/SYM64/", "__.SYMDEF", "__.SYMDEF SORTED":
			default:
				return nil, stats, fmt.Errorf("%s: non-ELF archive member", name)
			}
		}
		offset = start + size + size%2
	}
	if offset != uint64(len(data)) {
		return nil, stats, fmt.Errorf("missing ar alignment byte")
	}
	return out, stats, nil
}
