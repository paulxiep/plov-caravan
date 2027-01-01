//go:build control_file

package main

import "os"

// The file is the program itself, which is always there. What comes of reading it is no matter.
func init() { during = func() { _, _ = os.ReadFile(os.Args[0]) } }
