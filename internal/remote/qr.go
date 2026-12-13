package remote

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// Pure-Go ISO/IEC 18004 QR Code encoder (Byte mode, Error Correction Level M,
// Versions 1..10 supporting up to 213 UTF-8 bytes) with zero external dependencies.

type qrVersionSpec struct {
	version       int
	size          int
	totalCodeword int
	ecPerBlock    int
	g1Blocks      int
	g1Data        int
	g2Blocks      int
	g2Data        int
	alignments    []int
}

// ISO/IEC 18004 Table 9 (Error Correction Level M) & Annex E alignment centers.
var qrVersionsM = []qrVersionSpec{
	{1, 21, 26, 10, 1, 16, 0, 0, nil},
	{2, 25, 44, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 29, 70, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 33, 100, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 37, 134, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 41, 172, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 45, 196, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 49, 242, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 53, 292, 22, 3, 36, 2, 37, []int{6, 26, 46}},
	{10, 57, 346, 26, 4, 43, 1, 44, []int{6, 28, 50}},
}

// EncodeQRMatrix encodes data in Byte mode (EC Level M) and returns the N×N
// module matrix where true represents a dark module.
func EncodeQRMatrix(data string) ([][]bool, error) {
	payload := []byte(data)
	spec, ok := pickQRVersion(len(payload))
	if !ok {
		return nil, errors.New("qr payload exceeds supported length (max 213 bytes)")
	}

	dataCap := spec.g1Blocks*spec.g1Data + spec.g2Blocks*spec.g2Data
	codewords := buildByteDataCodewords(payload, spec.version, dataCap)
	interleaved := interleaveAndAddEC(codewords, spec)

	size := spec.size
	modules := make([][]bool, size)
	isFunc := make([][]bool, size)
	for y := range size {
		modules[y] = make([]bool, size)
		isFunc[y] = make([]bool, size)
	}

	drawFunctionPatterns(modules, isFunc, spec)
	drawCodewords(modules, isFunc, interleaved)

	bestMask := 0
	bestPenalty := int(^uint(0) >> 1)
	var bestModules [][]bool
	for mask := range 8 {
		cand := cloneBoolMatrix(modules)
		applyMask(cand, isFunc, mask)
		drawFormatBits(cand, mask)
		if spec.version >= 7 {
			drawVersionBits(cand, spec.version)
		}
		if p := qrPenaltyScore(cand); p < bestPenalty {
			bestPenalty = p
			bestMask = mask
			bestModules = cand
		}
	}
	_ = bestMask
	return bestModules, nil
}

