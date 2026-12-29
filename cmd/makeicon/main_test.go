package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

func testPNGs(t *testing.T) map[int][]byte {
	t.Helper()
	pngs := map[int][]byte{}
	for _, s := range iconSizes {
		pngs[s] = iconPNG(s)
		if !bytes.HasPrefix(pngs[s], []byte("\x89PNG")) {
			t.Fatalf("ikon %d bukan PNG", s)
		}
	}
	return pngs
}

func TestICOValidMultiSize(t *testing.T) {
	pngs := testPNGs(t)
	ico := buildICO(pngs)
	if binary.LittleEndian.Uint16(ico[0:]) != 0 || binary.LittleEndian.Uint16(ico[2:]) != 1 {
		t.Fatal("header ICO salah")
	}
	count := int(binary.LittleEndian.Uint16(ico[4:]))
	if count != len(iconSizes) {
		t.Fatalf("jumlah entri ICO = %d, mau %d", count, len(iconSizes))
	}
	for i, s := range iconSizes {
		entry := ico[6+i*16:]
		want := byte(s)
		if s == 256 {
			want = 0
		}
		if entry[0] != want || entry[1] != want {
			t.Fatalf("entri %d ukuran byte salah: %d", i, entry[0])
		}
		size := binary.LittleEndian.Uint32(entry[8:])
		offset := binary.LittleEndian.Uint32(entry[12:])
		if int(size) != len(pngs[s]) || !bytes.Equal(ico[offset:offset+size], pngs[s]) {
			t.Fatalf("entri %d data PNG tidak cocok", i)
		}
	}
}

func TestSysoStructure(t *testing.T) {
	pngs := testPNGs(t)
	syso := sysoFor(pngs, "WahidHost Pro", "WahidHost Pro Setup — Installer", "WahidHost-Pro-Setup.exe")
	if binary.LittleEndian.Uint16(syso[0:]) != 0x8664 {
		t.Fatal("machine COFF bukan AMD64")
	}
	if binary.LittleEndian.Uint16(syso[2:]) != 1 {
		t.Fatal("jumlah section bukan 1")
	}
	if string(syso[20:25]) != ".rsrc" {
		t.Fatalf("nama section = %q", syso[20:28])
	}
	sectionSize := binary.LittleEndian.Uint32(syso[36:])
	rawPtr := binary.LittleEndian.Uint32(syso[40:])
	relocPtr := binary.LittleEndian.Uint32(syso[44:])
	nReloc := binary.LittleEndian.Uint16(syso[52:])
	// 7 RT_ICON + 1 RT_GROUP_ICON + 1 RT_VERSION = 9 resource/relokasi.
	if nReloc != 9 {
		t.Fatalf("relokasi = %d, mau 9", nReloc)
	}
	if int(rawPtr+sectionSize) != int(relocPtr) {
		t.Fatal("layout section/relokasi tidak nyambung")
	}
	section := syso[rawPtr : rawPtr+sectionSize]
	// Root direktori: 3 tipe (3, 14, 16).
	if got := binary.LittleEndian.Uint16(section[14:]); got != 3 {
		t.Fatalf("tipe resource root = %d, mau 3", got)
	}
	types := map[uint32]bool{}
	for i := 0; i < 3; i++ {
		types[binary.LittleEndian.Uint32(section[16+i*8:])] = true
	}
	for _, want := range []uint32{3, 14, 16} {
		if !types[want] {
			t.Fatalf("tipe resource %d hilang", want)
		}
	}
	// Semua blob ikon + string versi ada di section.
	for _, s := range iconSizes {
		if !bytes.Contains(section, pngs[s]) {
			t.Fatalf("PNG ikon %d tidak ada di .syso", s)
		}
	}
	for _, text := range []string{"WahidHost Pro", "FileVersion", version, "WahidHost-Pro-Setup.exe"} {
		if !bytes.Contains(section, utf16z(text)) {
			t.Fatalf("string versi %q tidak ada di .syso", text)
		}
	}
	// VS_FIXEDFILEINFO signature.
	if !bytes.Contains(section, []byte{0xBD, 0x04, 0xEF, 0xFE}) {
		t.Fatal("signature VS_FIXEDFILEINFO hilang")
	}
}

func TestVersionInfoStrings(t *testing.T) {
	data := buildVersionInfo("WahidHost Pro", "Deskripsi", "WahidHost-Pro.exe")
	// Dekode kasar UTF-16LE untuk memeriksa isi.
	u16 := make([]uint16, len(data)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	text := string(utf16.Decode(u16))
	for _, want := range []string{"VS_VERSION_INFO", "StringFileInfo", "040904b0",
		"ProductName", "WahidHost Pro", "FileVersion", "3.0.3", "VarFileInfo", "Translation"} {
		if !strings.Contains(text, want) {
			t.Fatalf("version info tidak memuat %q", want)
		}
	}
	if got := int(binary.LittleEndian.Uint16(data[0:])); got != len(data) {
		t.Fatalf("wLength = %d, panjang data %d", got, len(data))
	}
}
