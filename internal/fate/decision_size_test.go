//go:build !race

package fate

// filesOfDecisions is how many files of the family each search for decisions makes.
const filesOfDecisions = 4000

// timesOfAnOldFile is how often each file of the rows and of testdata is asked about, and
// timesOver how often a file that takes too much work is.
const timesOfAnOldFile, timesOver = 4, 6

// timesAsked is how often TestDecisionWorkIsReproducible asks about one file.
const timesAsked = 18

// filesOfTheBound is how many large files TestDecisionBoundOfLargeFiles takes at most, and
// familiesOfWork of how many families TestDecisionWorkOfSuccessiveChanges takes files.
const filesOfTheBound, familiesOfWork = 1000, 1000
