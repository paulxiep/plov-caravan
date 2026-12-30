//go:build race

package fate

// filesOfDecisions is how many files of the family each search for decisions makes: about a
// sixtieth, since the race detector makes the search several times slower.
const filesOfDecisions = 70

// timesOfAnOldFile is how often each file of the rows and of testdata is asked about, and
// timesOver how often a file that takes too much work is.
const timesOfAnOldFile, timesOver = 2, 2

// timesAsked is how often TestDecisionWorkIsReproducible asks about one file.
const timesAsked = 3

// filesOfTheBound is how many large files TestDecisionBoundOfLargeFiles takes at most, and
// familiesOfWork of how many families TestDecisionWorkOfSuccessiveChanges takes files: each about a tenth.
const filesOfTheBound, familiesOfWork = 3, 1
