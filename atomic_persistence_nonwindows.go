//go:build !windows

package main

import "os"

func atomicReplaceFile(from, to string) error { return os.Rename(from, to) }
