package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	check := flag.Bool("check", false, "write nothing; exit 1 listing every missing, stale or orphaned generated file")
	root := flag.String("root", ".", "folder to walk when no paths are given")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: tsbuild [-check] [-root dir] [paths...]\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	problems := run(*root, *check, flag.Args())
	for _, problem := range problems {
		fmt.Fprintln(os.Stderr, problem)
	}
	if len(problems) != 0 {
		os.Exit(1)
	}
}
