// Command vgw is the VLESS Gateway console application for rooted Android TV.
package main

import (
	"os"

	"vgw/internal/cli"
	"vgw/internal/tui"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		os.Exit(cli.Run(os.Args[1:]))
	}
	if len(os.Args) > 1 {
		os.Exit(cli.Run(os.Args[1:]))
	}
	os.Exit(tui.Run())
}
