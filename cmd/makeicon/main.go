// makeicon menggambar ikon WahidHost Pro secara prosedural (tanpa file
// gambar dari luar) lalu menghasilkan:
//   - assets/icon.png      (512x512, pratinjau)
//   - assets/icon-128.png  (untuk logo/favicon UI web)
//   - assets/icon.ico      (multi-ukuran 16..256, entri PNG)
//   - rsrc_windows_amd64.syso di root, cmd/installer, cmd/uninstaller
//     (resource ikon RT_ICON/RT_GROUP_ICON + metadata versi RT_VERSION
//     yang disematkan Go linker ke exe Windows)
//
// Jalankan dari root repo:  go run ./cmd/makeicon
// Hanya stdlib, jadi bisa jalan offline.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
)

const version = "3.0.3"

var iconSizes = []int{16, 24, 32, 48, 64, 128, 256}

// ---------- gambar ikon ----------

type rgba struct{ r, g, b, a float64 }

func hex(c uint32, a float64) rgba {
	return rgba{float64(c>>16&0xff) / 255, float64(c>>8&0xff) / 255, float64(c&0xff) / 255, a}
}

func mix(x, y rgba, t float64) rgba {
	return rgba{x.r + (y.r-x.r)*t, x.g + (y.g-x.g)*t, x.b + (y.b-x.b)*t, x.a + (y.a-x.a)*t}
}

// over menempelkan src di atas dst (alpha compositing).
func over(dst, src rgba) rgba {
	a := src.a + dst.a*(1-src.a)
	if a == 0 {
		return rgba{}
	}
	return rgba{
		(src.r*src.a + dst.r*dst.a*(1-src.a)) / a,
		(src.g*src.a + dst.g*dst.a*(1-src.a)) / a,
		(src.b*src.a + dst.b*dst.a*(1-src.a)) / a,
		a,
	}
}

func distSeg(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := 0.0
	if l2 := dx*dx + dy*dy; l2 > 0 {
		t = math.Max(0, math.Min(1, ((px-ax)*dx+(py-ay)*dy)/l2))
	}
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

// coverage: 1 di dalam, 0 di luar, halus di tepi selebar aa.
func coverage(d, half, aa float64) float64 {
	return math.Max(0, math.Min(1, (half-d)/aa+0.5))
}

// render menggambar ikon pada kanvas n x n (koordinat ternormalisasi 0..1).
// Ukuran kecil digambar lebih sederhana & tebal agar tetap terbaca di 16px.
func render(n int, small bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	aa := 1.5 / float64(n)
	navy := hex(0x081a33, 1)
	blue := hex(0x0b3a6b, 1)
	teal := hex(0x0e7c86, 1)
	gold := hex(0xf5b942, 1)
	white := hex(0xffffff, 1)

	wStroke := 0.082
	globeStroke := 0.030
	if small {
		wStroke = 0.105
		globeStroke = 0.042
	}
	wPts := [][2]float64{{0.285, 0.325}, {0.375, 0.68}, {0.5, 0.43}, {0.625, 0.68}, {0.715, 0.325}}

	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			u := (float64(x) + 0.5) / float64(n)
			v := (float64(y) + 0.5) / float64(n)

			// Latar: persegi membulat, gradasi diagonal navy -> biru -> teal.
			inset, radius := 0.015, 0.21
			cx := math.Max(inset+radius, math.Min(1-inset-radius, u))
			cy := math.Max(inset+radius, math.Min(1-inset-radius, v))
			dRound := math.Hypot(u-cx, v-cy) - radius
			alpha := coverage(dRound, 0, aa)
			if alpha <= 0 {
				continue
			}
			t := (u + v) / 2
			bg := mix(navy, blue, math.Min(1, t*1.6))
			if t > 0.55 {
				bg = mix(bg, teal, (t-0.55)/0.45*0.85)
			}
			// Sorot lembut kiri-atas.
			hl := math.Max(0, 1-math.Hypot(u-0.28, v-0.2)/0.75)
			bg = mix(bg, hex(0x38bdf8, 1), hl*hl*0.22)
			col := bg

			// Globe emas: lingkaran + meridian + paralel.
			dc := math.Hypot(u-0.5, v-0.5)
			col = over(col, rgba{gold.r, gold.g, gold.b, 0.95 * coverage(math.Abs(dc-0.335), globeStroke/2, aa)})
			if !small {
				mer := math.Abs(math.Pow((u-0.5)/0.155, 2) + math.Pow((v-0.5)/0.335, 2) - 1)
				col = over(col, rgba{gold.r, gold.g, gold.b, 0.5 * coverage(mer*0.16, 0.011, aa)})
				par := math.Abs(math.Pow((u-0.5)/0.335, 2) + math.Pow((v-0.5)/0.13, 2) - 1)
				col = over(col, rgba{gold.r, gold.g, gold.b, 0.5 * coverage(par*0.13, 0.011, aa)})
			}

			// Huruf W putih tebal dengan bayangan halus.
			dW := 1e9
			dShadow := 1e9
			for i := 0; i+1 < len(wPts); i++ {
				dW = math.Min(dW, distSeg(u, v, wPts[i][0], wPts[i][1], wPts[i+1][0], wPts[i+1][1]))
				dShadow = math.Min(dShadow, distSeg(u, v-0.018, wPts[i][0], wPts[i][1], wPts[i+1][0], wPts[i+1][1]))
			}
			col = over(col, rgba{0, 0, 0, 0.35 * coverage(dShadow, wStroke/2, aa)})
			col = over(col, rgba{white.r, white.g, white.b, coverage(dW, wStroke/2, aa)})

			// Titik node emas di ujung kanan-atas W (domain/titik server).
			dNode := math.Hypot(u-0.715, v-0.325)
			col = over(col, rgba{gold.r, gold.g, gold.b, coverage(dNode, 0.052, aa)})
			col = over(col, rgba{white.r, white.g, white.b, coverage(dNode, 0.024, aa)})

			// Bingkai dalam tipis.
			col = over(col, rgba{1, 1, 1, 0.16 * coverage(math.Abs(dRound+0.012), 0.006, aa)})

			img.SetNRGBA(x, y, color.NRGBA{
				uint8(math.Round(col.r * 255)), uint8(math.Round(col.g * 255)),
				uint8(math.Round(col.b * 255)), uint8(math.Round(alpha * 255)),
			})
		}
	}
	return img
}

