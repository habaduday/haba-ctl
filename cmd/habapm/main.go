package main

import (
	"os"

	"github.com/habaduday/haba-proxy/internal/application/cli"
)

func main() {
	if err := cli.Execute(cli.NewRootCommand(cli.Options{}), os.Args[1:]); err != nil {
		os.Exit(1)
	}
}