// EncodeQRSVG renders data as a crisp, self-contained vector SVG QR code with
// a 4-module white quiet zone suitable for immediate scanning by mobile cameras.
func EncodeQRSVG(data string) (string, error) {
	m, err := EncodeQRMatrix(data)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := len(m)
	total := n + quiet*2

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges">`, total, total, total*6, total*6)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#FFFFFF"/>`, total, total)
	b.WriteString(`<path fill="#000000" d="`)
	for y := range n {
		for x := range n {
			if m[y][x] {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// EncodeQRPNG renders data as an opaque black-on-white PNG QR code.
func EncodeQRPNG(data string, modulePx, quietModules int) ([]byte, error) {
	m, err := EncodeQRMatrix(data)
	if err != nil {
		return nil, err
	}
	if modulePx <= 0 {
		modulePx = 8
	}
	if quietModules < 0 {
		quietModules = 4
	}
	n := len(m)
	dim := (n + quietModules*2) * modulePx
	img := image.NewRGBA(image.Rect(0, 0, dim, dim))
	white := color.RGBA{255, 255, 255, 255}
	black := color.RGBA{0, 0, 0, 255}
	for y := range dim {
		for x := range dim {
			img.SetRGBA(x, y, white)
		}
	}
	for my := range n {
		for mx := range n {
			if !m[my][mx] {
				continue
			}
			x0 := (mx + quietModules) * modulePx
			y0 := (my + quietModules) * modulePx
			for dy := range modulePx {
				for dx := range modulePx {
					img.SetRGBA(x0+dx, y0+dy, black)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pickQRVersion(byteLen int) (qrVersionSpec, bool) {
	for _, spec := range qrVersionsM {
		dataCapBits := (spec.g1Blocks*spec.g1Data + spec.g2Blocks*spec.g2Data) * 8
		countBits := 8
		if spec.version >= 10 {
			countBits = 16
		}
		needed := 4 + countBits + byteLen*8
		if needed <= dataCapBits {
			return spec, true
		}
	}
	return qrVersionSpec{}, false
}

type bitBuffer struct {
	bits []bool
}

func (bb *bitBuffer) appendBits(val uint32, length int) {
	for i := length - 1; i >= 0; i-- {
		bb.bits = append(bb.bits, ((val>>uint(i))&1) != 0)
	}
}

func buildByteDataCodewords(payload []byte, version, dataCapBytes int) []byte {
	var bb bitBuffer
	bb.appendBits(0b0100, 4) // Byte mode indicator
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	bb.appendBits(uint32(len(payload)), countBits)
	for _, b := range payload {
		bb.appendBits(uint32(b), 8)
	}
	capBits := dataCapBytes * 8
	// Terminator (up to 4 zero bits)
	term := min(4, capBits-len(bb.bits))
	bb.appendBits(0, term)
	// Pad to byte boundary
	for len(bb.bits)%8 != 0 {
		bb.bits = append(bb.bits, false)
	}
	out := make([]byte, 0, dataCapBytes)
	for i := 0; i < len(bb.bits); i += 8 {
		var cur byte
		for j := range 8 {
			cur <<= 1
			if bb.bits[i+j] {
				cur |= 1
			}
		}
		out = append(out, cur)
	}
	padBytes := [2]byte{0xEC, 0x11}
	for i := 0; len(out) < dataCapBytes; i++ {
		out = append(out, padBytes[i%2])
	}
	return out
}

func interleaveAndAddEC(data []byte, spec qrVersionSpec) []byte {
	totalBlocks := spec.g1Blocks + spec.g2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)
	divisor := rsGeneratorPoly(spec.ecPerBlock)

	offset := 0
	for range spec.g1Blocks {
		blk := data[offset : offset+spec.g1Data]
		offset += spec.g1Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, divisor))
	}
	for range spec.g2Blocks {
		blk := data[offset : offset+spec.g2Data]
		offset += spec.g2Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, divisor))
	}

	out := make([]byte, 0, spec.totalCodeword)
	maxDataLen := max(spec.g1Data, spec.g2Data)
	for i := range maxDataLen {
		for _, blk := range dataBlocks {
			if i < len(blk) {
				out = append(out, blk[i])
			}
		}
	}
	for i := range spec.ecPerBlock {
		for _, ec := range ecBlocks {
			out = append(out, ec[i])
		}
	}
	return out
}

func gfMultiply(x, y byte) byte {
	var z byte
	for i := 7; i >= 0; i-- {
		hi := (z & 0x80) != 0
		z <<= 1
		if hi {
			z ^= 0x1D // x^8 + x^4 + x^3 + x^2 + 1 (0x11D)
		}
		if ((y >> uint(i)) & 1) != 0 {
			z ^= x
		}
	}
	return z
}

func rsGeneratorPoly(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	var root byte = 1
	for range degree {
		for j := range degree {
			res[j] = gfMultiply(res[j], root)
			if j+1 < degree {
				res[j] ^= res[j+1]
			}
		}
		root = gfMultiply(root, 0x02)
	}
	return res
}

func rsRemainder(data, divisor []byte) []byte {
	res := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ res[0]
		copy(res, res[1:])
		res[len(res)-1] = 0
		for i, coef := range divisor {
			res[i] ^= gfMultiply(coef, factor)
		}
	}
	return res
}

func setFunc(modules, isFunc [][]bool, x, y int, dark bool) {
	if y < 0 || y >= len(modules) || x < 0 || x >= len(modules) {
		return
	}
	modules[y][x] = dark
	isFunc[y][x] = true
}

func drawFunctionPatterns(modules, isFunc [][]bool, spec qrVersionSpec) {
	n := spec.size

	// Timing patterns
	for i := range n {
		setFunc(modules, isFunc, 6, i, i%2 == 0)
		setFunc(modules, isFunc, i, 6, i%2 == 0)
	}

	// 3 Finder patterns + separators
	drawFinder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				dist := max(absInt(dx), absInt(dy))
				dark := dist != 2 && dist != 4
				setFunc(modules, isFunc, cx+dx, cy+dy, dark)
			}
		}
	}
	drawFinder(3, 3)
	drawFinder(n-4, 3)
	drawFinder(3, n-4)

	// Alignment patterns
	for i, cy := range spec.alignments {
		for j, cx := range spec.alignments {
			if (i == 0 && j == 0) || (i == 0 && j == len(spec.alignments)-1) || (i == len(spec.alignments)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := max(absInt(dx), absInt(dy))
					setFunc(modules, isFunc, cx+dx, cy+dy, dist != 1)
				}
			}
		}
	}

	// Reserve format info areas (filled per mask later) & dark module
	for i := 0; i <= 8; i++ {
		if i != 6 {
			setFunc(modules, isFunc, 8, i, false)
			setFunc(modules, isFunc, i, 8, false)
		}
	}
	for i := range 8 {
		setFunc(modules, isFunc, n-1-i, 8, false)
	}
	for i := range 7 {
		setFunc(modules, isFunc, 8, n-1-i, false)
	}
	setFunc(modules, isFunc, 8, n-8, true) // Dark module

	// Reserve version info areas for V7+
	if spec.version >= 7 {
		for i := range 6 {
			for j := range 3 {
				setFunc(modules, isFunc, n-11+j, i, false)
				setFunc(modules, isFunc, i, n-11+j, false)
			}
		}
	}
}