// downscale: rata-rata kotak sederhana (premultiplied agar tepi bersih).
func downscale(src *image.NRGBA, size int) *image.NRGBA {
	b := src.Bounds()
	f := b.Dx() / size
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, bl, a float64
			for dy := 0; dy < f; dy++ {
				for dx := 0; dx < f; dx++ {
					c := src.NRGBAAt(x*f+dx, y*f+dy)
					af := float64(c.A) / 255
					r += float64(c.R) * af
					g += float64(c.G) * af
					bl += float64(c.B) * af
					a += float64(c.A)
				}
			}
			n := float64(f * f)
			avgA := a / n
			var rr, gg, bb float64
			if avgA > 0 {
				rr = r / n / (avgA / 255)
				gg = g / n / (avgA / 255)
				bb = bl / n / (avgA / 255)
			}
			out.SetNRGBA(x, y, color.NRGBA{
				uint8(math.Min(255, math.Round(rr))), uint8(math.Min(255, math.Round(gg))),
				uint8(math.Min(255, math.Round(bb))), uint8(math.Round(avgA)),
			})
		}
	}
	return out
}

func iconPNG(size int) []byte {
	ss := 4
	if size >= 256 {
		ss = 4 // 1024 untuk 256, 2048 untuk 512
	}
	big := render(size*ss, size <= 32)
	img := downscale(big, size)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// ---------- .ico ----------

func buildICO(pngs map[int][]byte) []byte {
	sizes := append([]int{}, iconSizes...)
	sort.Ints(sizes)
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for _, s := range sizes {
		b := byte(s)
		if s == 256 {
			b = 0
		}
		buf.Write([]byte{b, b, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&buf, binary.LittleEndian, []uint32{uint32(len(pngs[s])), uint32(offset)})
		offset += len(pngs[s])
	}
	for _, s := range sizes {
		buf.Write(pngs[s])
	}
	return buf.Bytes()
}

// groupIconData: isi resource RT_GROUP_ICON (GRPICONDIR).
func groupIconData(pngs map[int][]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, []uint16{0, 1, uint16(len(iconSizes))})
	for i, s := range iconSizes {
		b := byte(s)
		if s == 256 {
			b = 0
		}
		buf.Write([]byte{b, b, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pngs[s])))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(i+1)) // nID
	}
	return buf.Bytes()
}

// ---------- metadata versi (RT_VERSION) ----------

