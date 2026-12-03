// Package qrcode implements a pure-Go, zero-dependency ISO/IEC 18004 QR code
// encoder (Byte mode, ECC Level M, Versions 1-10) with compact UTF-8 half-block
// terminal rendering for key recovery cards.
package qrcode

import (
	"fmt"
	"strings"
)

// QR holds a generated QR code matrix (true = dark module).
type QR struct {
	Version int
	Size    int
	Modules [][]bool
}

type versionSpec struct {
	version       int
	totalCodeword int
	eccPerBlock   int
	group1Blocks  int
	group1DataCW  int
	group2Blocks  int
	group2DataCW  int
	alignments    []int
}

// Level M (15% error correction) tables for QR Versions 1-10 (ISO/IEC 18004 Table 9).
var levelMSpecs = []versionSpec{
	{1, 26, 10, 1, 16, 0, 0, nil},
	{2, 44, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 70, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 100, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 134, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 172, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 196, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 242, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 292, 22, 3, 36, 2, 37, []int{6, 26, 46}},
	{10, 346, 26, 4, 43, 1, 44, []int{6, 28, 50}},
}

func (s versionSpec) totalDataCodewords() int {
	return s.group1Blocks*s.group1DataCW + s.group2Blocks*s.group2DataCW
}

// Encode encodes arbitrary bytes into a QR code at Error Correction Level M.
func Encode(data []byte) (*QR, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("cannot encode empty QR payload")
	}

	var spec *versionSpec
	for i := range levelMSpecs {
		s := &levelMSpecs[i]
		// Byte mode overhead: 4-bit mode + 8-bit length (v1-9) or 16-bit length (v10)
		countBits := 8
		if s.version >= 10 {
			countBits = 16
		}
		neededBits := 4 + countBits + len(data)*8
		if neededBits <= s.totalDataCodewords()*8 {
			spec = s
			break
		}
	}
	if spec == nil {
		return nil, fmt.Errorf("payload too large for QR v1-10 (%d bytes)", len(data))
	}

	dataCW := encodeDataCodewords(data, *spec)
	allCW := interleaveBlocks(dataCW, *spec)

	size := spec.version*4 + 17
	modules := make([][]bool, size)
	isFunc := make([][]bool, size)
	for y := 0; y < size; y++ {
		modules[y] = make([]bool, size)
		isFunc[y] = make([]bool, size)
	}

	placeFunctionPatterns(modules, isFunc, *spec)
	placeDataBits(modules, isFunc, allCW)

	bestMask := 0
	bestPenalty := int(^uint(0) >> 1)
	var bestModules [][]bool

	for mask := 0; mask < 8; mask++ {
		cand := cloneMatrix(modules)
		applyMask(cand, isFunc, mask)
		placeFormatBits(cand, 0, mask) // Level M = format indicator 00 (0)
		if spec.version >= 7 {
			placeVersionBits(cand, spec.version)
		}
		p := evaluatePenalty(cand)
		if p < bestPenalty {
			bestPenalty = p
			bestMask = mask
			bestModules = cand
		}
	}
	_ = bestMask

	return &QR{
		Version: spec.version,
		Size:    size,
		Modules: bestModules,
	}, nil
}

