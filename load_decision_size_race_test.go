//go:build race

package caravan_test

// decSizes has one size only: the race detector makes each many times as slow.
var decSizes = []int{60_000}

// decUpperSizes has the smaller of the two sizes.
var decUpperSizes = []int{120_000}

// decUpperLinks has one of the numbers with which the work runs out.
var decUpperLinks = []int{13}

// decOneFileIn is of how many files TestDecisionLoadSuccessiveChanges takes one.
const decOneFileIn = 5