func utf16z(s string) []byte {
	var buf bytes.Buffer
	for _, r := range s {
		_ = binary.Write(&buf, binary.LittleEndian, uint16(r))
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	return buf.Bytes()
}

func pad4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

// versionNode membangun satu node VS_VERSIONINFO/String/Var.
// value boleh nil; children sudah berupa byte node utuh.
func versionNode(key string, value []byte, valueLenChars int, typ uint16, children [][]byte) []byte {
	var body bytes.Buffer
	_ = binary.Write(&body, binary.LittleEndian, []uint16{0, uint16(valueLenChars), typ}) // length diisi belakangan
	body.Write(utf16z(key))
	pad4(&body)
	if value != nil {
		body.Write(value)
	}
	for _, c := range children {
		pad4(&body)
		body.Write(c)
	}
	out := body.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	return out
}

func versionString(key, val string) []byte {
	return versionNode(key, utf16z(val), len([]rune(val))+1, 1, nil)
}

func buildVersionInfo(product, description, originalFilename string) []byte {
	var ms, ls uint32 = 3<<16 | 0, 3<<16 | 0 // 3.0.3.0
	fixed := make([]byte, 52)
	vals := []uint32{
		0xFEEF04BD, 0x00010000, ms, ls, ms, ls,
		0x3F, 0, 0x00040004, 1, 0, 0, 0,
	}
	for i, v := range vals {
		binary.LittleEndian.PutUint32(fixed[i*4:], v)
	}
	strings := [][]byte{
		versionString("CompanyName", "Wahid"),
		versionString("FileDescription", description),
		versionString("FileVersion", version),
		versionString("InternalName", product),
		versionString("LegalCopyright", "Wahid"),
		versionString("OriginalFilename", originalFilename),
		versionString("ProductName", product),
		versionString("ProductVersion", version),
	}
	table := versionNode("040904b0", nil, 0, 1, strings)
	stringFileInfo := versionNode("StringFileInfo", nil, 0, 1, [][]byte{table})
	translation := []byte{0x09, 0x04, 0xb0, 0x04}
	varNode := versionNode("Translation", translation, 4, 0, nil)
	varFileInfo := versionNode("VarFileInfo", nil, 0, 1, [][]byte{varNode})
	return versionNode("VS_VERSION_INFO", fixed, 52, 0, [][]byte{stringFileInfo, varFileInfo})
}

// ---------- .syso (COFF amd64 berisi section .rsrc) ----------

type resource struct {
	typ  uint32
	id   uint32
	data []byte
}

// buildSyso menyusun object COFF satu section .rsrc:
// direktori resource (tipe -> id -> bahasa 0x0409), data entry,
// blob data, relokasi ADDR32NB untuk tiap OffsetToData.
func buildSyso(resources []resource) []byte {
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].typ != resources[j].typ {
			return resources[i].typ < resources[j].typ
		}
		return resources[i].id < resources[j].id
	})
	// Kelompokkan per tipe.
	type group struct {
		typ   uint32
		items []resource
	}
	var groups []group
	for _, r := range resources {
		if len(groups) == 0 || groups[len(groups)-1].typ != r.typ {
			groups = append(groups, group{typ: r.typ})
		}
		groups[len(groups)-1].items = append(groups[len(groups)-1].items, r)
	}

	// Hitung layout direktori (BFS): root, per tipe, per id.
	dirSize := func(entries int) int { return 16 + 8*entries }
	rootOff := 0
	typeDirOff := make([]int, len(groups))
	off := dirSize(len(groups))
	for i, g := range groups {
		typeDirOff[i] = off
		off += dirSize(len(g.items))
	}
	langDirOff := map[int]int{} // index resource -> offset dir bahasa
	for i := range resources {
		langDirOff[i] = off
		off += dirSize(1)
	}
	dataEntryOff := off
	off += 16 * len(resources)
	blobOff := make([]int, len(resources))
	for i, r := range resources {
		if off%8 != 0 {
			off += 8 - off%8
		}
		blobOff[i] = off
		off += len(r.data)
	}
	section := make([]byte, off)

	writeDir := func(at int, entries [][2]uint32) {
		binary.LittleEndian.PutUint16(section[at+12:], 0) // named entries
		binary.LittleEndian.PutUint16(section[at+14:], uint16(len(entries)))
		for i, e := range entries {
			binary.LittleEndian.PutUint32(section[at+16+i*8:], e[0])
			binary.LittleEndian.PutUint32(section[at+20+i*8:], e[1])
		}
	}
	const subdir = 1 << 31
	var rootEntries [][2]uint32
	for i, g := range groups {
		rootEntries = append(rootEntries, [2]uint32{g.typ, subdir | uint32(typeDirOff[i])})
	}
	writeDir(rootOff, rootEntries)

	resIndex := 0
	for gi, g := range groups {
		var entries [][2]uint32
		for range g.items {
			entries = append(entries, [2]uint32{resources[resIndex].id, subdir | uint32(langDirOff[resIndex])})
			resIndex++
		}
		writeDir(typeDirOff[gi], entries)
	}
	for i := range resources {
		writeDir(langDirOff[i], [][2]uint32{{0x0409, uint32(dataEntryOff + 16*i)}})
		de := dataEntryOff + 16*i
		binary.LittleEndian.PutUint32(section[de:], uint32(blobOff[i])) // + relokasi
		binary.LittleEndian.PutUint32(section[de+4:], uint32(len(resources[i].data)))
		copy(section[blobOff[i]:], resources[i].data)
	}

	// COFF header + section header + section + relokasi + simbol + string table.
	const headerSize = 20 + 40
	relocOff := headerSize + len(section)
	symbolOff := relocOff + 10*len(resources)
	var buf bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0x8664)) // Machine AMD64
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))      // NumberOfSections
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(&buf, binary.LittleEndian, uint32(symbolOff))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1)) // NumberOfSymbols
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // SizeOfOptionalHeader
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0x0104))
	// IMAGE_SECTION_HEADER
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	buf.Write(name[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // VirtualSize
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // VirtualAddress
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(section)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(headerSize)) // PointerToRawData
	_ = binary.Write(&buf, binary.LittleEndian, uint32(relocOff))   // PointerToRelocations
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))          // PointerToLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(resources)))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))          // NumberOfLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0x40000040)) // INITIALIZED_DATA | MEM_READ
	buf.Write(section)
	// Relokasi: tiap OffsetToData menunjuk blob relatif awal section.
	for i := range resources {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(dataEntryOff+16*i))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // SymbolTableIndex
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0x03)) // IMAGE_REL_AMD64_ADDR32NB
	}
	// Simbol ".rsrc"
	buf.Write(name[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // SectionNumber
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // Type
	buf.WriteByte(3)                                       // StorageClass STATIC
	buf.WriteByte(0)                                       // AuxiliaryCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4)) // string table kosong
	return buf.Bytes()
}

func sysoFor(pngs map[int][]byte, product, description, originalFilename string) []byte {
	var resources []resource
	for i, s := range iconSizes {
		resources = append(resources, resource{typ: 3, id: uint32(i + 1), data: pngs[s]}) // RT_ICON
	}
	resources = append(resources,
		resource{typ: 14, id: 1, data: groupIconData(pngs)},                                      // RT_GROUP_ICON
		resource{typ: 16, id: 1, data: buildVersionInfo(product, description, originalFilename)}, // RT_VERSION
	)
	return buildSyso(resources)
}

func write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("OK %s (%d byte)\n", path, len(data))
	return nil
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	pngs := map[int][]byte{}
	for _, s := range iconSizes {
		pngs[s] = iconPNG(s)
	}
	targets := []struct {
		path string
		data []byte
	}{
		{filepath.Join(root, "assets", "icon.png"), iconPNG(512)},
		{filepath.Join(root, "assets", "icon-128.png"), pngs[128]},
		{filepath.Join(root, "assets", "icon.ico"), buildICO(pngs)},
		{filepath.Join(root, "cmd", "installer", "icon.png"), pngs[128]},
		{filepath.Join(root, "rsrc_windows_amd64.syso"),
			sysoFor(pngs, "WahidHost Pro", "WahidHost Pro — Hosting Multi-Proyek dari PC Windows", "WahidHost-Pro.exe")},
		{filepath.Join(root, "cmd", "installer", "rsrc_windows_amd64.syso"),
			sysoFor(pngs, "WahidHost Pro", "WahidHost Pro Setup — Installer", "WahidHost-Pro-Setup.exe")},
		{filepath.Join(root, "cmd", "uninstaller", "rsrc_windows_amd64.syso"),
			sysoFor(pngs, "WahidHost Pro", "WahidHost Pro — Uninstaller", "Uninstall.exe")},
	}
	for _, t := range targets {
		if err := write(t.path, t.data); err != nil {
			fmt.Fprintln(os.Stderr, "gagal:", err)
			os.Exit(1)
		}
	}
}
