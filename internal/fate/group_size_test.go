//go:build !race

package fate

// grpEachFamily takes each one of so many families for TestGroupsStayInTheBound, and grpSizes are how many
// names and things its files have.
const grpEachFamily = 1

var grpSizes = [][2]int{{20, 400}, {400, 20}, {200, 200}, {400, 400}}

// grpLargeFiles is how many files TestGroupsOfLargeFiles looks at.
const grpLargeFiles = 7

// grpLinksTaken are how many links the files of TestGroupsOfKnots and TestGroupsOfStairs have, and the
// other two are how many bytes.
var (
	grpLinksTaken = []int{0, 13, 24}
	grpKnotSizes  = []int{60_000, 120_000, 240_000}
	grpStairSizes = []int{120_000, 240_000}
)
