package main

import (
	"os"

	"github.com/monobilisim/vgw-manager/cli"
)

var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
