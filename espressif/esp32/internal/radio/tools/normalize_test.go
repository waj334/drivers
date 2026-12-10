package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture builds a GNU-style object with an absolute destination symbol at
// 0x12340000. Read results through debug/elf, independently of the converter.
func fixture(t *testing.T, words []uint32, relocations []elf.Rela32) ([]byte, []elf.Section32) {
	t.Helper()
	encode := func(value any) []byte {
		var buf bytes.Buffer
		if err := binary.Write(&buf, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	names := "\x00.data\x00.rela.data\x00.symtab\x00.strtab\x00.shstrtab\x00"
	payloads := [][]byte{
		nil, encode(words), encode(relocations),
		encode([]elf.Sym32{{}, {Name: 1, Value: 0x12340000, Info: 0x10, Shndx: uint16(elf.SHN_ABS)}}),
		[]byte("\x00destination\x00"), []byte(names),
	}
	sections := []elf.Section32{
		{},
		{Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC | elf.SHF_WRITE), Addralign: 4},
		{Type: uint32(elf.SHT_RELA), Link: 3, Info: 1, Addralign: 4, Entsize: 12},
		{Type: uint32(elf.SHT_SYMTAB), Link: 4, Info: 1, Addralign: 4, Entsize: 16},
		{Type: uint32(elf.SHT_STRTAB), Addralign: 1},
		{Type: uint32(elf.SHT_STRTAB), Addralign: 1},
	}
	sectionNames := []string{"", ".data", ".rela.data", ".symtab", ".strtab", ".shstrtab"}
	data := make([]byte, 52)
	for i, payload := range payloads {
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
		if i != 0 {
			sections[i].Name = uint32(strings.Index(names, sectionNames[i]+"\x00"))
			sections[i].Off = uint32(len(data))
			sections[i].Size = uint32(len(payload))
		}
		data = append(data, payload...)
	}
	header := elf.Header32{
		Type: uint16(elf.ET_REL), Machine: uint16(elf.EM_XTENSA), Version: 1,
		Shoff: uint32(len(data)), Ehsize: 52, Shentsize: 40, Shnum: uint16(len(sections)), Shstrndx: 5,
	}
	copy(header.Ident[:], "\x7fELF\x01\x01\x01")
	data = append(data, encode(sections)...)
	copy(data, encode(header))
	return data, sections
}

func converted(t *testing.T, input []byte, abs32 bool) ([]byte, statistics) {
	t.Helper()
	saved := bytes.Clone(input)
	output, stats, err := normalize(input, abs32)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input, saved) {
		t.Fatal("modified input buffer")
	}
	if len(output) != len(input) {
		t.Fatal("changed file length")
	}
	again, _, err := normalize(output, abs32)
	if err != nil || !bytes.Equal(again, output) {
		t.Fatalf("not idempotent: %v", err)
	}
	return output, stats
}

