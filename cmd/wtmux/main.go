package main

import (
	"os"

	"github.com/Kut1nashi/wtmux/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdout, os.Stderr))
}
