package qr

import (
	"errors"
	"fmt"
	"strings"
)

// Pure-Go ISO/IEC 18004 QR Code (Byte mode, Error Correction Level M, Versions 1..9)
// generating crisp offline SVG for LAN URLs and pairing URIs (up to 180 UTF-8 bytes)
// with zero external dependencies.

type versionSpec struct {
	version       int
	size          int
	totalCodeword int
	ecPerBlock    int
	g1Blocks      int
	g1DataCW      int
	g2Blocks      int
	g2DataCW      int
	alignCenters  []int
}

func (s *versionSpec) totalDataCW() int {
	return s.g1Blocks*s.g1DataCW + s.g2Blocks*s.g2DataCW
}

// Level M specifications for QR versions 1 through 9
// (byte capacities: 14, 26, 42, 62, 84, 106, 122, 152, 180).
var specsM = []versionSpec{
	{1, 21, 26, 10, 1, 16, 0, 0, nil},
	{2, 25, 44, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 29, 70, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 33, 100, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 37, 134, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 41, 172, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 45, 196, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 49, 242, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 53, 292, 22, 3, 36, 2, 37, []int{6, 26, 46}},
}

// GenerateSVG encodes text into a standard QR Code SVG image.
func GenerateSVG(text string) (string, error) {
	grid, err := Encode(text)
	if err != nil {
		return "", err
	}
	n := len(grid)
	quiet := 4
	total := n + quiet*2

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#0f172a" d="`)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if grid[y][x] {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// Encode builds the boolean QR module matrix (true = dark module) for text at EC Level M.
func Encode(text string) ([][]bool, error) {
	payload := []byte(text)
	if len(payload) == 0 {
		return nil, errors.New("qr text cannot be empty")
	}

	var spec *versionSpec
	for i := range specsM {
		s := &specsM[i]
		dataCodewords := s.totalDataCW()
		// Byte mode uses 4 bits mode + 8 bits length + payload (valid for V1..V9).
		maxBytes := (dataCodewords*8 - 12) / 8
		if len(payload) <= maxBytes {
			spec = s
			break
		}
	}
	if spec == nil {
		return nil, fmt.Errorf("qr payload too long (%d bytes; max 180)", len(payload))
	}

	dataCWCount := spec.totalDataCW()
	bits := make([]byte, 0, dataCWCount*8)
	appendBits := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, byte((val>>i)&1))
		}
	}

	// Byte mode indicator (0100) + 8-bit character count (valid for V1..V9).
	appendBits(0b0100, 4)
	appendBits(len(payload), 8)
	for _, by := range payload {
		appendBits(int(by), 8)
	}

	// Terminator (up to 4 zero bits) and byte alignment.
	capacityBits := dataCWCount * 8
	for i := 0; i < 4 && len(bits) < capacityBits; i++ {
		bits = append(bits, 0)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}

	dataCW := make([]byte, 0, dataCWCount)
	for i := 0; i < len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v = (v << 1) | bits[i+j]
		}
		dataCW = append(dataCW, v)
	}
	padBytes := []byte{0xEC, 0x11}
	for idx := 0; len(dataCW) < dataCWCount; idx++ {
		dataCW = append(dataCW, padBytes[idx%2])
	}

	// Split data into Group 1 and optional Group 2 RS blocks and compute EC codewords.
	totalBlocks := spec.g1Blocks + spec.g2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)
	genPoly := rsGeneratorPoly(spec.ecPerBlock)
	offset := 0
	for b := 0; b < spec.g1Blocks; b++ {
		blk := dataCW[offset : offset+spec.g1DataCW]
		offset += spec.g1DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, genPoly))
	}
	for b := 0; b < spec.g2Blocks; b++ {
		blk := dataCW[offset : offset+spec.g2DataCW]
		offset += spec.g2DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, genPoly))
	}

	// Interleave data codewords (handling g2 blocks that are 1 codeword longer than g1) followed by EC codewords.
	maxDataLen := spec.g1DataCW
	if spec.g2Blocks > 0 && spec.g2DataCW > maxDataLen {
		maxDataLen = spec.g2DataCW
	}
	finalCW := make([]byte, 0, spec.totalCodeword)
	for i := 0; i < maxDataLen; i++ {
		for b := 0; b < totalBlocks; b++ {
			if i < len(dataBlocks[b]) {
				finalCW = append(finalCW, dataBlocks[b][i])
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for b := 0; b < totalBlocks; b++ {
			finalCW = append(finalCW, ecBlocks[b][i])
		}
	}

	n := spec.size
	modules := make([][]bool, n)
	isFunc := make([][]bool, n)
	for i := 0; i < n; i++ {
		modules[i] = make([]bool, n)
		isFunc[i] = make([]bool, n)
	}

	setFunc := func(x, y int, dark bool) {
		if x >= 0 && x < n && y >= 0 && y < n {
			modules[y][x] = dark
			isFunc[y][x] = true
		}
	}

	// Draw finder patterns + separators.
	drawFinder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				ax, ay := dx, dy
				if ax < 0 {
					ax = -ax
				}
				if ay < 0 {
					ay = -ay
				}
				dist := ax
				if ay > dist {
					dist = ay
				}
				dark := dist != 2 && dist != 4
				setFunc(cx+dx, cy+dy, dark)
			}
		}
	}
	drawFinder(3, 3)
	drawFinder(n-4, 3)
	drawFinder(3, n-4)

	// Draw timing patterns.
	for i := 0; i < n; i++ {
		if !isFunc[6][i] {
			setFunc(i, 6, i%2 == 0)
		}
		if !isFunc[i][6] {
			setFunc(6, i, i%2 == 0)
		}
	}

	// Draw alignment patterns (V2..V9). Skip only the 3 corners overlapping finder patterns;
	// centers on row 6 / col 6 (such as (22,6) and (6,22) in V7..V9) MUST be drawn.
	if len(spec.alignCenters) > 0 {
		firstC := spec.alignCenters[0]
		lastC := spec.alignCenters[len(spec.alignCenters)-1]
		for _, cy := range spec.alignCenters {
			for _, cx := range spec.alignCenters {
				if (cx == firstC && cy == firstC) || (cx == firstC && cy == lastC) || (cx == lastC && cy == firstC) {
					continue
				}
				for dy := -2; dy <= 2; dy++ {
					for dx := -2; dx <= 2; dx++ {
						ax, ay := dx, dy
						if ax < 0 {
							ax = -ax
						}
						if ay < 0 {
							ay = -ay
						}
						dist := ax
						if ay > dist {
							dist = ay
						}
						setFunc(cx+dx, cy+dy, dist != 1)
					}
				}
			}
		}
	}

	// Write unmasked 18-bit Version Information blocks for V7..V9 (ISO/IEC 18004 Section 7.10).
	if spec.version >= 7 {
		vBits := versionInfoBits(spec.version)
		for i := 0; i < 18; i++ {
			dark := ((vBits >> i) & 1) != 0
			// Bottom-left 6x3 block
			setFunc(i/3, n-11+(i%3), dark)
			// Top-right 3x6 block
			setFunc(n-11+(i%3), i/3, dark)
		}
	}

	// Reserve format info strips + fixed dark module.
	for i := 0; i <= 8; i++ {
		if i != 6 {
			setFunc(8, i, false)
			setFunc(i, 8, false)
		}
	}
	for i := 0; i < 8; i++ {
		setFunc(n-1-i, 8, false)
	}
	for i := 0; i < 7; i++ {
		setFunc(8, n-1-i, false)
	}
	setFunc(8, n-8, true) // Dark module always at (8, 4*V+9)

	// Place data bits in standard upward/downward 2-column zig-zag.
	bitIdx := 0
	totalBits := len(finalCW) * 8
	upward := true
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for step := 0; step < n; step++ {
			y := step
			if upward {
				y = n - 1 - step
			}
			for dx := 0; dx < 2; dx++ {
				x := right - dx
				if isFunc[y][x] {
					continue
				}
				dark := false
				if bitIdx < totalBits {
					dark = ((finalCW[bitIdx>>3] >> (7 - (bitIdx & 7))) & 1) != 0
					bitIdx++
				}
				modules[y][x] = dark
			}
		}
		upward = !upward
	}

	// Evaluate all 8 standard masks and pick lowest penalty score.
	bestMask := 0
	bestScore := int(^uint(0) >> 1)
	var bestGrid [][]bool

	for mask := 0; mask < 8; mask++ {
		cand := cloneGrid(modules)
		applyMask(cand, isFunc, mask)
		writeFormatBits(cand, 0b00, mask) // EC level M = 00
		score := penaltyScore(cand)
		if score < bestScore {
			bestScore = score
			bestMask = mask
			bestGrid = cand
		}
	}
	_ = bestMask
	return bestGrid, nil
}

