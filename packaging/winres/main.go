// Command winres writes the Windows resources of FastShare.exe (icon,
// application manifest and version information) as COFF objects (.syso)
// that the Go linker links into the Windows build automatically.
//
//	go run ./packaging/winres -version 1.0.0 -out desktop
//
// It produces rsrc_windows_amd64.syso and rsrc_windows_arm64.syso. It is a
// small, dependency-free replacement for tools such as rsrc or go-winres.
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	rtManifest  = 24
	langEnUS    = 0x0409
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
      <supportedOS Id="{1f676c76-80e1-4239-95bb-83d0f6d0da78}"/>
      <supportedOS Id="{4a2f28e3-53b9-4441-ba9c-d69d4a4a6e38}"/>
      <supportedOS Id="{35138b9a-5d96-4fbd-8e2d-a2440225f93a}"/>
    </application>
  </compatibility>
</assembly>
`

func main() {
	var (
		iconDir = flag.String("icons", "packaging/icon", "folder with icon-<size>.png files")
		version = flag.String("version", "1.0.0", "program version (x.y.z, extra text is ignored)")
		outDir  = flag.String("out", "desktop", "output folder for the .syso files")
	)
	flag.Parse()
	if err := run(*iconDir, *version, *outDir); err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

type resource struct {
	typ, id uint16
	data    []byte
}

func run(iconDir, version, outDir string) error {
	var res []resource
	var group bytes.Buffer
	sizes := []int{16, 24, 32, 48, 64, 256}
	le := binary.LittleEndian
	_ = binary.Write(&group, le, [3]uint16{0, 1, uint16(len(sizes))})
	for i, size := range sizes {
		img, raw, err := loadPNG(filepath.Join(iconDir, fmt.Sprintf("icon-%d.png", size)), size)
		if err != nil {
			return err
		}
		data := raw // Vista+ reads PNG icons; the 256 px image stays PNG.
		if size < 256 {
			data = dib(img)
		}
		id := uint16(i + 1)
		res = append(res, resource{rtIcon, id, data})
		dim := byte(size)
		if size >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, le, uint16(1))  // planes
		_ = binary.Write(&group, le, uint16(32)) // bits per pixel
		_ = binary.Write(&group, le, uint32(len(data)))
		_ = binary.Write(&group, le, id)
	}
	res = append(res,
		resource{rtGroupIcon, 1, group.Bytes()},
		resource{rtVersion, 1, versionInfo(version)},
		resource{rtManifest, 1, []byte(manifest)},
	)
	section, relocs := buildSection(res)
	for _, arch := range []struct {
		name    string
		machine uint16
		reloc   uint16
	}{
		{"amd64", 0x8664, 0x0003}, // IMAGE_REL_AMD64_ADDR32NB
		{"arm64", 0xAA64, 0x0002}, // IMAGE_REL_ARM64_ADDR32NB
		{"386", 0x014C, 0x0007},   // IMAGE_REL_I386_DIR32NB
	} {
		obj := coff(arch.machine, arch.reloc, section, relocs)
		name := filepath.Join(outDir, "rsrc_windows_"+arch.name+".syso")
		if err := os.WriteFile(name, obj, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func loadPNG(path string, size int) (*image.NRGBA, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if b := src.Bounds(); b.Dx() != size || b.Dy() != size {
		return nil, nil, fmt.Errorf("%s: expected %dx%d, got %dx%d", path, size, size, b.Dx(), b.Dy())
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), src, src.Bounds().Min, draw.Src)
	return img, raw, nil
}

// dib encodes an image as the BITMAPINFOHEADER + XOR (BGRA) + AND mask form
// that icon resources use.
func dib(img *image.NRGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	maskStride := ((w + 31) / 32) * 4
	var b bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&b, le, struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}{40, int32(w), int32(h * 2), 1, 32, 0, uint32(w*h*4 + maskStride*h), 0, 0, 0, 0})
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	for y := h - 1; y >= 0; y-- {
		row := make([]byte, maskStride)
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A == 0 {
				row[x/8] |= 0x80 >> (x % 8)
			}
		}
		b.Write(row)
	}
	return b.Bytes()
}

// --- version information ---------------------------------------------------

type vnode struct {
	key      string
	text     bool   // wType 1 (text) or 0 (binary)
	value    []byte // raw value bytes
	valueLen uint16 // wValueLength (characters for text, bytes for binary)
	children []*vnode
}

func utf16z(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, 2*len(u)+2)
	for _, c := range u {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return append(b, 0, 0)
}

func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func (n *vnode) bytes() []byte {
	b := make([]byte, 6)
	b = append(b, utf16z(n.key)...)
	b = pad4(b)
	b = append(b, n.value...)
	for _, c := range n.children {
		b = pad4(b)
		b = append(b, c.bytes()...)
	}
	le := binary.LittleEndian
	le.PutUint16(b[0:], uint16(len(b)))
	le.PutUint16(b[2:], n.valueLen)
	if n.text {
		le.PutUint16(b[4:], 1)
	}
	return b
}

func str(key, value string) *vnode {
	v := utf16z(value)
	return &vnode{key: key, text: true, value: v, valueLen: uint16(len(v) / 2)}
}

func versionInfo(version string) []byte {
	var nums [4]uint16
	core := strings.SplitN(strings.TrimPrefix(version, "v"), "-", 2)[0]
	for i, p := range strings.SplitN(core, ".", 4) {
		if n, err := strconv.Atoi(p); err == nil && n >= 0 && n < 65536 {
			nums[i] = uint16(n)
		}
	}
	ms := uint32(nums[0])<<16 | uint32(nums[1])
	ls := uint32(nums[2])<<16 | uint32(nums[3])
	var fixed bytes.Buffer
	_ = binary.Write(&fixed, binary.LittleEndian, [13]uint32{
		0xFEEF04BD, 0x00010000, // signature, structure version
		ms, ls, ms, ls, // file and product version
		0x3F, 0, // flags mask, flags
		0x00040004, 1, 0, // VOS_NT_WINDOWS32, VFT_APP, subtype
		0, 0, // date
	})
	root := &vnode{
		key:      "VS_VERSION_INFO",
		value:    fixed.Bytes(),
		valueLen: uint16(fixed.Len()),
		children: []*vnode{
			{key: "StringFileInfo", text: true, children: []*vnode{
				{key: "040904B0", text: true, children: []*vnode{
					str("CompanyName", "FastShare"),
					str("FileDescription", "FastShare - hızlı dosya ve metin aktarımı"),
					str("FileVersion", version),
					str("InternalName", "FastShare"),
					str("LegalCopyright", "FastShare"),
					str("OriginalFilename", "FastShare.exe"),
					str("ProductName", "FastShare"),
					str("ProductVersion", version),
				}},
			}},
			{key: "VarFileInfo", text: true, children: []*vnode{
				{key: "Translation", value: []byte{0x09, 0x04, 0xB0, 0x04}, valueLen: 4},
			}},
		},
	}
	return root.bytes()
}

// --- resource section and COFF object ---------------------------------------

// buildSection lays out the resource directory tree (type → id → language)
// followed by the data entries and the data itself. It returns the section
// bytes and the offsets of the data entry fields that need relocations.
func buildSection(res []resource) ([]byte, []uint32) {
	// Group by type, keeping ascending order of type and id.
	var types []uint16
	byType := map[uint16][]resource{}
	for _, r := range res {
		if _, ok := byType[r.typ]; !ok {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], r)
	}
	sortU16(types)

	const dirSize, entrySize, dataEntrySize = 16, 8, 16
	// Sizes: root dir, one dir per type, one dir per resource (language level).
	off := dirSize + entrySize*len(types)
	typeDirOff := map[uint16]int{}
	for _, t := range types {
		typeDirOff[t] = off
		off += dirSize + entrySize*len(byType[t])
	}
	langDirOff := make([]int, len(res))
	order := []resource{}
	for _, t := range types {
		for _, r := range byType[t] {
			langDirOff[len(order)] = off
			order = append(order, r)
			off += dirSize + entrySize
		}
	}
	dataEntryOff := off
	off += dataEntrySize * len(order)
	dataOff := make([]int, len(order))
	for i, r := range order {
		off = (off + 7) &^ 7
		dataOff[i] = off
		off += len(r.data)
	}
	size := (off + 7) &^ 7

	b := make([]byte, size)
	le := binary.LittleEndian
	dir := func(at, ids int) {
		le.PutUint16(b[at+14:], uint16(ids))
	}
	entry := func(at int, id uint32, target int, subdir bool) {
		le.PutUint32(b[at:], id)
		v := uint32(target)
		if subdir {
			v |= 0x80000000
		}
		le.PutUint32(b[at+4:], v)
	}
	dir(0, len(types))
	idx := 0
	for i, t := range types {
		entry(dirSize+entrySize*i, uint32(t), typeDirOff[t], true)
		td := typeDirOff[t]
		dir(td, len(byType[t]))
		for j, r := range byType[t] {
			entry(td+dirSize+entrySize*j, uint32(r.id), langDirOff[idx], true)
			ld := langDirOff[idx]
			dir(ld, 1)
			entry(ld+dirSize, langEnUS, dataEntryOff+dataEntrySize*idx, false)
			idx++
		}
	}
	var relocs []uint32
	for i, r := range order {
		de := dataEntryOff + dataEntrySize*i
		le.PutUint32(b[de:], uint32(dataOff[i])) // RVA addend, relocated by the linker
		le.PutUint32(b[de+4:], uint32(len(r.data)))
		relocs = append(relocs, uint32(de))
		copy(b[dataOff[i]:], r.data)
	}
	return b, relocs
}

func sortU16(s []uint16) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func coff(machine, relocType uint16, section []byte, relocs []uint32) []byte {
	const headerSize, sectionHeaderSize, relocSize = 20, 40, 10
	rawPtr := headerSize + sectionHeaderSize
	relocPtr := rawPtr + len(section)
	symPtr := relocPtr + relocSize*len(relocs)

	var b bytes.Buffer
	le := binary.LittleEndian
	w := func(v any) { _ = binary.Write(&b, le, v) }
	// File header.
	w(machine)
	w(uint16(1)) // sections
	w(uint32(0)) // timestamp
	w(uint32(symPtr))
	w(uint32(1)) // symbols
	w(uint16(0)) // optional header size
	w(uint16(0)) // characteristics
	// Section header.
	b.WriteString(".rsrc\x00\x00\x00")
	w(uint32(0)) // virtual size
	w(uint32(0)) // virtual address
	w(uint32(len(section)))
	w(uint32(rawPtr))
	w(uint32(relocPtr))
	w(uint32(0)) // line numbers
	w(uint16(len(relocs)))
	w(uint16(0))
	w(uint32(0x40000040)) // initialized data, readable
	b.Write(section)
	for _, r := range relocs {
		w(r)         // offset in section
		w(uint32(0)) // symbol index (.rsrc)
		w(relocType)
	}
	// Symbol table: the section symbol.
	b.WriteString(".rsrc\x00\x00\x00")
	w(uint32(0))   // value
	w(uint16(1))   // section number
	w(uint16(0))   // type
	b.WriteByte(3) // IMAGE_SYM_CLASS_STATIC
	b.WriteByte(0) // aux symbols
	// String table (empty).
	w(uint32(4))
	return b.Bytes()
}
