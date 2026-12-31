//go:build !desktop

package main

import "os"

func entry() { os.Exit(runHeadless(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
