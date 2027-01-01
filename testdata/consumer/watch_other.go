//go:build !linux

package main

import "errors"

func watch() error { return errors.New("only Linux has the filter that is used") }
