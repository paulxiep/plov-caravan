//go:build !race

package fate

// oneIn says which part of a list someOf takes: without the race detector all of it.
const oneIn = 1

// filesInAnyOrder is how many files of each generator TestAnyOrder makes.
const filesInAnyOrder = 800

// filesAfterAnOffer is how many files of each generator TestNamesAfterAnOffer makes.
const filesAfterAnOffer = 1500

// pairsBothWays says whether TestReplayPairs joins each two cases in both orders.
const pairsBothWays = true

// filesOfTheOldFormat is how many files TestFilesOfTheOldFormat makes.
const filesOfTheOldFormat = 6000

// filesOfEachHint is how many files of each kind TestHintOfEachAnswer makes.
const filesOfEachHint = 1500