func sectionData(t *testing.T, data []byte, name string) []byte {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := f.Section(name)
	if s == nil {
		t.Fatalf("section %s missing", name)
	}
	result, err := s.Data()
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func readRelocations(t *testing.T, data []byte) []elf.Rela32 {
	t.Helper()
	records := sectionData(t, data, ".rela.data")
	relocations := make([]elf.Rela32, len(records)/12)
	if err := binary.Read(bytes.NewReader(records), binary.LittleEndian, relocations); err != nil {
		t.Fatal(err)
	}
	return relocations
}

func TestSignedAndExplicitAddends(t *testing.T) {
	input, _ := fixture(t, []uint32{0x24, 0xfffffffc, 0xabcdef01}, []elf.Rela32{
		{Off: 0, Info: 257, Addend: 5}, {Off: 4, Info: 257, Addend: -3}, {Off: 8, Info: 275},
	})
	output, stats := converted(t, input, false)
	if got := sectionData(t, output, ".data"); !bytes.Equal(got, []byte{0, 0, 0, 0, 0, 0, 0, 0, 1, 0xef, 0xcd, 0xab}) {
		t.Fatalf("target bytes = %x", got)
	}
	relocs := readRelocations(t, output)
	if len(relocs) != 2 || relocs[0] != (elf.Rela32{Off: 0, Info: 257, Addend: 41}) ||
		relocs[1] != (elf.Rela32{Off: 4, Info: 257, Addend: -7}) {
		t.Fatalf("relocations = %+v", relocs)
	}
	if stats != (statistics{Objects: 1, Absolute: 2, Folded: 2, Markers: 1}) {
		t.Fatalf("statistics = %+v", stats)
	}
}

func TestRelaxationMarkersPreserveTarget(t *testing.T) {
	kinds := []uint32{0, 11, 17, 18, 19, 57, 58, 59, 60, 61, 62, 63}
	var relocs []elf.Rela32
	for _, kind := range kinds {
		relocs = append(relocs, elf.Rela32{Info: 256 | kind})
	}
	input, _ := fixture(t, []uint32{0x12345678}, relocs)
	output, stats := converted(t, input, false)
	if stats.Markers != len(kinds) || len(readRelocations(t, output)) != 0 {
		t.Fatalf("markers not removed: %+v", stats)
	}
	if !bytes.Equal(sectionData(t, output, ".data"), []byte{0x78, 0x56, 0x34, 0x12}) {
		t.Fatal("marker target bytes changed")
	}
}

func TestNewABIAndLLVMAddends(t *testing.T) {
	input, _ := fixture(t, []uint32{0, 12}, []elf.Rela32{{Info: 257, Addend: 17}, {Off: 4, Info: 257}})
	output, _ := converted(t, input, true)
	relocs := readRelocations(t, output)
	if len(relocs) != 2 || relocs[0] != (elf.Rela32{Info: 320, Addend: 17}) ||
		relocs[1] != (elf.Rela32{Off: 4, Info: 320, Addend: 12}) {
		t.Fatalf("relocations = %+v", relocs)
	}
}

func arMember(name string, data []byte) []byte {
	header := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8d%-10d`\n", name, 0, 0, 0, 644, len(data))
	out := append([]byte(header), data...)
	if len(data)%2 != 0 {
		out = append(out, '\n')
	}
	return out
}

func TestArchiveIndexAndOffsets(t *testing.T) {
	obj, _ := fixture(t, []uint32{4}, []elf.Rela32{{Info: 257}})
	index := arMember("/", []byte("index-offsets-unchanged"))
	for _, name := range []string{"member.o/", "#1/8"} {
		t.Run(name, func(t *testing.T) {
			payload := obj
			if name == "#1/8" {
				payload = append([]byte("member.o"), obj...)
			}
			prefix := append([]byte("!<arch>\n"), index...)
			input := append(prefix, arMember(name, payload)...)
			output, stats := converted(t, input, false)
			end := 8 + len(index) + 60
			if !bytes.Equal(output[:end], input[:end]) || stats.Folded != 1 {
				t.Fatal("archive header, index or member header changed")
			}
		})
	}
}

func TestRejectInvalidInput(t *testing.T) {
	valid, sections := fixture(t, []uint32{1}, []elf.Rela32{{Info: 257}})
	badOffset := bytes.Clone(valid)
	binary.LittleEndian.PutUint32(badOffset[sections[2].Off:], 3)
	overflow := bytes.Clone(valid)
	binary.LittleEndian.PutUint32(overflow[32:], 0xffffffff)
	badTarget := bytes.Clone(valid)
	shoff := binary.LittleEndian.Uint32(badTarget[32:])
	binary.LittleEndian.PutUint32(badTarget[shoff+2*40+28:], 0xffffffff)
	cases := [][]byte{
		[]byte("!<thin>\n"), badOffset, overflow, badTarget, valid[:60],
		append([]byte("\x7fELF"), make([]byte, 48)...),
		[]byte("!<arch>\ntruncated"),
		append([]byte("!<arch>\n"), arMember("bad", []byte{1})[:61]...),
	}
	for i, input := range cases {
		if _, _, err := normalize(input, false); err == nil {
			t.Errorf("case %d: accepted invalid input", i)
		}
	}
}

func TestLinkedAbsoluteWord(t *testing.T) {
	linker := os.Getenv("XTENSA_LLD")
	if linker == "" {
		t.Skip("set XTENSA_LLD for real linker check")
	}
	input, _ := fixture(t, []uint32{0x24}, []elf.Rela32{{Info: 257, Addend: 5}})
	output, _ := converted(t, input, false)
	dir := t.TempDir()
	obj, image := filepath.Join(dir, "input.o"), filepath.Join(dir, "output.elf")
	if err := os.WriteFile(obj, output, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(linker, obj, "-o", image, "--entry=destination", "--image-base=0", "--section-start=.data=0x2000")
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("link: %v\n%s", err, log)
	}
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(sectionData(t, data, ".data")); got != 0x12340029 {
		t.Fatalf("linked word = %#x, want %#x", got, 0x12340029)
	}
}

func TestArchiveManifest(t *testing.T) {
	var manifest struct {
		Archives []struct {
			Path             string `json:"path"`
			OriginalSHA256   string `json:"original_sha256"`
			NormalizedSHA256 string `json:"normalized_sha256"`
			statistics
		} `json:"archives"`
	}
	data, err := os.ReadFile("normalization.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Archives) != 13 {
		t.Fatalf("manifest has %d archives, want 13", len(manifest.Archives))
	}
	for _, archive := range manifest.Archives {
		t.Run(archive.Path, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("../../../../..", filepath.FromSlash(archive.Path)))
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != archive.NormalizedSHA256 {
				t.Fatalf("normalized SHA-256 = %s", got)
			}
			converted(t, data, false)
			// Optional original blobs allow full reproduction without requiring
			// Git history or external tools in the normal test run.
			if root := os.Getenv("XTENSA_ORIGINAL_ARCHIVES"); root != "" {
				original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(archive.Path)))
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprintf("%x", sha256.Sum256(original)); got != archive.OriginalSHA256 {
					t.Fatalf("original SHA-256 = %s", got)
				}
				output, stats := converted(t, original, false)
				if !bytes.Equal(output, data) || stats != archive.statistics {
					t.Fatalf("original archive reproduction failed: statistics %+v, want %+v", stats, archive.statistics)
				}
			}
		})
	}
}

func TestCLIAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.o")
	input, _ := fixture(t, []uint32{4}, []elf.Rela32{{Info: 257}})
	if err := os.WriteFile(path, input, 0o640); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--abs32", path, path}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	result, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if relocs := readRelocations(t, result); len(relocs) != 1 || relocs[0].Info != 320 || relocs[0].Addend != 4 {
		t.Fatalf("CLI relocation = %+v", relocs)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("output permissions not preserved: %v", err)
	}
	bad := filepath.Join(dir, "bad.a")
	if err := os.WriteFile(bad, []byte("!<thin>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{bad, path}, &stdout, &stderr); err == nil {
		t.Fatal("accepted invalid input")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, result) {
		t.Fatalf("invalid conversion modified destination: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("temporary file leaked: %v", err)
	}
}