func applyMask(grid, isFunc [][]bool, mask int) {
	n := len(grid)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if isFunc[y][x] {
				continue
			}
			invert := false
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
				invert = ((y/2)+(x/3))%2 == 0
			case 5:
				invert = (x*y)%2+(x*y)%3 == 0
			case 6:
				invert = ((x*y)%2+(x*y)%3)%2 == 0
			case 7:
				invert = ((x+y)%2+(x*y)%3)%2 == 0
			}
			if invert {
				grid[y][x] = !grid[y][x]
			}
		}
	}
}

func writeFormatBits(grid [][]bool, ecBits, mask int) {
	data := (ecBits << 3) | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412

	n := len(grid)
	bit := func(i int) bool {
		return ((bits >> i) & 1) != 0
	}

	// Around top-left finder
	for i := 0; i <= 5; i++ {
		grid[i][8] = bit(i)
	}
	grid[7][8] = bit(6)
	grid[8][8] = bit(7)
	grid[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		grid[8][14-i] = bit(i)
	}

	// Around top-right & bottom-left finders
	for i := 0; i < 8; i++ {
		grid[8][n-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		grid[n-15+i][8] = bit(i)
	}
	grid[n-8][8] = true
}

// versionInfoBits computes the 18-bit BCH(18,6) Golay version info code for QR versions 7..40.
func versionInfoBits(version int) int {
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	return (version << 12) | rem
}

func penaltyScore(grid [][]bool) int {
	n := len(grid)
	score := 0
	// Rule 1: adjacent modules in row/col of same color
	for y := 0; y < n; y++ {
		runColor := grid[y][0]
		runLen := 1
		for x := 1; x < n; x++ {
			if grid[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = grid[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	for x := 0; x < n; x++ {
		runColor := grid[0][x]
		runLen := 1
		for y := 1; y < n; y++ {
			if grid[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = grid[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	// Rule 2: 2x2 blocks of same color
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			c := grid[y][x]
			if grid[y][x+1] == c && grid[y+1][x] == c && grid[y+1][x+1] == c {
				score += 3
			}
		}
	}
	// Rule 4: dark/light balance
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if grid[y][x] {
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

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func cloneGrid(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = append([]bool(nil), src[i]...)
	}
	return dst
}

// GF(256) Reed-Solomon arithmetic modulo x^8 + x^4 + x^3 + x^2 + 1 (0x11d).
func gfMul(a, b byte) byte {
	var res byte
	for i := 0; i < 8; i++ {
		if (b & 1) != 0 {
			res ^= a
		}
		hi := (a & 0x80) != 0
		a <<= 1
		if hi {
			a ^= 0x1d
		}
		b >>= 1
	}
	return res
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
		for i := range gen {
			rem[i] ^= gfMul(gen[i], factor)
		}
	}
	return rem
}