// RenderTerminal returns a compact UTF-8 half-block QR string suitable for dark or light terminals.
// It renders a quiet zone of 2 modules with white background (inverted dark modules) so scanners
// reliably read it on dark terminals.
func (q *QR) RenderTerminal() string {
	const quiet = 2
	total := q.Size + quiet*2
	isDark := func(x, y int) bool {
		qx, qy := x-quiet, y-quiet
		if qx < 0 || qy < 0 || qx >= q.Size || qy >= q.Size {
			return false
		}
		return q.Modules[qy][qx]
	}

	// On dark terminals, invert visual blocks so light cells are rendered as solid foreground blocks
	// and dark QR modules are empty background spaces (standard high-contrast terminal QR convention).
	var b strings.Builder
	for y := 0; y < total; y += 2 {
		for x := 0; x < total; x++ {
			topLight := !isDark(x, y)
			botLight := true
			if y+1 < total {
				botLight = !isDark(x, y+1)
			}
			switch {
			case topLight && botLight:
				b.WriteRune('█')
			case topLight && !botLight:
				b.WriteRune('▀')
			case !topLight && botLight:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type bitBuffer struct {
	bits []byte
}

func (b *bitBuffer) appendBits(val uint32, length int) {
	for i := length - 1; i >= 0; i-- {
		b.bits = append(b.bits, byte((val>>uint(i))&1))
	}
}

func encodeDataCodewords(data []byte, spec versionSpec) []byte {
	var bb bitBuffer
	// Byte mode = 0100
	bb.appendBits(0b0100, 4)
	countBits := 8
	if spec.version >= 10 {
		countBits = 16
	}
	bb.appendBits(uint32(len(data)), countBits)
	for _, c := range data {
		bb.appendBits(uint32(c), 8)
	}

	capacityBits := spec.totalDataCodewords() * 8
	// Terminator (up to 4 zero bits)
	term := capacityBits - len(bb.bits)
	if term > 4 {
		term = 4
	}
	bb.appendBits(0, term)

	// Pad to byte boundary
	if rem := len(bb.bits) % 8; rem != 0 {
		bb.appendBits(0, 8-rem)
	}

	out := make([]byte, 0, spec.totalDataCodewords())
	for i := 0; i < len(bb.bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v = (v << 1) | bb.bits[i+j]
		}
		out = append(out, v)
	}

	padBytes := []byte{0xEC, 0x11}
	for i := 0; len(out) < spec.totalDataCodewords(); i++ {
		out = append(out, padBytes[i%2])
	}
	return out
}

func interleaveBlocks(dataCW []byte, spec versionSpec) []byte {
	totalBlocks := spec.group1Blocks + spec.group2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	eccBlocks := make([][]byte, 0, totalBlocks)

	gen := rsGeneratorPoly(spec.eccPerBlock)
	offset := 0
	for i := 0; i < spec.group1Blocks; i++ {
		blk := dataCW[offset : offset+spec.group1DataCW]
		offset += spec.group1DataCW
		dataBlocks = append(dataBlocks, blk)
		eccBlocks = append(eccBlocks, rsRemainder(blk, gen))
	}
	for i := 0; i < spec.group2Blocks; i++ {
		blk := dataCW[offset : offset+spec.group2DataCW]
		offset += spec.group2DataCW
		dataBlocks = append(dataBlocks, blk)
		eccBlocks = append(eccBlocks, rsRemainder(blk, gen))
	}

	maxDataLen := spec.group1DataCW
	if spec.group2DataCW > maxDataLen {
		maxDataLen = spec.group2DataCW
	}

	result := make([]byte, 0, spec.totalCodeword)
	for i := 0; i < maxDataLen; i++ {
		for _, blk := range dataBlocks {
			if i < len(blk) {
				result = append(result, blk[i])
			}
		}
	}
	for i := 0; i < spec.eccPerBlock; i++ {
		for _, blk := range eccBlocks {
			result = append(result, blk[i])
		}
	}
	return result
}

func gfMul(x, y byte) byte {
	var r byte
	for i := 7; i >= 0; i-- {
		var hi byte
		if r&0x80 != 0 {
			hi = 0x1D
		}
		r = (r << 1) ^ hi
		if (y>>uint(i))&1 != 0 {
			r ^= x
		}
	}
	return r
}

func rsGeneratorPoly(degree int) []byte {
	poly := make([]byte, degree)
	poly[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			poly[j] = gfMul(poly[j], root)
			if j+1 < degree {
				poly[j] ^= poly[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return poly
}

func rsRemainder(data, gen []byte) []byte {
	rem := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[len(rem)-1] = 0
		for i, g := range gen {
			rem[i] ^= gfMul(g, factor)
		}
	}
	return rem
}

func setFunc(modules, isFunc [][]bool, x, y int, dark bool) {
	if y >= 0 && y < len(modules) && x >= 0 && x < len(modules) {
		modules[y][x] = dark
		isFunc[y][x] = true
	}
}

func placeFunctionPatterns(modules, isFunc [][]bool, spec versionSpec) {
	size := len(modules)

	// Timing patterns
	for i := 0; i < size; i++ {
		setFunc(modules, isFunc, 6, i, i%2 == 0)
		setFunc(modules, isFunc, i, 6, i%2 == 0)
	}

	// Finder patterns + separators
	drawFinder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := cx+dx, cy+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				dist := maxAbs(dx, dy)
				dark := dist != 2 && dist != 4
				setFunc(modules, isFunc, x, y, dark)
			}
		}
	}
	drawFinder(3, 3)
	drawFinder(size-4, 3)
	drawFinder(3, size-4)

	// Alignment patterns
	for _, cy := range spec.alignments {
		for _, cx := range spec.alignments {
			if isFunc[cy][cx] {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := maxAbs(dx, dy)
					setFunc(modules, isFunc, cx+dx, cy+dy, dist != 1)
				}
			}
		}
	}

	// Reserve format info areas + dark module
	for i := 0; i <= 5; i++ {
		setFunc(modules, isFunc, 8, i, false)
		setFunc(modules, isFunc, i, 8, false)
	}
	setFunc(modules, isFunc, 8, 7, false)
	setFunc(modules, isFunc, 8, 8, false)
	setFunc(modules, isFunc, 7, 8, false)
	for i := 0; i < 8; i++ {
		setFunc(modules, isFunc, size-1-i, 8, false)
	}
	for i := 0; i < 7; i++ {
		setFunc(modules, isFunc, 8, size-1-i, false)
	}
	setFunc(modules, isFunc, 8, size-8, true) // Dark module

	// Reserve version info areas (v >= 7)
	if spec.version >= 7 {
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				setFunc(modules, isFunc, size-11+j, i, false)
				setFunc(modules, isFunc, i, size-11+j, false)
			}
		}
	}
}

