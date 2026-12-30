//go:build race

package fate

// oneIn says which part of a list someOf takes. The race detector makes the searches several
// times slower, and looks for something else than they do: the full sizes run without it. With
// a part of them the package stays well inside the time a test run is given, also on a machine
// that is doing other work. It is a prime, so that a list whose items go in twos, threes or
// fours is not met at one of these alone.
const oneIn = 7

// filesInAnyOrder is how many files of each generator TestAnyOrder makes: a fortieth, for the
// same reason.
const filesInAnyOrder = 20

// filesAfterAnOffer is how many files of each generator TestNamesAfterAnOffer makes: a
// sixtieth.
const filesAfterAnOffer = 25

// pairsBothWays says whether TestReplayPairs joins each two cases in both orders. With the
// race detector it joins them in one: which rows meet is counted by TestPairsOfRows.
const pairsBothWays = false

// filesOfTheOldFormat is how many files TestFilesOfTheOldFormat makes: a sixth. Of fewer, the
// part that the old parser accepts is too far from what it is in the long run.
const filesOfTheOldFormat = 1000

// filesOfEachHint is how many files of each kind TestHintOfEachAnswer makes: about a twentieth.
const filesOfEachHint = 80