func drawCodewords(modules, isFunc [][]bool, data []byte) {
	n := len(modules)
	bitIdx := 0
	totalBits := len(data) * 8

	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := range n {
			for j := range 2 {
				x := right - j
				upward := ((right + 1) & 2) == 0
				y := vert
				if upward {
					y = n - 1 - vert
				}
				if !isFunc[y][x] {
					dark := false
					if bitIdx < totalBits {
						dark = ((data[bitIdx>>3] >> uint(7-(bitIdx&7))) & 1) != 0
					}
					modules[y][x] = dark
					bitIdx++
				}
			}
		}
	}
}

func applyMask(modules, isFunc [][]bool, mask int) {
	n := len(modules)
	for y := range n {
		for x := range n {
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
				invert = (x/3+y/2)%2 == 0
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

func drawFormatBits(modules [][]bool, mask int) {
	// EC Level M format bits = 00
	data := (0b00 << 3) | mask
	rem := data
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412

	n := len(modules)
	for i := 0; i <= 5; i++ {
		modules[i][8] = ((bits >> uint(i)) & 1) != 0
	}
	modules[7][8] = ((bits >> 6) & 1) != 0
	modules[8][8] = ((bits >> 7) & 1) != 0
	modules[8][7] = ((bits >> 8) & 1) != 0
	for i := 9; i < 15; i++ {
		modules[8][14-i] = ((bits >> uint(i)) & 1) != 0
	}

	for i := range 8 {
		modules[8][n-1-i] = ((bits >> uint(i)) & 1) != 0
	}
	for i := 8; i < 15; i++ {
		modules[n-15+i][8] = ((bits >> uint(i)) & 1) != 0
	}
	modules[n-8][8] = true
}

func drawVersionBits(modules [][]bool, version int) {
	rem := version
	for range 12 {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := (version << 12) | rem
	n := len(modules)
	for i := range 18 {
		bit := ((bits >> uint(i)) & 1) != 0
		a := n - 11 + i%3
		b := i / 3
		modules[b][a] = bit
		modules[a][b] = bit
	}
}

func qrPenaltyScore(m [][]bool) int {
	n := len(m)
	score := 0
	// Rule 1: adjacent runs >= 5
	for y := range n {
		runColor := m[y][0]
		runLen := 1
		for x := 1; x < n; x++ {
			if m[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = m[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	for x := range n {
		runColor := m[0][x]
		runLen := 1
		for y := 1; y < n; y++ {
			if m[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = m[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	// Rule 2: 2x2 blocks of same color
	for y := range n - 1 {
		for x := range n - 1 {
			c := m[y][x]
			if c == m[y][x+1] && c == m[y+1][x] && c == m[y+1][x+1] {
				score += 3
			}
		}
	}
	// Rule 4: balance of dark modules
	dark := 0
	for y := range n {
		for x := range n {
			if m[y][x] {
				dark++
			}
		}
	}
	total := n * n
	k := (absInt(dark*20-total*10) + total - 1) / total
	if k > 0 {
		score += (k - 1) * 10
	}
	return score
}

func cloneBoolMatrix(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = append([]bool(nil), src[i]...)
	}
	return dst
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