func placeDataBits(modules, isFunc [][]bool, data []byte) {
	size := len(modules)
	bitIdx := 0
	totalBits := len(data) * 8

	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		upward := ((right + 1) & 2) == 0
		for vert := 0; vert < size; vert++ {
			y := vert
			if upward {
				y = size - 1 - vert
			}
			for j := 0; j < 2; j++ {
				x := right - j
				if !isFunc[y][x] {
					dark := false
					if bitIdx < totalBits {
						dark = ((data[bitIdx>>3] >> uint(7-(bitIdx&7))) & 1) != 0
						bitIdx++
					}
					modules[y][x] = dark
				}
			}
		}
	}
}

func applyMask(modules, isFunc [][]bool, mask int) {
	size := len(modules)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if isFunc[y][x] {
				continue
			}
			var invert bool
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (y/2+x/3)%2 == 0
			case 5:
				invert = (x*y)%2+(x*y)%3 == 0
			case 6:
				invert = ((x*y)%2+(x*y)%3)%2 == 0
			case 7:
				invert = ((x+y)%2+(x*y)%3)%2 == 0
			}
			if invert {
				modules[y][x] = !modules[y][x]
			}
		}
	}
}

func placeFormatBits(modules [][]bool, eccFormatBits, mask int) {
	size := len(modules)
	data := (eccFormatBits << 3) | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412

	bit := func(i int) bool { return ((bits >> uint(i)) & 1) != 0 }

	// Top-left vertical + horizontal
	for i := 0; i <= 5; i++ {
		modules[i][8] = bit(i)
	}
	modules[7][8] = bit(6)
	modules[8][8] = bit(7)
	modules[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		modules[8][14-i] = bit(i)
	}

	// Second copy: top-right & bottom-left
	for i := 0; i < 8; i++ {
		modules[8][size-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		modules[size-15+i][8] = bit(i)
	}
}

func placeVersionBits(modules [][]bool, version int) {
	size := len(modules)
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := (version << 12) | rem
	for i := 0; i < 18; i++ {
		dark := ((bits >> uint(i)) & 1) != 0
		a := size - 11 + i%3
		b := i / 3
		modules[b][a] = dark
		modules[a][b] = dark
	}
}

func evaluatePenalty(modules [][]bool) int {
	size := len(modules)
	penalty := 0

	// Rule 1: adjacent runs of same color
	for y := 0; y < size; y++ {
		runColor := modules[y][0]
		runLen := 1
		for x := 1; x < size; x++ {
			if modules[y][x] == runColor {
				runLen++
				if runLen == 5 {
					penalty += 3
				} else if runLen > 5 {
					penalty++
				}
			} else {
				runColor = modules[y][x]
				runLen = 1
			}
		}
	}
	for x := 0; x < size; x++ {
		runColor := modules[0][x]
		runLen := 1
		for y := 1; y < size; y++ {
			if modules[y][x] == runColor {
				runLen++
				if runLen == 5 {
					penalty += 3
				} else if runLen > 5 {
					penalty++
				}
			} else {
				runColor = modules[y][x]
				runLen = 1
			}
		}
	}

	// Rule 2: 2x2 blocks of same color
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			c := modules[y][x]
			if c == modules[y][x+1] && c == modules[y+1][x] && c == modules[y+1][x+1] {
				penalty += 3
			}
		}
	}

	// Rule 4: dark module balance
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if modules[y][x] {
				dark++
			}
		}
	}
	total := size * size
	k := (abs(dark*20-total*10) + total - 1) / total
	if k > 0 {
		penalty += (k - 1) * 10
	}
	return penalty
}

func cloneMatrix(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = make([]bool, len(src[i]))
		copy(dst[i], src[i])
	}
	return dst
}

func maxAbs(a, b int) int {
	a, b = abs(a), abs(b)
	if a > b {
		return a
	}
	return b
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
