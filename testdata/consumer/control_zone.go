//go:build control_zone

package main

import "time"

func init() { during = func() { _, _ = time.LoadLocation("Asia/Bangkok") } }
