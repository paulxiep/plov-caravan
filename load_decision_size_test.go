//go:build !race

package caravan_test

// decSizes are the sizes in bytes of the files in which each wagon has a way back of its own.
var decSizes = []int{60_000, 120_000, 240_000}

// decUpperSizes are those of the files whose groups can take more work than there is.
var decUpperSizes = []int{120_000, 240_000}

// decUpperLinks are how many changes that depend on one another are in these files.
var decUpperLinks = []int{6, 13, 24}

// decOneFileIn is of how many files TestDecisionLoadSuccessiveChanges takes one.
const decOneFileIn = 1
