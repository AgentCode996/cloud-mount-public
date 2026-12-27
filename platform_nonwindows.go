//go:build !windows

package main

import (
	"os/exec"
)

func configureChild(c *exec.Cmd, visible bool) {}
func occupied(s string) bool                   { return false }
func main()                                    {}
