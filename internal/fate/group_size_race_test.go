//go:build race

package fate

// Under the race detector each of these tests takes some of its files, about a tenth of the work: see
// group_size_test.go.
const grpEachFamily = 2

var grpSizes = [][2]int{{200, 200}}

const grpLargeFiles = 1

var (
	grpLinksTaken = []int{13}
	grpKnotSizes  = []int{60_000}
	grpStairSizes = []int{120_000}
)
